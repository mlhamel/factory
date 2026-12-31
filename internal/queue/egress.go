package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EgressCheck is the session-side preflight for the egress fence: `factory
// egress` (issue #1227). It probes the hosts a session actually depends on —
// the control hosts (api.github.com, github.com: issue triage, gh app tokens,
// pushes) and the artifact hosts (raw/objects/release-assets
// .githubusercontent.com: go module zips, release downloads, raw file
// fetches) — and renders the verdict the documented-skip convention keys off.
//
// It never writes and never fails the pass: every probe is a GET with a 4s
// timeout, all probes run concurrently, and the only error shape a caller has
// to handle is EgressVerdictError, which carries the verdict's exit code
// (full 0 / restricted 1 / offline 2). A "blocked" result is the fence's
// proxy-CONNECT denial (the box answers a bare "Forbidden"); "error" means no
// conversation happened at all (timeout, refused, TLS).
func EgressCheck(e *Env, jsonOut bool) (string, error) {
	res := runEgressProbes()
	verdict := egressVerdict(res)
	out := res.render(jsonOut, verdict)
	if verdict.name != "full" {
		return out, &EgressVerdictError{Verdict: verdict.name, Code: verdict.exit}
	}
	return out, nil
}

// EgressVerdictError is a completed probe whose verdict is not "full": the
// CLI maps Code straight to the process exit code (restricted 1, offline 2),
// so scripts keep the contract without parsing the report.
type EgressVerdictError struct {
	Verdict string
	Code    int
}

func (e *EgressVerdictError) Error() string {
	return "egress probe verdict " + e.Verdict + " — exit " + strconv.Itoa(e.Code)
}

// egressProbeTimeout is the per-host budget; all probes run concurrently so
// the whole verb stays inside ~4s wall clock.
const egressProbeTimeout = 4 * time.Second

type egressProbeDef struct {
	kind string // control | artifact
	host string
	url  string
}

// egressProbes is the #1227 host set. raw points at a real file — the exact
// fetch that fails behind the fence — while the other hosts probe their
// roots.
var egressProbes = []egressProbeDef{
	{kind: "control", host: "api.github.com", url: "https://api.github.com/zen"},
	{kind: "control", host: "github.com", url: "https://github.com/"},
	{kind: "artifact", host: "raw.githubusercontent.com", url: "https://raw.githubusercontent.com/mlhamel/factory/master/README.md"},
	{kind: "artifact", host: "objects.githubusercontent.com", url: "https://objects.githubusercontent.com/"},
	{kind: "artifact", host: "release-assets.githubusercontent.com", url: "https://release-assets.githubusercontent.com/"},
}

// egressHTTP fetches one probe URL and reports the HTTP status; tests swap
// this seam so suites never touch the network (the setup/provision.go
// fetcher shape, #1227). The real client honors the proxy env
// (DefaultTransport ⇒ ProxyFromEnvironment) and closes without reading the
// body — a probe is a reachability check, not a download.
var egressHTTP = func(ctx context.Context, probeURL string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, probeURL, nil)
	if err != nil {
		return 0, err
	}
	client := &http.Client{Timeout: egressProbeTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return resp.StatusCode, nil
}

type egressResult struct {
	kind   string
	host   string
	status string // ok | blocked | error
	detail string
}

// egressResults is one result per probe, in declared order; its render
// produces both report shapes (text and --json).
type egressResults []egressResult

// runEgressProbes probes every host concurrently and returns results in the
// declared order (deterministic reports for tests and diffs).
func runEgressProbes() egressResults {
	results := make(egressResults, len(egressProbes))
	var wg sync.WaitGroup
	for i, p := range egressProbes {
		wg.Add(1)
		go func(i int, p egressProbeDef) {
			defer wg.Done()
			results[i] = egressOneProbe(p)
		}(i, p)
	}
	wg.Wait()
	return results
}

// egressOneProbe runs one probe with its panic guarded into an "error"
// result: a probe lives on its own goroutine, so a panic can only be
// recovered there — the claim pass must never be gambled on a probe.
func egressOneProbe(p egressProbeDef) (r egressResult) {
	defer func() {
		if rec := recover(); rec != nil {
			r = egressResult{kind: p.kind, host: p.host, status: "error",
				detail: truncate(fmt.Sprintf("probe panicked: %v", rec), 120)}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), egressProbeTimeout)
	defer cancel()
	code, err := egressHTTP(ctx, p.url)
	r = egressResult{kind: p.kind, host: p.host}
	if err != nil {
		r.status, r.detail = classifyEgressErr(err)
		return r
	}
	r.status = "ok"
	r.detail = fmt.Sprintf("HTTP %d", code)
	return r
}

// classifyEgressErr names the fence's denial shape: the proxy answers a
// CONNECT it cannot allow with "403 Forbidden", which Go's transport
// surfaces as a url.Error whose cause is the bare errorString "Forbidden"
// (measured live on the #1227 box). Everything else — timeouts, refused,
// TLS — is "error": no conversation happened.
func classifyEgressErr(err error) (string, string) {
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil && ue.Err.Error() == "Forbidden" {
		return "blocked", "proxy CONNECT denied (403 Forbidden)"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "error", fmt.Sprintf("timed out after %s", egressProbeTimeout)
	}
	return "error", truncate(err.Error(), 120)
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

type egressVerdictRow struct {
	name string
	exit int
}

func egressVerdict(res []egressResult) egressVerdictRow {
	ok, blocked, errored := 0, 0, 0
	for _, r := range res {
		switch r.status {
		case "ok":
			ok++
		case "blocked":
			blocked++
		default:
			errored++
		}
	}
	switch {
	case ok == len(res):
		return egressVerdictRow{name: "full", exit: 0}
	case ok == 0 && blocked == 0:
		return egressVerdictRow{name: "offline", exit: 2}
	default:
		return egressVerdictRow{name: "restricted", exit: 1}
	}
}

type egressHostJSON struct {
	Host   string `json:"host"`
	Kind   string `json:"kind"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

type egressJSON struct {
	Verdict  string           `json:"verdict"`
	ExitCode int              `json:"exit_code"`
	Proxy    string           `json:"proxy,omitempty"`
	Hosts    []egressHostJSON `json:"hosts"`
}

func (res egressResults) render(jsonOut bool, verdict egressVerdictRow) string {
	if jsonOut {
		j := egressJSON{
			Verdict:  verdict.name,
			ExitCode: verdict.exit,
			Proxy:    egressProxyRedacted(),
		}
		for _, r := range res {
			j.Hosts = append(j.Hosts, egressHostJSON{Host: r.host, Kind: r.kind, Status: r.status, Detail: r.detail})
		}
		b, err := json.MarshalIndent(j, "", "  ")
		if err != nil {
			return ""
		}
		return string(b) + "\n"
	}

	var b strings.Builder
	via := "no proxy env (direct egress)"
	if proxy := egressProxyRedacted(); proxy != "" {
		via = "via " + proxy
	}
	fmt.Fprintf(&b, "egress probe — %d hosts, %s apiece (%s)\n", len(res), egressProbeTimeout, via)
	for _, r := range res {
		fmt.Fprintf(&b, "%-9s %-38s %-8s %s\n", r.kind, r.host, r.status, r.detail)
	}
	fmt.Fprintf(&b, "verdict: %s (exit %d) — %s\n", verdict.name, verdict.exit, egressSummary(res))
	if verdict.name != "full" {
		b.WriteString("skips: when a fetch is fenced, document it and move on — the documented-skip convention lives in opencode/AGENTS.md (Egress)\n")
	}
	return b.String()
}

// egressProxyRedacted renders the effective proxy without credentials (an
// embedded userinfo never belongs in a report or a claim comment).
func egressProxyRedacted() string {
	p := os.Getenv("HTTPS_PROXY")
	if p == "" {
		p = os.Getenv("https_proxy")
	}
	if p == "" {
		return ""
	}
	u, err := url.Parse(p)
	if err != nil {
		return p
	}
	return u.Redacted()
}

// egressSummary is the verdict footer's one-line shape: per-group status
// lists, only the interesting groups, so a restricted verdict names which
// hosts to skip around.
func egressSummary(res []egressResult) string {
	type group struct {
		kind  string
		items []string
	}
	groups := map[string][]string{}
	for _, r := range res {
		key := r.kind + ":" + r.status
		groups[key] = append(groups[key], r.host)
	}
	var parts []string
	for _, kind := range []string{"control", "artifact"} {
		for _, status := range []string{"ok", "blocked", "error"} {
			if hosts := groups[kind+":"+status]; len(hosts) > 0 {
				parts = append(parts, fmt.Sprintf("%s %s (%s)", kind, status, strings.Join(hosts, ", ")))
			}
		}
	}
	return strings.Join(parts, "; ")
}

// EgressClaimLine is the drainer's claim-time probe (issue #1227): the
// verdict rides the claim context as a `- egress:` line so an agent session
// reads the box's egress shape before its first fetch, never learns it from
// a 403 mid-task. The probe is advisory — a failed probe renders a
// non-fatal line and claiming continues.
func EgressClaimLine() string {
	res := runEgressProbes()
	verdict := egressVerdict(res)
	switch verdict.name {
	case "full":
		return "- egress: full — control and artifact hosts all reachable from the drainer box (`factory egress` for the per-host table)"
	case "offline":
		return "- egress: offline on the drainer box — no probed host answered (control and artifact); check the proxy before relying on gh"
	default:
		return "- egress: " + verdict.name + " on the drainer box — " + egressSummary(res) + "; artifact fetches fail here, skips documented in opencode/AGENTS.md (Egress)"
	}
}
