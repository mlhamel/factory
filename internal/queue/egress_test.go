package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// The whole package's egress path is stubbed offline by default: claim-flow
// tests (breaker_test.go) render claim contexts through EgressClaimLine, and
// the suite must never dial out — the AGENTS test contract. Tests that need
// specific verdict shapes reassign egressHTTP via stubEgress.
func init() {
	egressHTTP = func(_ context.Context, _ string) (int, error) {
		return http.StatusOK, nil
	}
}

// stubEgress swaps the egressHTTP seam for a canned per-probe answer table
// for one test, restoring the offline default after it. answers sees the
// probe definition and returns the (status, error) pair that probe reports.
func stubEgress(t *testing.T, answers func(p egressProbeDef) (int, error)) {
	t.Helper()
	old := egressHTTP
	t.Cleanup(func() { egressHTTP = old })
	egressHTTP = func(_ context.Context, probeURL string) (int, error) {
		for _, p := range egressProbes {
			if p.url == probeURL {
				return answers(p)
			}
		}
		return 0, fmt.Errorf("stub got unexpected probe URL %q", probeURL)
	}
}

// fenceForbidden is the fence's measured denial shape: a *url.Error whose
// cause is the bare "Forbidden" errorString — what the CONNECT-blocking
// proxy surfaces to a Go client (verified live on the #1227 box).
func fenceForbidden(p egressProbeDef) (int, error) {
	return 0, &url.Error{Op: "Get", URL: p.url, Err: errors.New("Forbidden")}
}

// fenceTimeout mirrors the real timeout shape: the transport error unwraps
// to context.DeadlineExceeded, which classifyEgressErr maps to "error"
// with the timed-out detail.
func fenceTimeout(p egressProbeDef) (int, error) {
	return 0, &url.Error{Op: "Get", URL: p.url, Err: context.DeadlineExceeded}
}

func egressProbe(t *testing.T, host string) egressProbeDef {
	t.Helper()
	for _, p := range egressProbes {
		if p.host == host {
			return p
		}
	}
	t.Fatalf("no egress probe named %q — the #1227 host set moved under this test", host)
	return egressProbeDef{}
}

func TestEgressProbeSetPinsThe1227Hosts(t *testing.T) {
	want := map[string]string{
		"api.github.com":                       "control",
		"github.com":                           "control",
		"raw.githubusercontent.com":            "artifact",
		"objects.githubusercontent.com":        "artifact",
		"release-assets.githubusercontent.com": "artifact",
	}
	if len(egressProbes) != len(want) {
		t.Errorf("egress probes = %d hosts, want exactly the #1227 set (%d)", len(egressProbes), len(want))
	}
	for _, p := range egressProbes {
		kind, ok := want[p.host]
		if !ok {
			t.Errorf("unexpected probe host %q outside the #1227 set", p.host)
			continue
		}
		if p.kind != kind {
			t.Errorf("probe %q kind = %q, want %q", p.host, p.kind, kind)
		}
		if !strings.HasPrefix(p.url, "https://"+p.host) {
			t.Errorf("probe %q url %q must target the host it is named for", p.host, p.url)
		}
	}
}

func TestEgressVerdictFullExitsZero(t *testing.T) {
	stubEgress(t, func(p egressProbeDef) (int, error) { return http.StatusOK, nil })

	out, err := EgressCheck(&Env{}, false)
	if err != nil {
		t.Fatalf("full verdict must exit 0, got err %v", err)
	}
	if !strings.Contains(out, "verdict: full (exit 0)") {
		t.Errorf("report missing the full verdict line:\n%s", out)
	}
	if strings.Contains(out, "skips:") {
		t.Errorf("a full verdict must not advertise the documented-skip line:\n%s", out)
	}
	for _, h := range []string{"api.github.com", "raw.githubusercontent.com"} {
		if !strings.Contains(out, h) {
			t.Errorf("report must name %q:\n%s", h, out)
		}
	}
	for _, frag := range []string{"control ok", "artifact ok"} {
		if !strings.Contains(out, frag) {
			t.Errorf("verdict footer missing %q:\n%s", frag, out)
		}
	}
}

// The #1227 shape: control hosts answer, the fence CONNECT-denies every
// artifact host. Verdict restricted, exit 1, and the report carries both
// the per-host blocked rows and the documented-skip pointer.
func TestEgressVerdictRestrictedOnForbiddenArtifacts(t *testing.T) {
	stubEgress(t, func(p egressProbeDef) (int, error) {
		if p.kind == "artifact" {
			return fenceForbidden(p)
		}
		return http.StatusOK, nil
	})

	out, err := EgressCheck(&Env{}, false)
	var verr *EgressVerdictError
	if !errors.As(err, &verr) {
		t.Fatalf("restricted verdict must ride EgressVerdictError, got %v", err)
	}
	if verr.Verdict != "restricted" || verr.Code != 1 {
		t.Errorf("verdict = %s/%d, want restricted/1", verr.Verdict, verr.Code)
	}
	if !strings.Contains(out, "verdict: restricted (exit 1)") {
		t.Errorf("report missing the restricted verdict line:\n%s", out)
	}
	if !strings.Contains(out, "proxy CONNECT denied (403 Forbidden)") {
		t.Errorf("blocked rows must name the denial shape:\n%s", out)
	}
	if !strings.Contains(out, "skips:") || !strings.Contains(out, "opencode/AGENTS.md") {
		t.Errorf("restricted report must point at the documented-skip convention:\n%s", out)
	}
	if !strings.Contains(out, "control ok (api.github.com, github.com)") {
		t.Errorf("footer must name the healthy group:\n%s", out)
	}
	if !strings.Contains(out, "artifact blocked (") {
		t.Errorf("footer must name the fenced group:\n%s", out)
	}
}

func TestEgressVerdictOfflineExitsTwo(t *testing.T) {
	stubEgress(t, fenceTimeout)

	out, err := EgressCheck(&Env{}, false)
	verr, ok := err.(*EgressVerdictError)
	if !ok {
		t.Fatalf("offline verdict must ride EgressVerdictError, got %v", err)
	}
	if verr.Verdict != "offline" || verr.Code != 2 {
		t.Errorf("verdict = %s/%d, want offline/2", verr.Verdict, verr.Code)
	}
	if !strings.Contains(out, "verdict: offline (exit 2)") {
		t.Errorf("report missing the offline verdict line:\n%s", out)
	}
	if strings.Contains(out, "blocked") {
		t.Errorf("offline means no conversation — no blocked rows expected:\n%s", out)
	}
	for _, frag := range []string{"control error", "artifact error", "timed out after 4s"} {
		if !strings.Contains(out, frag) {
			t.Errorf("offline report missing %q:\n%s", frag, out)
		}
	}
}

// A lone unreachable control host is still restricted: healthy artifacts do
// not offset a control failure, because a session that cannot reach
// api.github.com cannot run its claim pass at all.
func TestEgressVerdictRestrictedOnControlError(t *testing.T) {
	stubEgress(t, func(p egressProbeDef) (int, error) {
		if p.host == "github.com" {
			return 0, errors.New("dial tcp: connection refused")
		}
		return http.StatusOK, nil
	})

	_, err := EgressCheck(&Env{}, false)
	verr, ok := err.(*EgressVerdictError)
	if !ok || verr.Verdict != "restricted" || verr.Code != 1 {
		t.Fatalf("verdict = %#v, want restricted/1", err)
	}
}

func TestEgressJSONReport(t *testing.T) {
	stubEgress(t, func(p egressProbeDef) (int, error) {
		if p.kind == "artifact" {
			return fenceForbidden(p)
		}
		return http.StatusOK, nil
	})
	t.Setenv("HTTPS_PROXY", "http://user:secret@proxy.example:3128")

	out, err := EgressCheck(&Env{}, true)
	verr, ok := err.(*EgressVerdictError)
	if !ok || verr.Code != 1 {
		t.Fatalf("JSON verdict must still carry the exit code, got %v", err)
	}
	if !json.Valid([]byte(out)) {
		t.Fatalf("--json output is not JSON:\n%s", out)
	}
	var parsed struct {
		Verdict  string `json:"verdict"`
		ExitCode int    `json:"exit_code"`
		Proxy    string `json:"proxy"`
		Hosts    []struct {
			Host   string `json:"host"`
			Kind   string `json:"kind"`
			Status string `json:"status"`
			Detail string `json:"detail"`
		} `json:"hosts"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("decode egress JSON: %v\n%s", err, out)
	}
	if parsed.Verdict != "restricted" || parsed.ExitCode != 1 {
		t.Errorf("verdict = %s/%d, want restricted/1", parsed.Verdict, parsed.ExitCode)
	}
	if parsed.Proxy != "http://user:xxxxx@proxy.example:3128" {
		t.Errorf("proxy = %q, want the url.Redacted() form", parsed.Proxy)
	}
	if len(parsed.Hosts) != 5 {
		t.Fatalf("hosts = %d rows, want 5", len(parsed.Hosts))
	}
	byHost := map[string]string{}
	for _, h := range parsed.Hosts {
		byHost[h.Host] = h.Status
	}
	for host, want := range map[string]string{
		"api.github.com":                       "ok",
		"github.com":                           "ok",
		"raw.githubusercontent.com":            "blocked",
		"objects.githubusercontent.com":        "blocked",
		"release-assets.githubusercontent.com": "blocked",
	} {
		if byHost[host] != want {
			t.Errorf("host %s status = %q, want %q", host, byHost[host], want)
		}
	}
}

func TestEgressProxyRedacted(t *testing.T) {
	t.Run("no proxy env", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "")
		t.Setenv("https_proxy", "")
		if got := egressProxyRedacted(); got != "" {
			t.Errorf("no proxy env must render as %q, got %q", "", got)
		}
	})
	t.Run("secret redacted", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "http://user:secret@proxy.example:3128")
		if got := egressProxyRedacted(); got != "http://user:xxxxx@proxy.example:3128" {
			t.Errorf("redaction = %q, want the user-visible form without the secret", got)
		}
	})
	t.Run("HTTPS_PROXY wins", func(t *testing.T) {
		t.Setenv("HTTPS_PROXY", "")
		t.Setenv("https_proxy", "http://lower.example:3128")
		if got := egressProxyRedacted(); got != "http://lower.example:3128" {
			t.Errorf("HTTPS_PROXY empty, https_proxy = %q", got)
		}
	})
}

func TestEgressClaimLineShapes(t *testing.T) {
	t.Run("full", func(t *testing.T) {
		stubEgress(t, func(p egressProbeDef) (int, error) { return http.StatusOK, nil })
		line := EgressClaimLine()
		if !strings.HasPrefix(line, "- egress: full — ") {
			t.Errorf("full claim line = %q", line)
		}
		if !strings.Contains(line, "factory egress") {
			t.Errorf("claim line must point at the verb for the per-host table: %q", line)
		}
	})
	t.Run("restricted", func(t *testing.T) {
		stubEgress(t, func(p egressProbeDef) (int, error) {
			if p.kind == "artifact" {
				return fenceForbidden(p)
			}
			return http.StatusOK, nil
		})
		line := EgressClaimLine()
		if !strings.HasPrefix(line, "- egress: restricted on the drainer box — ") {
			t.Errorf("restricted claim line = %q", line)
		}
		if !strings.Contains(line, "artifact blocked") {
			t.Errorf("claim line must name the fenced group so the session can branch: %q", line)
		}
		if !strings.Contains(line, "opencode/AGENTS.md") {
			t.Errorf("claim line must point at the skipped convention: %q", line)
		}
	})
	t.Run("offline", func(t *testing.T) {
		stubEgress(t, fenceTimeout)
		line := EgressClaimLine()
		if !strings.HasPrefix(line, "- egress: offline on the drainer box — ") {
			t.Errorf("offline claim line = %q", line)
		}
		if !strings.Contains(line, "check the proxy") {
			t.Errorf("offline claim line must say what to check: %q", line)
		}
	})
}

// A probe that panics must degrade to a bounded "error" row, not kill the
// drain pass: the panic guard lives inside the probe goroutine, so the
// claim line just renders the degraded verdict.
func TestEgressClaimLineSurvivesProbePanic(t *testing.T) {
	stubEgress(t, func(p egressProbeDef) (int, error) {
		if p.host == "raw.githubusercontent.com" {
			panic("http.Transport went sideways")
		}
		return http.StatusOK, nil
	})
	line := EgressClaimLine()
	if !strings.HasPrefix(line, "- egress: restricted on the drainer box — ") {
		t.Fatalf("panic must degrade the verdict, got %q", line)
	}
	if !strings.Contains(line, "artifact error (raw.githubusercontent.com)") {
		t.Errorf("claim line must name the degraded host so the session can branch: %q", line)
	}
}

func TestEgressVerdictErrorText(t *testing.T) {
	err := &EgressVerdictError{Verdict: "restricted", Code: 1}
	if got := err.Error(); !strings.Contains(got, "restricted") || !strings.Contains(got, "exit 1") {
		t.Errorf("EgressVerdictError text = %q, want verdict + exit", got)
	}
}

func TestClaimContextRendersEgressBetweenBaseAndLogbook(t *testing.T) {
	ctx := claimContext("42", 3, "/tmp/slot-3", "master", "abc123", "origin/master",
		"- egress: full — canned", "/tmp/slot-3/.opencode/STATE-42-stamp.md")
	base := strings.Index(ctx, "- base: ")
	egress := strings.Index(ctx, "- egress: full — canned")
	logbook := strings.Index(ctx, "- logbook: ")
	if base < 0 || egress < 0 || logbook < 0 {
		t.Fatalf("claim context missing its lines:\n%s", ctx)
	}
	if !(base < egress && egress < logbook) {
		t.Errorf("egress line must sit between base and logbook:\n%s", ctx)
	}

	omitted := claimContext("42", 3, "/tmp/slot-3", "master", "abc123", "origin/master",
		"", "/tmp/slot-3/.opencode/STATE-42-stamp.md")
	if strings.Contains(omitted, "- egress:") {
		t.Errorf("an empty egress string must omit the line:\n%s", omitted)
	}
}
