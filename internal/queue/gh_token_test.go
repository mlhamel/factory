package queue

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The #881 harness: a counting gh-app-token stub whose every mint
// prints a distinct v1.token-<n>, and a gh stub that logs its argv
// and the GH_TOKEN it was handed (the token-receipt file is the
// positive control — a leak check must never grep it, only the
// surfaces the product owns: trace, stdout, stderr, the argv logs).
const ghTokenStubBody = `if [ -n "${GH_STUB_TOKEN_LOG:-}" ]; then echo "$*" >> "${GH_STUB_TOKEN_LOG}"; fi
n=$(cat "${GH_STUB_TOKEN_COUNT:?}" 2>/dev/null || echo 0)
n=$((n+1))
echo "$n" > "${GH_STUB_TOKEN_COUNT}"
if [ -n "${GH_STUB_TOKEN_RC:-}" ]; then
  printf '%s' "${GH_STUB_TOKEN_ERR:-}" >&2
  exit "${GH_STUB_TOKEN_RC}"
fi
echo "v1.token-${n}"`

const ghCountingStubBody = `if [ -n "${GH_STUB_GH_LOG:-}" ]; then echo "gh $*" >> "${GH_STUB_GH_LOG}"; fi
if [ -n "${GH_STUB_TOKEN_SEEN:-}" ]; then printf '%s\n' "$GH_TOKEN" >> "${GH_STUB_TOKEN_SEEN}"; fi
n=$(cat "${GH_STUB_GH_COUNT:?}" 2>/dev/null || echo 0)
n=$((n+1))
echo "$n" > "${GH_STUB_GH_COUNT}"
if [ -n "${GH_STUB_GH_RC:-}" ] && [ "$n" -le "${GH_STUB_GH_FAIL_FIRST:-1}" ]; then
  printf '%s\n' "${GH_STUB_GH_MSG:-}" >&2
  exit "${GH_STUB_GH_RC}"
fi
echo "${GH_STUB_GH_BODY:-gh-ok}"`

type ghStubFiles struct {
	tokenCount string
	tokenLog   string
	tokenSeen  string
	ghLog      string
	ghCount    string
}

// ghMintHarness wires both stubs the way the gh verbs see them: the
// gh stub on a stubs-only PATH, the token helper as e.TokenBin.
func ghMintHarness(t *testing.T, repo string) (*Env, ghStubFiles) {
	t.Helper()
	dir := t.TempDir()
	bin := stubPath(t)
	stubBin(t, bin, "gh", ghCountingStubBody)
	f := ghStubFiles{
		tokenCount: filepath.Join(dir, "token-count"),
		tokenLog:   filepath.Join(dir, "token-log"),
		tokenSeen:  filepath.Join(dir, "gh-token-seen"),
		ghLog:      filepath.Join(dir, "gh-log"),
		ghCount:    filepath.Join(dir, "gh-count"),
	}
	t.Setenv("GH_STUB_TOKEN_COUNT", f.tokenCount)
	t.Setenv("GH_STUB_TOKEN_LOG", f.tokenLog)
	t.Setenv("GH_STUB_TOKEN_SEEN", f.tokenSeen)
	t.Setenv("GH_STUB_GH_LOG", f.ghLog)
	t.Setenv("GH_STUB_GH_COUNT", f.ghCount)
	e := &Env{TokenBin: stubTokenBody(t, dir, ghTokenStubBody), Repo: repo}
	return e, f
}

func stubFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(b)
}

func stubCount(t *testing.T, path string) int {
	t.Helper()
	s := strings.TrimSpace(stubFile(t, path))
	if s == "" {
		return 0
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return n
}

func stubLines(t *testing.T, path string) []string {
	t.Helper()
	s := strings.TrimSpace(stubFile(t, path))
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// TestGhAppMintsOnceAcrossCalls: two GhApp calls in one Env share the
// minted token — exactly one helper run, two gh spawns, and gh twice
// received the same mint (issue #881 acceptance 1).
func TestGhAppMintsOnceAcrossCalls(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")

	for i := 0; i < 2; i++ {
		out, err := GhApp(e, "issue", "view", "295")
		if err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		if out != "gh-ok" {
			t.Fatalf("call %d out = %q — want the gh stub's stdout", i+1, out)
		}
	}

	if n := stubCount(t, f.tokenCount); n != 1 {
		t.Fatalf("token helper ran %d times — one mint must serve both calls", n)
	}
	if lines := stubLines(t, f.ghLog); len(lines) != 2 || lines[0] != "gh issue view 295" {
		t.Fatalf("gh log:\n%s", stubFile(t, f.ghLog))
	}
	wantSeen := []string{"v1.token-1", "v1.token-1"}
	if seen := stubLines(t, f.tokenSeen); len(seen) != 2 || !equalLines(seen, wantSeen) {
		t.Fatalf("gh received %q — want %q", stubFile(t, f.tokenSeen), wantSeen)
	}
	if log := stubFile(t, f.tokenLog); log != "token --repo mlhamel/factory\n" {
		t.Fatalf("mint argv = %q — want the repo-scoped helper call", log)
	}
}

// TestGhAppBareEnvMintsPlainToken: with no Repo and no RepoDir there
// is no slug to derive — the helper runs bare, no --repo flag.
func TestGhAppBareEnvMintsPlainToken(t *testing.T) {
	e, f := ghMintHarness(t, "")

	if _, err := GhApp(e, "issue", "view", "295"); err != nil {
		t.Fatalf("GhApp: %v", err)
	}
	if log := stubFile(t, f.tokenLog); log != "token\n" {
		t.Fatalf("mint argv = %q — want the bare helper call", log)
	}
}

// TestGhAppTraceMintsOnceAndNeverPrintsTheToken (acceptance 2 + 3):
// two gh calls, one mint line, the mint absent from the gh tally, and
// the token value on none of the product's surfaces — trace, stdout,
// or the argv logs.
func TestGhAppTraceMintsOnceAndNeverPrintsTheToken(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	trace := &bytes.Buffer{}
	e.Verbose = true
	e.TraceOut = trace
	tr := e.startTrace("list")

	stdout := ""
	for i := 0; i < 2; i++ {
		out, err := GhApp(e, "issue", "view", "295")
		if err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		stdout += out
	}
	tr.summary()

	raw := trace.String()
	if lines := strings.Split(strings.TrimSpace(raw), "\n"); lines[0] != "queue: list: verbose" {
		t.Fatalf("first trace line = %q", lines[0])
	}
	if n := strings.Count(raw, "queue: list: mint token --repo mlhamel/factory — ok in "); n != 1 {
		t.Fatalf("%d mint lines in the trace:\n%s", n, raw)
	}
	if n := strings.Count(raw, "queue: list: gh issue view 295 — ok in "); n != 2 {
		t.Fatalf("%d gh lines in the trace:\n%s", n, raw)
	}
	last := strings.Split(strings.TrimSpace(raw), "\n")
	want := last[len(last)-1]
	if !strings.Contains(want, "done — ") || !strings.Contains(want, "2 gh calls") {
		t.Fatalf("summary line = %q — the mint must not enter the gh tally", want)
	}

	for _, surface := range []string{stdout, raw, stubFile(t, f.tokenLog), stubFile(t, f.ghLog)} {
		if strings.Contains(surface, "v1.token-") {
			t.Fatalf("the minted token leaked onto a product surface")
		}
	}
	if seen := stubLines(t, f.tokenSeen); len(seen) != 2 || seen[0] != "v1.token-1" || seen[1] != "v1.token-1" {
		t.Fatalf("gh token receipt = %q — the minted token must reach gh via GH_TOKEN", stubFile(t, f.tokenSeen))
	}
}

// TestGhAppFailedMintNeverSpawnsGh (acceptance 4): a failed helper
// answers before gh runs, the stderr rides the error with withStderr
// hygiene, and the failure is not cached — clearing the stub RC lets
// the next call mint fresh and succeed.
func TestGhAppFailedMintNeverSpawnsGh(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	trace := &bytes.Buffer{}
	e.Verbose = true
	e.TraceOut = trace
	e.startTrace("list")

	t.Setenv("GH_STUB_TOKEN_RC", "7")
	t.Setenv("GH_STUB_TOKEN_ERR", "boom: not accessible")
	out, err := GhApp(e, "issue", "close", "295", "--reason", "not planned")
	if err == nil {
		t.Fatal("the stub exits 7 — err must not be nil")
	}
	if want := "exit status 7: boom: not accessible"; err.Error() != want {
		t.Fatalf("err = %q — want %q (the helper stderr must ride along)", err.Error(), want)
	}
	if out != "" {
		t.Fatalf("out = %q — the stub writes nothing to stdout", out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("errors.As must reach the *exec.ExitError with code 7 — got %#v", err)
	}
	if _, statErr := os.Stat(f.ghLog); !os.IsNotExist(statErr) {
		t.Fatalf("gh ran %q — a failed mint must answer before any gh spawn", f.ghLog)
	}
	if !strings.Contains(trace.String(), "mint token --repo mlhamel/factory — error in ") {
		t.Fatalf("trace missing the failed mint:\n%s", trace.String())
	}

	t.Setenv("GH_STUB_TOKEN_RC", "")
	out, err = GhApp(e, "issue", "view", "295")
	if err != nil || out != "gh-ok" {
		t.Fatalf("after the recovery call: out = %q, err = %v — the failed mint must not be cached", out, err)
	}
	if n := stubCount(t, f.ghCount); n != 1 {
		t.Fatalf("gh ran %d times — only the recovery call should spawn", n)
	}
}

// TestGhAppEmptyMintIsAnError: a helper that exits 0 but prints
// nothing never pushes gh onto ambient or empty credentials — an
// explicit error, no spawn, and nothing cached.
func TestGhAppEmptyMintIsAnError(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	empty := stubTokenBody(t, t.TempDir(), ":")

	good := e.TokenBin
	e.TokenBin = empty
	out, err := GhApp(e, "issue", "view", "295")
	if err == nil {
		t.Fatal("the empty mint must fail")
	}
	if !strings.Contains(err.Error(), "no token printed by") {
		t.Fatalf("err = %v — want the explicit empty-token message", err)
	}
	if out != "" {
		t.Fatalf("out = %q", out)
	}
	if _, statErr := os.Stat(f.ghLog); !os.IsNotExist(statErr) {
		t.Fatalf("gh ran with an empty credential — %q exists", f.ghLog)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		t.Fatal("an empty mint is the mint's own error — not an *exec.ExitError")
	}

	e.TokenBin = good
	if out, err = GhApp(e, "issue", "view", "295"); err != nil || out != "gh-ok" {
		t.Fatalf("after swapping in a working helper: out = %q, err = %v", out, err)
	}
}

// TestGhAppMintsInProcessWhenNoHelperExists (#891 acceptance 1): an
// empty TokenBin — the resolver's honest no-helper answer, no checkout
// consulted — steers the mint to the built-in ghapp implementation run
// in process: the ambient GITHUB_API/GITHUB_APP_ID/GITHUB_APP_KEY_FILE
// trio drives the whole mint chain (the appMintStub stands in for
// api.github.com) and the minted token still reaches the gh spawn as
// GH_TOKEN. A helper-less host needs nothing on disk: no gh-app-token
// binary, no repo checkout.
func TestGhAppMintsInProcessWhenNoHelperExists(t *testing.T) {
	dir := t.TempDir()
	bin := stubPath(t)
	stubBin(t, bin, "gh", ghCountingStubBody)
	tokenSeen := filepath.Join(dir, "gh-token-seen")
	ghLog := filepath.Join(dir, "gh-log")
	t.Setenv("GH_STUB_TOKEN_SEEN", tokenSeen)
	t.Setenv("GH_STUB_GH_LOG", ghLog)
	key := filepath.Join(dir, "app-key.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	t.Setenv("GITHUB_APP_ID", "123")
	appMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`)

	e := &Env{Repo: "mlhamel/factory"}
	out, err := GhApp(e, "issue", "view", "295")
	if err != nil {
		t.Fatalf("GhApp: %v", err)
	}
	if out != "gh-ok" {
		t.Fatalf("out = %q — want the gh stub's stdout", out)
	}
	if e.ghToken != "tok-301" {
		t.Fatalf("cached token = %q — want tok-301 (minted in process)", e.ghToken)
	}
	if got := strings.Join(stubLines(t, tokenSeen), " "); got != "tok-301" {
		t.Fatalf("GH_TOKEN seen by gh = %q — want the single spawn carrying the minted token", got)
	}
}

// TestGhAppInProcessMintErrorIsASingleLoudLine (#891): a failed ambient
// mint — no app id anywhere, no conf file — flattens to one single-line
// error keeping the verbatim "ghapp: ERROR: " text (appMintInProc's
// contract), is not an *exec.ExitError (nothing was spawned), never
// runs gh and caches nothing.
func TestGhAppInProcessMintErrorIsASingleLoudLine(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // no ~/.config/openhands/github-app.conf
	t.Setenv("GITHUB_APP_ID", "") // resolved empty: the ambient leg dies
	key := filepath.Join(t.TempDir(), "app-key.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	appMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`)

	dir := t.TempDir()
	bin := stubPath(t)
	stubBin(t, bin, "gh", ghCountingStubBody)
	ghLog := filepath.Join(dir, "gh-log")
	t.Setenv("GH_STUB_GH_LOG", ghLog)

	e := &Env{Repo: "mlhamel/factory"}
	out, err := GhApp(e, "issue", "view", "295")
	if err == nil {
		t.Fatal("the failed ambient mint must fail")
	}
	if out != "" {
		t.Fatalf("out = %q", out)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Fatalf("err = %q — the mint error must stay one line", err.Error())
	}
	if !strings.Contains(err.Error(), "ghapp: ERROR: ") {
		t.Fatalf("err = %q — want the verbatim ghapp error text", err.Error())
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		t.Fatal("an in-process mint failure is not an *exec.ExitError")
	}
	if _, statErr := os.Stat(ghLog); !os.IsNotExist(statErr) {
		t.Fatalf("gh ran on a failed mint — %q exists", ghLog)
	}
	if e.ghToken != "" {
		t.Fatalf("cached token %q — a failed mint caches nothing", e.ghToken)
	}
}

// TestCheckGhPrereqHelperGate (#891): an empty TokenBin is the
// built-in-mint steering value — the GitHub verbs must not die for it —
// while an explicit override naming a helper that is not there is a
// stale value that still dies loudly (clean's strict contract).
func TestCheckGhPrereqHelperGate(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)

	empty := &Env{Repo: "mlhamel/factory"}
	if err := checkGhPrereqs(empty, "issue artifacts need"); err != nil {
		t.Fatalf("empty TokenBin: %v — the in-process mint needs no helper, the check passes", err)
	}

	stale := &Env{Repo: "mlhamel/factory", TokenBin: filepath.Join(t.TempDir(), "gh-app-token")}
	err := checkGhPrereqs(stale, "issue artifacts need")
	if err == nil || err.Error() != fmt.Sprintf("GitHub App helper not found (%s) — run: factory setup to install the gh-app-token helper", stale.TokenBin) {
		t.Fatalf("stale override: want the loud die, got err %v", err)
	}
}

// TestGhAppTokenTTLRefreshes (acceptance 5): mints within the 55-minute
// window are served from the cache; an expired one re-mints before the
// next gh call, so a --watch render loop never rides a stale token.
func TestGhAppTokenTTLRefreshes(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	backdate := func(d time.Duration) {
		e.ghTokenMu.Lock()
		defer e.ghTokenMu.Unlock()
		e.ghTokenAt = e.ghTokenAt.Add(-d)
	}
	run := func(when string) string {
		t.Helper()
		out, err := GhApp(e, "issue", "view", "295")
		if err != nil {
			t.Fatalf("%s: %v", when, err)
		}
		return out
	}

	_ = run("first")
	backdate(30 * time.Minute)
	_ = run("within TTL")
	if n := stubCount(t, f.tokenCount); n != 1 {
		t.Fatalf("token helper ran %d times before TTL expiry — the cache must hold", n)
	}
	e.ghTokenMu.Lock()
	cached := e.ghToken
	e.ghTokenMu.Unlock()
	if cached != "v1.token-1" {
		t.Fatalf("cache = %q — want the first mint", cached)
	}

	backdate(56 * time.Minute)
	_ = run("past TTL")
	if n := stubCount(t, f.tokenCount); n != 2 {
		t.Fatalf("token helper ran %d times — a token past its TTL must re-mint", n)
	}
	seen := stubLines(t, f.tokenSeen)
	if len(seen) != 3 || seen[0] != "v1.token-1" || seen[1] != "v1.token-1" || seen[2] != "v1.token-2" {
		t.Fatalf("gh token receipts = %q", stubFile(t, f.tokenSeen))
	}
}

// TestGhAppRetriesOnceWhenGhRejectsTheToken: a 401-class rejection
// voids the cached token, mints a fresh one, and retries the call
// once — both attempts logged, the retry served by the new mint.
func TestGhAppRetriesOnceWhenGhRejectsTheToken(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	t.Setenv("GH_STUB_GH_RC", "1")
	t.Setenv("GH_STUB_GH_MSG", "gh: HTTP 401: Bad credentials (https://docs.github.com/graphql)")

	out, err := GhApp(e, "issue", "view", "295")
	if err != nil || out != "gh-ok" {
		t.Fatalf("out = %q, err = %v — the 401 retry must succeed", out, err)
	}
	if n := stubCount(t, f.ghCount); n != 2 {
		t.Fatalf("gh ran %d times — one rejection, one retry", n)
	}
	if n := stubCount(t, f.tokenCount); n != 2 {
		t.Fatalf("token helper ran %d times — the rejected mint must be refreshed", n)
	}
	wantSeen := []string{"v1.token-1", "v1.token-2"}
	if seen := stubLines(t, f.tokenSeen); !equalLines(seen, wantSeen) {
		t.Fatalf("gh token receipts = %v — want %v", seen, wantSeen)
	}
	if lines := stubLines(t, f.ghLog); len(lines) != 2 || lines[0] != "gh issue view 295" {
		t.Fatalf("gh log:\n%s", stubFile(t, f.ghLog))
	}
}

// TestGhAppCombinedRetriesOnce: the combined stream lands gh's
// rejection message in out, and the same one-shot refresh applies.
func TestGhAppCombinedRetriesOnce(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	t.Setenv("GH_STUB_GH_RC", "1")
	t.Setenv("GH_STUB_GH_MSG", "gh: Bad credentials")

	out, err := ghAppCombined(e, "api", "repos/mlhamel/factory/pulls/99/reviews", "--jq", ".")
	if err != nil || out != "gh-ok" {
		t.Fatalf("out = %q, err = %v — the combined-stream retry must succeed", out, err)
	}
	if n := stubCount(t, f.ghCount); n != 2 {
		t.Fatalf("gh ran %d times — one rejection, one retry", n)
	}
	if n := stubCount(t, f.tokenCount); n != 2 {
		t.Fatalf("token helper ran %d times", n)
	}
}

// TestGhApp403NeverRetries: a permission rejection is not a bad
// token — no re-mint, no hammering the API with a retry.
func TestGhApp403NeverRetries(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	t.Setenv("GH_STUB_GH_RC", "1")
	t.Setenv("GH_STUB_GH_FAIL_FIRST", "99")
	t.Setenv("GH_STUB_GH_MSG", "gh: HTTP 403: Resource not accessible by integration")

	_, err := GhApp(e, "issue", "close", "295")
	if err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("err = %v — the 403 must surface, not retry", err)
	}
	if n := stubCount(t, f.ghCount); n != 1 {
		t.Fatalf("gh ran %d times — a 403 must not retry", n)
	}
	if n := stubCount(t, f.tokenCount); n != 1 {
		t.Fatalf("token helper ran %d times — a 403 must not re-mint", n)
	}
}

// TestGhChildEnvDropsAmbientTokenVars: gh's spawn env strips every
// ambient token variable and appends exactly one GH_TOKEN — the
// minted one — so the credential lookup cannot fall through.
func TestGhChildEnvDropsAmbientTokenVars(t *testing.T) {
	t.Setenv("GH_TOKEN", "ambient-gh")
	t.Setenv("GITHUB_TOKEN", "ambient-github")
	t.Setenv("GH_ENTERPRISE_TOKEN", "ambient-gh-ent")
	t.Setenv("GITHUB_ENTERPRISE_TOKEN", "ambient-github-ent")
	t.Setenv("FACTORY_KEEP", "keep")

	env := ghChildEnv("minted-token")
	minted := 0
	for _, kv := range env {
		if kv == "GH_TOKEN=minted-token" {
			minted++
		}
	}
	if minted != 1 {
		t.Fatalf("GH_TOKEN=minted-token appears %d times in %#v", minted, env)
	}
	for _, stale := range []string{"GITHUB_TOKEN=", "GH_ENTERPRISE_TOKEN=", "GITHUB_ENTERPRISE_TOKEN=", "ambient-"} {
		for _, kv := range env {
			if strings.HasPrefix(kv, stale) {
				t.Fatalf("ambient token variable leaked into the child env: %q", kv)
			}
		}
	}
	found := false
	for _, kv := range env {
		if kv == "FACTORY_KEEP=keep" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the rest of the env must survive: %#v", env)
	}
}

// TestWatchRendersShareOneMint: Watch reuses one Env across renders,
// so the token minted for render one still serves render two — two
// renders, four gh calls, one helper run (issue #881 acceptance 5,
// the --watch path).
func TestWatchRendersShareOneMint(t *testing.T) {
	e, f := ghMintHarness(t, "mlhamel/factory")
	renders := 0
	spec := WatchSpec{
		Interval: time.Second,
		Render: func() (string, int, error) {
			renders++
			for i := 0; i < 2; i++ {
				if _, err := GhApp(e, "issue", "list", "--label", "agent-ready"); err != nil {
					return "", 0, err
				}
			}
			return "frame\n", 0, nil
		},
		Stdout: io.Discard,
		Limit:  2,
		IsTTY:  func() bool { return true },
		Wait:   func(time.Duration) bool { return true },
	}

	code, err := Watch(spec)
	if err != nil || code != 0 {
		t.Fatalf("Watch: code %d, err %v", code, err)
	}
	if renders != 2 {
		t.Fatalf("renders = %d — want 2", renders)
	}
	if n := stubCount(t, f.tokenCount); n != 1 {
		t.Fatalf("token helper ran %d times — one mint must serve both renders", n)
	}
	if lines := stubLines(t, f.ghLog); len(lines) != 4 {
		t.Fatalf("gh log:\n%s", stubFile(t, f.ghLog))
	}
}
