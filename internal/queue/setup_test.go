package queue

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const setupGhStubBody = `if [ "$1" = "--version" ]; then
  echo "gh version 2.106.0 (2025-11-13)"
  exit 0
fi
if [ "$1 $2" = "repo view" ]; then
  [ -n "$GH_STUB_FAIL" ] && exit 1
  printf '{"nameWithOwner":"%s"}\n' "$3"
  exit 0
fi
if [ "$1 $2" = "label list" ]; then
  cat "${GH_LABEL_LIST_FILE:?}"
  exit 0
fi
if [ "$1 $2" = "label create" ]; then
  if [ -n "$GH_LABEL_LOG" ]; then printf '%s\n' "$*" >> "$GH_LABEL_LOG"; fi
  exit 0
fi
if [ "$1" = "api" ]; then
  if [ -n "$GH_STUB_API_LOG" ]; then echo "$2" >> "$GH_STUB_API_LOG"; fi
  case "$2" in
  */installation)
    # #779 pin: GET /repos/{owner}/{repo}/installation requires App JWT
    # auth — a call authenticating with an installation token (what the
    # gh-app-token gh mode injects) must die here the way the real
    # endpoint does. The app preflight proves the installation by
    # minting a repo-scoped token instead, so any code path that lands
    # back on this endpoint fails loudly rather than faking success.
    echo "gh api: GET $2: 401 Could not use authentication: A JSON web token could not be decoded" >&2
    exit 1
    ;;
  repos/*/contents/*)
    for miss in ${GH_STUB_CONTENTS_404:-}; do
      case "$2" in
      *"$miss"*)
        echo "${GH_STUB_CONTENTS_404_MSG:-gh api: GET $2: 404 Not Found}" >&2
        exit 1
        ;;
      esac
    done
    rc="${GH_STUB_CONTENTS_RC:-0}"
    if [ "$rc" != "0" ]; then
      echo "gh api: GET $2: simulated api failure" >&2
      echo "second-diagnostic line from the network layer" >&2
      exit "$rc"
    fi
    printf '{"name":"stub"}\n'
    exit 0
    ;;
  repos/*)
    rc="${GH_STUB_BRANCH_RC:-0}"
    if [ "$rc" != "0" ]; then
      echo "gh api: GET $2: simulated api failure" >&2
      exit "$rc"
    fi
    body='{"default_branch":"main"}'
    if [ -n "$GH_STUB_BRANCH" ]; then body="$GH_STUB_BRANCH"; fi
    printf '%s\n' "$body"
    exit 0
    ;;
  esac
fi
echo "gh stub: unexpected args: $*" >&2
exit 1
`

func setupEnv(t *testing.T, repo string) (*Env, string, string, string, string) {
	t.Helper()
	// #858: the provider stage prompts only with a terminal on stdin —
	// not under `go test`, whatever the invoking shell carries. Pin the
	// probe non-TTY for every Setup call in the shared fixture; the
	// prompt tests re-pin it themselves via pinSetupHooks.
	pinSetupIsTTY(t, false)
	// The restart guard a write-mode pass runs (alignRespondUnit →
	// guardRespondQueue) derives its lock paths from the process HOME —
	// stateQueueBase, not Env.LockFile. Pin the fixture home so those
	// locks and the state root land in the fixture instead of the real
	// home or, with an empty ambient HOME, the package dir (#746
	// review: the untracked internal/queue/.local leak).
	t.Setenv("HOME", t.TempDir())
	// (#890) appPrevHelperPath reads XDG_CONFIG_HOME before HOME —
	// unpinned, the recorded-previous-helper file lands in the
	// invoking shell's XDG dir instead of the fixture.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "xdg"))
	// (#890) The GitHub App wiring drives git config --global; the
	// stub dir is PATH-exhaustive, so the real binary joins it first
	// (setupEnvGitRepo's pattern) and the wiring writes land in the
	// fixture home's .gitconfig. Resolve before stubPath pins PATH.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := stubPath(t)
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	stubBin(t, bin, "gh", setupGhStubBody)
	stubBin(t, bin, "opencode", "exit 0")
	tokenPath := stubToken(t, bin)
	sysLog := stubSystemctl(t, bin)
	// #699: the queue install inside Setup adopts the gvisor default, so
	// the shared fixture runs a docker daemon with runsc registered.
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
	// #745: the sandbox preflight setup embeds checks python3 with a bare
	// LookPath — stub the boundary so the report is deterministic here.
	stubBin(t, bin, "python3", "exit 0")
	// #746: the key preflight finding is an action item, so the shared
	// fixture presents a real 0600 key — the tests that exercise key
	// findings point GITHUB_APP_KEY_FILE elsewhere themselves.
	key := filepath.Join(t.TempDir(), "app-key.pem")
	if err := os.WriteFile(key, []byte("stub-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	// #883: appCredentialsResolve reads the App id from the ambient env
	// before the conf fallback, and nothing here seeds the conf — pin
	// the id or the fixture only stays hermetic where the invoking
	// shell leaks one in: the mint probe passed but every report read
	// "the App id is not on record" on a clean CI runner.
	t.Setenv("GITHUB_APP_ID", "999999")
	listFile := filepath.Join(t.TempDir(), "labels.json")
	t.Setenv("GH_LABEL_LIST_FILE", listFile)
	logFile := filepath.Join(t.TempDir(), "labels-created.log")
	t.Setenv("GH_LABEL_LOG", logFile)
	e := &Env{
		Repo:     repo,
		RepoDir:  t.TempDir(),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		LogDir:   filepath.Join(t.TempDir(), "logs"),
		TokenBin: tokenPath,
	}
	return e, bin, listFile, logFile, sysLog
}

func writeLabelList(t *testing.T, listFile string, names ...string) {
	t.Helper()
	rows := make([]string, len(names))
	for i, n := range names {
		rows[i] = `{"name":"` + n + `"}`
	}
	if err := os.WriteFile(listFile, []byte("["+strings.Join(rows, ",")+"]"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readCreatedLog(t *testing.T, logFile string) []string {
	t.Helper()
	body := readOrEmpty(t, logFile)
	if body == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(body, "\n"), "\n")
}

func wantCreateLog(repo string) []string {
	want := make([]string, 0, len(setupLabels))
	for _, l := range setupLabels {
		want = append(want, "label create "+l.name+" --repo "+repo+
			" --color "+l.color+" --description "+l.description)
	}
	return want
}

func TestSetupFreshInstallFull(t *testing.T) {
	e, bin, listFile, logFile, sysLog := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #745: the post-install preflight adopts the gvisor default, so the
	// fifth check needs the session-run script the other healthy fixtures
	// stage.
	sandboxStageScript(t, e, "1.2.3")

	out, hint, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatalf("fresh install must come back clean, with its report:\n%v\nout:\n%s", err, out)
	}
	for _, frag := range []string{
		"queue: setup for mlhamel/second-velocity",
		"labels: created agent-ready, agent-working, agent-done, agent-blocked, needs-human, needs-triage",
		"agents: created AGENTS.md with the tooling boundary",
		"template: created .github/ISSUE_TEMPLATE/agent-task.md",
		"label-state: created .github/workflows/label-state.yml",
		"label-state: created opencode/bin/enforce-label-state",
		"label-state: already pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)",
		"config: scaffolded factory.toml — every key commented out; uncomment to set",
		"queue: installed — the timer dispatches a pass every 5 minutes, each pass its own systemd-run unit",
		// #746: the consolidated report block closes the pass — one row
		// per step and no manual actions left on a fresh install.
		"queue: setup report",
		"  app: present",
		"  key: present",
		"  labels: created",
		"  agents: created",
		"  template: created",
		"  label-state: created",
		"  push: ✓",
		"  config: created",
		"  units: created",
		"  sandbox: ✓",
		"queue: remaining manual actions: none",
		"queue: setup ready",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if !strings.Contains(hint, "enable-linger") {
		t.Fatalf("hint: %q", hint)
	}
	if got := readCreatedLog(t, logFile); !equalLines(got, wantCreateLog(e.Repo)) {
		t.Fatalf("label create log:\ngot:  %v\nwant: %v", got, wantCreateLog(e.Repo))
	}
	agents := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	if !strings.Contains(agents, toolingBoundaryHeading) ||
		!strings.Contains(agents, "in `mlhamel/factory`, label `needs-triage`") {
		t.Fatalf("AGENTS.md:\n%s", agents)
	}
	tmpl := readOrEmpty(t, filepath.Join(e.RepoDir, ".github", "ISSUE_TEMPLATE", "agent-task.md"))
	if tmpl != string(agentTaskTemplate) {
		t.Fatal("seeded template differs from the embedded one")
	}
	cfgBody := readOrEmpty(t, filepath.Join(e.RepoDir, "factory.toml"))
	if cfgBody != repoConfigScaffold {
		t.Fatal("scaffolded factory.toml differs from the embedded repoConfigScaffold")
	}
	sysBody := readOrEmpty(t, sysLog)
	if !strings.Contains(sysBody, "--user daemon-reload") ||
		!strings.Contains(sysBody, "--user enable --now opencode-queue@mlhamel--second-velocity.timer") {
		t.Fatalf("systemctl log:\n%s", sysBody)
	}
}

// #744 credential preflight — both report lines land right after the
// `queue: setup for` header and never abort the run. The helpers
// resolve the key path exactly like the token helper (GITHUB_APP_KEY_FILE,
// then the container path, then ~/.config/openhands) and derive the
// install URL from the configured bot login, so each test pins
// GITHUB_APP_KEY_FILE and e.BotUser to keep the report deterministic.

func TestSetupReportsAppInstalled(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #890: the app preflight mints through the built-in ghapp in
	// process — the API stub counts the mint, the external token
	// helper is out of the picture entirely.
	e.TokenBin = ""
	appMintKey(t)
	stub := newAppMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`, nil)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	// #779: the mint is the proof — a working installation reports
	// installed without ever touching the JWT-only installation endpoint.
	want := "app: installed on mlhamel/second-velocity (installation token minted)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if stub.mints() == 0 {
		t.Fatalf("the app preflight never minted the installation token")
	}
}

func TestSetupReportsAppNotInstalledWithInstallURL(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: the helper's die for "no installation matches this repo",
	// verbatim.
	// #779: the built-in helper's die for "no installation matches this
	// repo", verbatim — the API stub installs the App for acme and
	// other-org only.
	e.TokenBin = ""
	appMintKey(t)
	newAppMintStub(t, `[{"id":201,"account":{"login":"acme"}},{"id":202,"account":{"login":"other-org"}}]`, nil)
	e.BotUser = "acme-cicd[bot]"

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: a not-yet-installed App is an action item — the pass
	// completes, the report stays on stdout.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("App finding must come back action-required: %v", err)
	}
	want := "app: not installed on mlhamel/second-velocity — open https://github.com/apps/acme-cicd/installations/new and install the App for this repo"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	// #881: with the mint refused, the label step degrades to the
	// report-only could-not-verify row instead of aborting the pass.
	if !strings.Contains(out, "labels: could not verify") {
		t.Fatalf("labels step must degrade to the could-not-verify row:\n%s", out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the missing App:\n%s", out)
	}
}

func TestSetupAppInstallURLFollowsDefaultBot(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: the built-in helper's die for "no installation matches this
	// repo", verbatim — the API stub installs the App for acme and
	// other-org only.
	e.TokenBin = ""
	appMintKey(t)
	newAppMintStub(t, `[{"id":201,"account":{"login":"acme"}},{"id":202,"account":{"login":"other-org"}}]`, nil)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: same action-item semantics for the default-bot install URL.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("App finding must come back action-required: %v", err)
	}
	want := "app: not installed on mlhamel/second-velocity — open https://github.com/apps/mlhamel-factory-agent/installations/new and install the App for this repo"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

func TestSetupReportsAppInstallationUnknown(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: a mint that fails outside the two not-installed dies — a
	// key the helper cannot read, a network error — stays in the
	// could-not-verify class. #890: the mint runs in process now, so
	// the invalid stub key from setupEnv fails at JWT signing, before
	// any byte leaves for the API — no API stub involved.
	e.TokenBin = ""

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: an unknown installation is an action item, not a hard error.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("App finding must come back action-required: %v", err)
	}
	if !strings.Contains(out, "app: installation unknown for mlhamel/second-velocity (") {
		t.Fatalf("stdout missing installation-unknown line:\n%s", out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the unknown installation:\n%s", out)
	}
}

func TestSetupReportsKeyPresentAtMode600(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	key := filepath.Join(t.TempDir(), "github-app.pem")
	if err := os.WriteFile(key, []byte("TOPSECRET-744-KEY"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "key: present at " + key + " (mode 600)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "TOPSECRET-744-KEY") {
		t.Fatalf("key bytes leaked into the report:\n%s", out)
	}
}

func TestSetupReportsKeyAbsent(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	key := filepath.Join(t.TempDir(), "github-app.pem")
	t.Setenv("GITHUB_APP_KEY_FILE", key)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: an absent key is an action item — the pass completes.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("key finding must come back action-required: %v", err)
	}
	want := "key: absent at " + key + " — put the GitHub App private key there (mode 600), see docs/github-app-opencode.md"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

func TestSetupReportsKeyModeNot600(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	key := filepath.Join(t.TempDir(), "github-app.pem")
	if err := os.WriteFile(key, []byte("key"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: a wrong key mode is an action item — the pass completes.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("key finding must come back action-required: %v", err)
	}
	want := "key: mode 644 at " + key + " — the key file must be visible only to the owner: chmod 600 " + key
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

func TestSetupReportsKeyNotRegularFile(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	key := filepath.Join(t.TempDir(), "github-app.pem")
	// a directory with perm 600 would read as "present" without the
	// regular-file guard — the discriminating case for the guard
	if err := os.Mkdir(key, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: a non-regular key path is an action item — the pass completes.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("key finding must come back action-required: %v", err)
	}
	want := "key: not a regular file at " + key + " — put the GitHub App private key there instead (mode 600)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the bad key path:\n%s", out)
	}
}

func TestSetupReportsGrantExcludedRepoAsNotInstalled(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: the helper's die for "installed, but the repo is outside the
	// grant" — mint succeeds, then the repo check refuses. Same action
	// as a missing installation: install / grant the App on this repo.
	e.TokenBin = ""
	appMintKey(t)
	newAppMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`, map[string]int{"/repos/mlhamel/second-velocity": 404})
	e.BotUser = "acme-cicd[bot]"

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("App finding must come back action-required: %v", err)
	}
	want := "app: not installed on mlhamel/second-velocity — open https://github.com/apps/acme-cicd/installations/new and install the App for this repo"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

// #779 regression pin, from both sides: the app preflight proves the
// installation by minting a repo-scoped token — in process through the
// built-in helper since #890 — and the gh stub, which refuses the
// JWT-only installation endpoint outright, is never asked anything. A
// regression that re-asks "is the App installed" with
// gh+installation-token auth dies in the stub with the real-world 401
// and turns the run into an installation-unknown action.
func TestSetupAppCheckMintsAndNeverQueriesInstallationEndpoint(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	apiLog := filepath.Join(t.TempDir(), "gh-api.log")
	t.Setenv("GH_STUB_API_LOG", apiLog)
	e.TokenBin = ""
	appMintKey(t)
	stub := newAppMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`, nil)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if stub.mints() == 0 {
		t.Fatalf("the app preflight never minted the installation token")
	}
	if calls := readFileOrFatal(t, apiLog); strings.Contains(calls, "/installation") {
		t.Fatalf("installation endpoint queried with helper auth (must be mint-only):\n%s", calls)
	}
	if !strings.Contains(out, "app: installed on mlhamel/second-velocity (installation token minted)") {
		t.Fatalf("stdout missing installed line:\n%s", out)
	}
}

// appMintStub is the compact api.github.com stand-in for the built-in
// (ambient) mint leg: the installations list, counted access_tokens
// mints and a per-path status override for the repo-reachability
// check. It mirrors internal/ghapp's stubAPI in ghapp_test.go — keep
// the two in step. JWT signing and parsing stay covered there; here
// only the wiring matters, and the ambient resolution is driven
// entirely by env — GITHUB_API points at the stub, GITHUB_APP_ID /
// GITHUB_APP_KEY_FILE come from setupEnv (and appMintKey).
type appMintStub struct {
	srv    *httptest.Server
	mu     sync.Mutex
	minted int
	insts  string
	status map[string]int
}

// newAppMintStub starts the stub, registers its shutdown and points
// the ambient resolution (a plain GITHUB_API) at it.
func newAppMintStub(t *testing.T, insts string, status map[string]int) *appMintStub {
	t.Helper()
	s := &appMintStub{insts: insts, status: status}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, s.insts)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			s.minted++
			fmt.Fprintf(w, `{"token":"tok-%s"}`,
				strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/app/installations/"), "/access_tokens"))
		case s.status != nil && s.status[r.URL.Path] != 0:
			w.WriteHeader(s.status[r.URL.Path])
			fmt.Fprint(w, `{"message":"stub refusal"}`)
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(s.srv.Close)
	t.Setenv("GITHUB_API", s.srv.URL)
	return s
}

// mints is the counted access_tokens POSTs — the proof the app
// preflight's probe mint ran (the mint that proves the installation).
func (s *appMintStub) mints() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.minted
}

// appMintKey writes the shared real test PEM over setupEnv's invalid
// stub key and re-pins the path: the ambient mint leg signs a real JWT
// in process, so the key file must parse.
func appMintKey(t *testing.T) {
	t.Helper()
	key := filepath.Join(t.TempDir(), "github-app.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
}

func readFileOrFatal(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// #742 push verification — the default stub answers the repo-root and
// contents API calls, so each case pins the failure it simulates with
// GH_STUB_* env vars and asserts one of the three report shapes:
// already pushed, written locally not yet pushed, or unable to verify;
// every case also proves setup continues after the line.

func TestSetupReportsLabelStateNotPushed(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_404", "label-state.yml enforce-label-state")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: unpushed label-state assets are an action item.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("label-state finding must come back action-required: %v", err)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the unpushed files:\n%s", out)
	}
}

func TestSetupReportsLabelStateNotPushedOnRealGh404(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_404", "label-state.yml enforce-label-state")
	t.Setenv("GH_STUB_CONTENTS_404_MSG", "gh: This repository is empty. (HTTP 404)")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("real-gh 404 form must come back action-required: %v\n%s", err, out)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "unable to verify") {
		t.Fatalf("real-gh 404 form degraded to unable-to-verify:\n%s", out)
	}
}

func TestSetupReportsLabelStateWorkflowMissingOnly(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_404", "label-state.yml")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: an unpushed label-state asset is an action item.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("label-state finding must come back action-required: %v", err)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "already pushed") {
		t.Fatalf("workflow-only miss must not read as pushed:\n%s", out)
	}
}

func TestSetupReportsLabelStateScriptMissingOnly(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_404", "enforce-label-state")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: an unpushed label-state asset is an action item.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("label-state finding must come back action-required: %v", err)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (opencode/bin/enforce-label-state)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "already pushed") {
		t.Fatalf("script-only miss must not read as pushed:\n%s", out)
	}
}

func TestSetupReportsLabelStateUnverifiedOnContentsError(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_RC", "7")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatalf("an api failure must degrade to a line, not abort: %v\n%s", err, out)
	}
	want := "label-state: unable to verify on mlhamel/second-velocity@main ("
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	// gh stderr arrived as two lines; the report must stay one.
	line := out[strings.Index(out, "label-state: unable to verify"):]
	if !strings.Contains(line[:strings.Index(line, "\n")], "second-diagnostic") {
		t.Fatalf("multi-line stderr not flattened to one report line:\n%s", out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the api failure:\n%s", out)
	}
}

func TestSetupReportsLabelStateUnverifiedOnBranchError(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_BRANCH_RC", "7")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatalf("an api failure must degrade to a line, not abort: %v\n%s", err, out)
	}
	want := "label-state: unable to verify on mlhamel/second-velocity ("
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

func TestSetupReportsLabelStateUnverifiedOnBadBranchBody(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_BRANCH", `{"id":831}`)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatalf("an unparsable body must degrade to a line, not abort: %v\n%s", err, out)
	}
	want := `label-state: unable to verify on mlhamel/second-velocity — unexpected gh output "{\"id\":831}"`
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

// #742/GH006: the push check reports but never commits — after setup,
// the freshly written files are still uncommitted in the repo.
func TestSetupLabelStatePushCheckLeavesFilesUncommitted(t *testing.T) {
	e, _, _ := setupEnvGitRepo(t, "mlhamel/second-velocity")
	t.Setenv("GH_STUB_CONTENTS_404", "label-state.yml enforce-label-state")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: the unpushed assets are an action item; the still-uncommitted
	// state below is exactly what the fix must finish.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("label-state finding must come back action-required: %v", err)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	status, _ := runOut("git", "-C", e.RepoDir, "status", "--porcelain", "-uall")
	for _, frag := range []string{
		"?? .github/workflows/label-state.yml",
		"?? opencode/bin/enforce-label-state",
	} {
		if !strings.Contains(status, frag) {
			t.Fatalf("git status missing %q (committed?):\n%s", frag, status)
		}
	}
}

func TestSetupIdempotentSecondRun(t *testing.T) {
	e, _, listFile, logFile, sysLog := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	firstAgents := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	firstConfig := readOrEmpty(t, filepath.Join(e.RepoDir, "factory.toml"))
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage")

	out, hint, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"labels: all 6 already present",
		"agents: tooling boundary already present",
		"template: already present (.github/ISSUE_TEMPLATE/agent-task.md)",
		"config: factory.toml already present — left as is",
		"units: skipped (--no-install)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if hint != "add the drainer later with: factory install\n" {
		t.Fatalf("hint: %q", hint)
	}
	if got := readCreatedLog(t, logFile); len(got) != 6 {
		t.Fatalf("label creates after re-run: %d, want 6 — no duplicates", len(got))
	}
	if got := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md")); got != firstAgents {
		t.Fatalf("AGENTS.md changed on re-run:\nfirst:\n%s\nsecond:\n%s", firstAgents, got)
	}
	if got := readOrEmpty(t, filepath.Join(e.RepoDir, "factory.toml")); got != firstConfig {
		t.Fatalf("factory.toml changed on re-run:\nfirst:\n%s\nsecond:\n%s", firstConfig, got)
	}
	if body := readOrEmpty(t, sysLog); strings.Contains(body, "daemon-reload") {
		t.Fatalf("systemd touched despite --no-install:\n%s", body)
	}
}

func TestSetupToolingRepoFlag(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{ToolingRepo: "acme/factory", NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	body := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	if !strings.Contains(body, "in `acme/factory`, label `needs-triage`") {
		t.Fatalf("boundary not substituted:\n%s", body)
	}
	if strings.Contains(body, "mlhamel/factory") {
		t.Fatalf("default tooling repo leaked through:\n%s", body)
	}
}

func TestSetupAppendsToExistingAGENTS(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	original := "# Game repo\n\nRules here.\n"
	if err := os.WriteFile(filepath.Join(e.RepoDir, "AGENTS.md"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agents: tooling boundary appended to AGENTS.md") {
		t.Fatalf("out: %s", out)
	}
	body := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	want := original + "\n" + toolingBoundaryHeading + "\n\n" +
		fmt.Sprintf(toolingBoundaryBody, "mlhamel/factory")
	if body != want {
		t.Fatalf("boundary appended with wrong spacing:\n%s", body)
	}
}

func TestSetupAppendsToAGENTSWithoutTrailingNewline(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	original := "# Game repo\n\nRules here."
	if err := os.WriteFile(filepath.Join(e.RepoDir, "AGENTS.md"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agents: tooling boundary appended to AGENTS.md") {
		t.Fatalf("out: %s", out)
	}
	body := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	want := original + "\n\n" + toolingBoundaryHeading + "\n\n" +
		fmt.Sprintf(toolingBoundaryBody, "mlhamel/factory")
	if body != want {
		t.Fatalf("boundary not separated by exactly one blank line:\n%s", body)
	}
}

func TestSetupProseHeadingMentionDoesNotSkip(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	original := "# Game repo\n\nNever write ## Tooling boundary in prose.\n"
	if err := os.WriteFile(filepath.Join(e.RepoDir, "AGENTS.md"), []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "agents: tooling boundary appended to AGENTS.md") {
		t.Fatalf("prose mention treated as the section:\n%s", out)
	}
	body := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	want := toolingBoundaryHeading + "\n\n" + fmt.Sprintf(toolingBoundaryBody, "mlhamel/factory")
	if !strings.HasSuffix(body, want) {
		t.Fatalf("boundary block not appended:\n%s", body)
	}
}

func TestSetupVerboseDetail(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	e.Verbose = true

	out, hint, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(hint, "queue: setup detail") {
		t.Fatalf("the install hint must stay plain:\n%s", hint)
	}
	want := e.VerboseTargets()
	if !strings.Contains(out, want) {
		t.Fatalf("verbose targets line missing:\nwant: %q\ngot:\n%s", want, out)
	}
	if !strings.Contains(out, "queue: setup for mlhamel/second-velocity") {
		t.Fatalf("the default header must stay, got:\n%s", out)
	}
}

func TestSetupNeverClobbersTemplate(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	dir := filepath.Join(e.RepoDir, ".github", "ISSUE_TEMPLATE")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "agent-task.md"), []byte("human content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "template: already present") {
		t.Fatalf("out: %s", out)
	}
	if got := readOrEmpty(t, filepath.Join(dir, "agent-task.md")); got != "human content\n" {
		t.Fatalf("template clobbered: %q", got)
	}
}

func TestSetupNoRepoDies(t *testing.T) {
	e, _, _, _, _ := setupEnv(t, "mlhamel/second-velocity")
	e.Repo = ""

	_, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err == nil || err.Error() != "cannot determine the repo — set QUEUE_REPO=owner/repo" {
		t.Fatalf("err: %v", err)
	}
}

func TestSetupGhProbeFailsFast(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	t.Setenv("GH_STUB_FAIL", "1")

	_, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err == nil || !strings.Contains(err.Error(), "cannot reach mlhamel/second-velocity") {
		t.Fatalf("err: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(e.RepoDir, "AGENTS.md")); !os.IsNotExist(statErr) {
		t.Fatal("AGENTS.md written despite the failed probe")
	}
}

func TestSetupLabelsMatchGitHubLabelsYml(t *testing.T) {
	body := readOrEmpty(t, filepath.Join("..", "..", ".github", "labels.yml"))
	if body == "" {
		t.Fatal("cannot read ../../.github/labels.yml")
	}
	parsed := parseLabelsYml(body)
	if len(parsed) != len(setupLabels) {
		t.Fatalf("labels.yml has %d entries, setupLabels has %d", len(parsed), len(setupLabels))
	}
	for _, want := range setupLabels {
		got, ok := parsed[want.name]
		if !ok {
			t.Fatalf("labels.yml misses %q", want.name)
		}
		if got.color != want.color || got.description != want.description {
			t.Fatalf("%s: yaml (%s, %s) != setupLabels (%s, %s)",
				want.name, got.color, got.description, want.color, want.description)
		}
	}
}

func parseLabelsYml(text string) map[string]struct{ color, description string } {
	out := map[string]struct{ color, description string }{}
	name := ""
	var cur struct{ color, description string }
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(line, "- name: "):
			if name != "" {
				out[name] = cur
			}
			name = strings.Trim(strings.TrimPrefix(line, "- name: "), `"`)
			cur = struct{ color, description string }{}
		case strings.HasPrefix(line, "  color: "):
			cur.color = strings.ToLower(strings.Trim(strings.Trim(strings.TrimPrefix(line, "  color: "), `"`), "#"))
		case strings.HasPrefix(line, "  description: "):
			cur.description = strings.Trim(strings.TrimPrefix(line, "  description: "), `"`)
		}
	}
	if name != "" {
		out[name] = cur
	}
	return out
}

func TestSetupEmbeddedTemplateMirrorsIssueTemplate(t *testing.T) {
	want := readOrEmpty(t, filepath.Join("..", "..", ".github", "ISSUE_TEMPLATE", "agent-task.md"))
	if want == "" {
		t.Fatal("cannot read ../../.github/ISSUE_TEMPLATE/agent-task.md")
	}
	if string(agentTaskTemplate) != want {
		t.Fatal("internal/queue/templates/agent-task.md drifted from .github/ISSUE_TEMPLATE/agent-task.md")
	}

	// The Task comment names the timing methodology for measurement tasks
	// (#282) — a prompt carrying the method, never /usr/bin/time.
	for _, w := range []string{
		"measure timings or counts, name the method",
		"bash `SECONDS` arithmetic around the run",
		"Finished 'test' profile",
		"grep -c",
		"-- --list",
		"Never assume `/usr/bin/time`",
	} {
		if !strings.Contains(want, w) {
			t.Errorf(".github/ISSUE_TEMPLATE/agent-task.md missing %q", w)
		}
	}
}

func TestSetupHelpSection(t *testing.T) {
	help := CommandHelp("setup")
	if help == "" {
		t.Fatal("no @cmd:setup section in help-cmds.txt")
	}
	if !strings.HasPrefix(help, "usage: factory setup [--tooling-repo owner/repo] [--provider anthropic|ollama|openai] [--model name] [--no-install] [--check]") {
		t.Fatalf("usage line:\n%s", help)
	}
	for _, frag := range []string{"arguments:", "env:", "example:"} {
		if !strings.Contains(help, frag) {
			t.Fatalf("help missing %q:\n%s", frag, help)
		}
	}
	// #746: the help documents the report shape, the exit codes and
	// the read-only --check probe.
	for _, frag := range []string{
		"consolidated report (#746)",
		"action required with the exact fix",
		"remaining-manual-actions list",
		"0 — everything is ready; 2 — the pass completed",
		"--check runs every step's verification read-only",
		// the help text keeps the file's line wrap after the "# "
		// markers are stripped, so this phrase is pinned across the wrap.
		"--check and --no-install\nare mutually exclusive",
	} {
		if !strings.Contains(help, frag) {
			t.Fatalf("help missing %q:\n%s", frag, help)
		}
	}
	if got := CommandUsage("setup"); got != "usage: factory setup [--tooling-repo owner/repo] [--provider anthropic|ollama|openai] [--model name] [--no-install] [--check]" {
		t.Fatalf("usage: %q", got)
	}
}

func readOrEmpty(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func equalLines(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// labelStateFixtures pin the two distributed files byte-for-byte to
// their factory sources, the same contract as the issue template
// above: the embedded copies drift and a test goes red, never the
// target repo.
func TestSetupEmbeddedLabelStateMirrorsWorkflow(t *testing.T) {
	want := readOrEmpty(t, filepath.Join("..", "..", ".github", "workflows", "label-state.yml"))
	if want == "" {
		t.Fatal("cannot read ../../.github/workflows/label-state.yml")
	}
	if string(labelStateWorkflow) != want {
		t.Fatal("internal/queue/templates/label-state.yml drifted from .github/workflows/label-state.yml")
	}
}

func TestSetupEmbeddedLabelStateMirrorsScript(t *testing.T) {
	want := readOrEmpty(t, filepath.Join("..", "..", "opencode", "bin", "enforce-label-state"))
	if want == "" {
		t.Fatal("cannot read ../../opencode/bin/enforce-label-state")
	}
	if string(enforceLabelStateScript) != want {
		t.Fatal("internal/queue/templates/enforce-label-state drifted from opencode/bin/enforce-label-state")
	}
}

// initGitRepo turns a setupEnv RepoDir into a real checkout: fixture
// commits run with the repo-local identity, nothing user-global. The
// label-state policy needs genuine git state — index and HEAD blobs —
// to tell the stale-refreshable case from the keep-your-hands-off one.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.name", "Queue Test"},
		{"config", "user.email", "queue-test@example.com"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

func gitCommitAll(t *testing.T, dir, msg string) {
	t.Helper()
	for _, args := range [][]string{
		{"add", "-A"},
		{"commit", "-qm", msg},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// setupEnvGitRepo is setupEnv with a real git on the stub PATH and the
// RepoDir turned into a committed-empty checkout: the label-state
// policy probes index/HEAD blobs both from the test's fixtures and
// from the production exec inside Setup, so the stub dir needs the
// real binary (e2eSetup's LookPath-before-stubPath trick — stubPath
// rewrites PATH, so capture the probe first).
func setupEnvGitRepo(t *testing.T, repo string) (*Env, string, string) {
	t.Helper()
	// (#890) setupEnv already symlinks the real git into the stub dir
	// for the wiring — a work-tree repo is all that's left to add.
	e, bin, listFile, _, _ := setupEnv(t, repo)
	writeLabelList(t, listFile)
	initGitRepo(t, e.RepoDir)
	return e, bin, listFile
}

func TestSetupLabelStateFreshFiles(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{labelStateWorkflowRel, labelStateScriptRel} {
		want := "label-state: created " + rel
		if !strings.Contains(out, want) {
			t.Fatalf("out missing %q:\n%s", want, out)
		}
	}
	wantBytes := map[string][]byte{
		labelStateWorkflowRel: labelStateWorkflow,
		labelStateScriptRel:   enforceLabelStateScript,
	}
	for rel, want := range wantBytes {
		path := filepath.Join(e.RepoDir, filepath.FromSlash(rel))
		if got := readOrEmpty(t, path); string(got) != string(want) {
			t.Fatalf("%s: %d bytes, want factory copy (%d)", rel, len(got), len(want))
		}
	}
}

func TestSetupLabelStateModes(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	for rel, mode := range map[string]os.FileMode{
		labelStateWorkflowRel: 0o644,
		labelStateScriptRel:   0o755,
	} {
		info, err := os.Stat(filepath.Join(e.RepoDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != mode {
			t.Fatalf("%s: mode %o, want %o", rel, got, mode)
		}
	}
}

func TestSetupLabelStateIdempotent(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{labelStateWorkflowRel, labelStateScriptRel} {
		if want := "label-state: already present (" + rel + ")"; !strings.Contains(out, want) {
			t.Fatalf("second run missing %q:\n%s", want, out)
		}
	}
}

func TestSetupLabelStateStaleRefreshed(t *testing.T) {
	e, _, _ := setupEnvGitRepo(t, "mlhamel/second-velocity")
	root := e.RepoDir
	// The target carries an old, committed version of both files.
	staleWorkflow := "name: label-state\non:\n  issues:\n    types: [opened]\n"
	staleScript := "#!/usr/bin/env bash\nset -euo pipefail\necho stale\n"
	writeLabelStateFixture(t, root, labelStateWorkflowRel, staleWorkflow, 0o644)
	writeLabelStateFixture(t, root, labelStateScriptRel, staleScript, 0o755)
	gitCommitAll(t, root, "seed stale label-state")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{labelStateWorkflowRel, labelStateScriptRel} {
		want := "label-state: refreshed stale " + rel + " (git-restorable — commit to apply)"
		if !strings.Contains(out, want) {
			t.Fatalf("out missing %q:\n%s", want, out)
		}
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateWorkflowRel))); got != string(labelStateWorkflow) {
		t.Fatalf("workflow not refreshed to the factory copy: %d bytes", len(got))
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateScriptRel))); got != string(enforceLabelStateScript) {
		t.Fatalf("script not refreshed to the factory copy: %d bytes", len(got))
	}
	// The refresh also restores the exec bit the stale copy dropped.
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(labelStateScriptRel)))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("script mode after refresh: %o, want 755", info.Mode().Perm())
	}
}

// TestSetupLabelStateStagedStaleRefreshed pins the policy edge where
// the stale bytes live only in the index (staged, not yet committed):
// still fully git-restorable, so setup refreshes.
func TestSetupLabelStateStagedStaleRefreshed(t *testing.T) {
	e, _, _ := setupEnvGitRepo(t, "mlhamel/second-velocity")
	root := e.RepoDir
	staleWorkflow := "name: label-state\non:\n  issues:\n    types: [opened]\n"
	writeLabelStateFixture(t, root, labelStateWorkflowRel, staleWorkflow, 0o644)
	// Staged copy: identical bytes to the working tree, but sitting in
	// the index through `add`, not through a commit.
	cmd := exec.Command("git", "-C", root, "add", "-A")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "label-state: refreshed stale " + labelStateWorkflowRel + " (git-restorable — commit to apply)"
	if !strings.Contains(out, want) {
		t.Fatalf("out missing %q:\n%s", want, out)
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateWorkflowRel))); got != string(labelStateWorkflow) {
		t.Fatalf("workflow not refreshed to the factory copy: %d bytes", len(got))
	}
}

func TestSetupLabelStateLocallyModifiedUntouched(t *testing.T) {
	e, _, _ := setupEnvGitRepo(t, "mlhamel/second-velocity")
	root := e.RepoDir
	// Committed copy C1, then an unstaged local edit C2: bytes exist in
	// no git object setup can reach — hands off.
	writeLabelStateFixture(t, root, labelStateWorkflowRel, "name: label-state\non: push\n", 0o644)
	gitCommitAll(t, root, "seed workflow")
	modified := "name: label-state\non:\n  push:\n  workflow_dispatch:\n"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(labelStateWorkflowRel)), []byte(modified), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "label-state: left locally modified " + labelStateWorkflowRel + " untouched — never clobbered"
	if !strings.Contains(out, want) {
		t.Fatalf("out missing %q:\n%s", want, out)
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateWorkflowRel))); got != modified {
		t.Fatal("locally modified workflow was clobbered")
	}
}

func TestSetupLabelStateUntrackedUntouched(t *testing.T) {
	e, _, _ := setupEnvGitRepo(t, "mlhamel/second-velocity")
	root := e.RepoDir
	// An untracked file at the target path: setup never overwrites
	// content that exists nowhere in git.
	untracked := "#!/usr/bin/env bash\necho hand-written, keep me\n"
	writeLabelStateFixture(t, root, labelStateScriptRel, untracked, 0o755)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "label-state: left untracked " + labelStateScriptRel + " untouched — never clobbered"
	if !strings.Contains(out, want) {
		t.Fatalf("out missing %q:\n%s", want, out)
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateScriptRel))); got != untracked {
		t.Fatal("untracked script was clobbered")
	}
}

// TestSetupLabelStateNonGitUntouched pins the degradation: a target
// whose git state cannot answer (here: no repo at all) never gets its
// differing files rewritten.
func TestSetupLabelStateNonGitUntouched(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	root := e.RepoDir
	// setupEnv does not git init; leave it that way.
	foreign := "name: label-state\non: pull_request\n"
	writeLabelStateFixture(t, root, labelStateWorkflowRel, foreign, 0o644)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "label-state: left untracked " + labelStateWorkflowRel + " untouched — never clobbered"
	if !strings.Contains(out, want) {
		t.Fatalf("out missing %q:\n%s", want, out)
	}
	if got := readOrEmpty(t, filepath.Join(root, filepath.FromSlash(labelStateWorkflowRel))); got != foreign {
		t.Fatal("non-git-dir workflow was clobbered")
	}
}

// writeLabelStateFixture stages one target file with explicit bytes,
// MkdirAll included, so each policy test arranges only what it proves.
func writeLabelStateFixture(t *testing.T, root, rel, body string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// #745 sandbox preflight — setup embeds the exact #646 report in the
// same pass when a sandbox mode is configured (process env or the env
// file an earlier install rendered), prints the skip line when none is,
// and is report-only: failing items name their fix right under the
// failure, and none of them changes setup's outcome — the drain pass
// stays the gate that aborts claiming on this same check.

func TestSetupSandboxPreflightHealthyReported(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")

	out, _, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"sandbox preflight (QUEUE_SANDBOX=gvisor)",
		"ok:   docker daemon reachable (server 29.10.1)",
		"ok:   session-run script available (" + filepath.Join(e.RepoDir, "docker", "session-run.sh") + ")",
		"ok:   image pin resolvable (OPENCODE_VERSION=1.2.3)",
		"ok:   session image factory-queue-factory:1.2.3 present",
		"ok:   base image factory-queue-base:1.2.3 present",
		"ok:   QUEUE_SANDBOX knob value: gvisor",
		"ok:   runtime runsc registered (io.containerd.runc.v2, runc, runsc)",
		"ok:   python3 on the host (",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "FAIL:") {
		t.Fatalf("healthy fixture reported a failure:\n%s", out)
	}
}

func TestSetupSandboxPreflightSkippedWithoutSandbox(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	t.Setenv("QUEUE_SANDBOX", "")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "sandbox: skipped (no sandbox configured)") {
		t.Fatalf("out missing skip line:\n%s", out)
	}
	if strings.Contains(out, "sandbox preflight (QUEUE_SANDBOX=") {
		t.Fatalf("preflight ran with no sandbox configured:\n%s", out)
	}
}

// The knob reaches setup through the drainer env file systemd feeds the
// next pass — with --no-install the install never runs in this pass, so
// only the file a prior install rendered can configure the sandbox.
func TestSetupSandboxPreflightNoInstallReadsEnvFile(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	// Setup derives the slug mid-run; preset it so the env file written
	// here is the same path the gate reads back.
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sandboxStageScript(t, e, "1.2.3")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "units: skipped (--no-install)") {
		t.Fatalf("out missing no-install line:\n%s", out)
	}
	if !strings.Contains(out, "sandbox preflight (QUEUE_SANDBOX=gvisor)") {
		t.Fatalf("preflight not reported from env-file knob:\n%s", out)
	}
}

func TestSetupSandboxPreflightMissingImageReportsFixNonFatal(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:1.2.3")
	t.Setenv("STUB_SANDBOX_PULL_FAIL", "No such image on the registry")

	out, hint, err := Setup(e, SetupOptions{})
	// #746: the sandbox failure is an action item — the pass still
	// completes and reports, but setup exits 2, not 0.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("missing session image must come back action-required: %v\nout:\n%s", err, out)
	}
	if !strings.Contains(out, "FAIL: session image factory-queue-factory:1.2.3: absent locally; docker pull factory-queue-factory:1.2.3 failed: No such image on the registry") {
		t.Fatalf("out missing missing-image FAIL:\n%s", out)
	}
	if !strings.Contains(out, "fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry") {
		t.Fatalf("out missing make docker-build fix:\n%s", out)
	}
	// #746: with an action pending the trailing hint is dropped — the
	// remaining-manual-actions block is the exit-2 call to action, and
	// the linger note resurfaces on the next action-free pass.
	if hint != "" {
		t.Fatalf("action-required pass must not carry a trailing hint: %q", hint)
	}
}

// A down daemon names its fix under the failure and the pass completes:
// #646 keeps the preflight from aborting setup mid-way, and #746 turns
// the same check into an action item — setup exits 2, the drain pass
// alone aborts on the report.
func TestSetupSandboxPreflightDaemonDownReportsFixNonFatal(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sandboxStageScript(t, e, "1.2.3")
	t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: the down daemon is an action item — the pass still
	// completes and embeds the full sandbox report.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("down daemon must come back action-required: %v\nout:\n%s", err, out)
	}
	for _, frag := range []string{
		"FAIL: docker daemon reachable: Cannot connect to the Docker daemon",
		"fix: start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		"FAIL: base image factory-queue-base:1.2.3: docker daemon unreachable — cannot verify",
		"FAIL: runtime runsc registered: docker daemon unreachable — cannot verify",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
}

// #746 review: --check owns the no-pull sandbox variant — the docker
// image store is state a verification pass must not write, so an
// absent image is reported as the pull a full setup would run host-side
// (#723), and the docker stub's argv log must prove no `docker pull`
// ever fired.
func TestSetupCheckSandboxMissingImagePullsNothing(t *testing.T) {
	// The label-state seeder probes blobs through the real git binary,
	// symlinked beside the stubs like the fresh-repo --check test.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, e.RepoDir)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	// The knob comes from the rendered drainer env file, as a real
	// checkout holds it after a write pass.
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:1.2.3")
	// A pull that slipped through would fail loudly — and the argv log
	// proves it never fired at all.
	t.Setenv("STUB_SANDBOX_PULL_FAIL", "docker pull must not run during --check")
	dockerArgvLog := filepath.Join(t.TempDir(), "docker-argv.log")
	t.Setenv("STUB_SANDBOX_LOG", dockerArgvLog)
	before := repoTreeSnapshot(t, e.RepoDir)

	out, _, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("check-mode missing image must come back action-required: %v\nout:\n%s", err, out)
	}
	if !strings.Contains(out, "FAIL: session image factory-queue-factory:1.2.3: absent locally — setup --check pulls nothing; a full setup would docker pull factory-queue-factory:1.2.3 host-side (#723)") {
		t.Fatalf("out missing no-pull missing-image FAIL:\n%s", out)
	}
	if !strings.Contains(out, "fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry") {
		t.Fatalf("out missing make docker-build fix:\n%s", out)
	}
	if strings.Contains(out, "present (pulled — was missing)") {
		t.Fatalf("--check must not report a pulled image:\n%s", out)
	}
	argv, readErr := os.ReadFile(dockerArgvLog)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, line := range strings.Split(string(argv), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "pull ") {
			t.Fatalf("--check ran docker pull (%q in %s)", line, dockerArgvLog)
		}
	}
	after := repoTreeSnapshot(t, e.RepoDir)
	if !equalLines(after, before) {
		t.Fatalf("--check wrote the checkout:\nbefore: %v\nafter:  %v", before, after)
	}
}

// #746 --check zero-write: the pass mirrors every seeder read-only, so
// a fresh checkout must come back untouched — only the report block and
// the action-required exit code announce what setup would do.

// repoTreeSnapshot inventories the checkout: every regular file's
// relative path, size, mode and mtime, with `.git` skipped, sorted.
// Creations, deletions, byte changes and in-place rewrites all move the
// snapshot, so byte-equality before and after is a zero-write proof.
func repoTreeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %d %04o %d", rel, info.Size(), info.Mode().Perm(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return lines
}

// TestSetupCheckFreshRepoZeroWritesReportsAbsent runs --check on an
// empty checkout: every seedable artifact is reported absent with its
// fix, the pass wraps ErrSetupAction (exit 2 at the CLI) and swallows
// the hint, and not a single byte moves in the checkout — no scaffold,
// no unit render, no label create against the API.
func TestSetupCheckFreshRepoZeroWritesReportsAbsent(t *testing.T) {
	// The label-state seeder probes blobs through the real git binary,
	// symlinked beside the stubs like setupEnvGitRepo.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	e, bin, listFile, logFile, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, e.RepoDir)
	before := repoTreeSnapshot(t, e.RepoDir)
	if len(before) > 0 {
		t.Fatalf("fresh checkout holds only .git, snapshot saw %v", before)
	}

	out, hint, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("fresh-repo --check must come back action-required:\n%v\nout:\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("action-required pass must swallow the hint, got %q", hint)
	}

	after := repoTreeSnapshot(t, e.RepoDir)
	if !equalLines(after, before) {
		t.Fatalf("--check rewrote the checkout:\nbefore: %v\nafter:  %v", before, after)
	}
	status, err := runOut("git", "-C", e.RepoDir, "status", "--porcelain", "-uall")
	if err != nil || status != "" {
		t.Fatalf("--check left the worktree dirty: %q (%v)", status, err)
	}
	if got := readCreatedLog(t, logFile); len(got) != 0 {
		t.Fatalf("--check must not create labels, logged:\n%v", got)
	}
	if _, statErr := os.Stat(e.UnitDir); !os.IsNotExist(statErr) {
		t.Fatalf("--check must not materialize the unit dir, stat: %v", statErr)
	}

	for _, frag := range []string{
		"queue: setup report",
		"  app: present",
		"  key: present",
		"  labels: absent — run: factory setup",
		"  agents: absent — run: factory setup",
		"  template: absent — run: factory setup",
		"  label-state: absent — run: factory setup",
		"  push: ✓",
		"  config: absent — run: factory setup",
		"  units: absent — run: factory install",
		"  sandbox: skipped",
		"queue: setup action required (6)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("report missing %q:\n%s", frag, out)
		}
	}
}

// TestSetupCheckAfterSetupReportsReady runs a full write pass first,
// then --check on the seeded checkout: every row reads present, no
// manual action remains, and the read-only property still holds —
// byte-identical inventory before and after.
func TestSetupCheckAfterSetupReportsReady(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage")
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	// #746: the units --check row reads the real timer state. setupEnv's
	// systemctl stub only logs invocations — is-active would come back
	// empty — so swap in the answering body and declare the timer active.
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")

	if _, hint, err := Setup(e, SetupOptions{}); err != nil || hint == "" {
		t.Fatalf("seeding write pass must come back clean with the install hint: err %v hint %q", err, hint)
	}

	before := repoTreeSnapshot(t, e.RepoDir)
	out, hint, err := Setup(e, SetupOptions{Check: true})
	if err != nil {
		t.Fatalf("seeded --check must come back ready:\n%v\nout:\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("a clean pass carries no stderr hint, got %q", hint)
	}
	if after := repoTreeSnapshot(t, e.RepoDir); !equalLines(after, before) {
		t.Fatalf("--check rewrote the seeded checkout:\nbefore: %v\nafter:  %v", before, after)
	}
	for _, frag := range []string{
		"labels: all 6 already present",
		"agents: tooling boundary already present",
		"template: already present (.github/ISSUE_TEMPLATE/agent-task.md)",
		"label-state: already present",
		"units: all 6 present",
		"queue: setup report",
		"  labels: present",
		"  agents: present",
		"  template: present",
		"  label-state: present",
		"  push: ✓",
		"  config: present",
		"  units: ✓",
		"  sandbox: ✓",
		"queue: remaining manual actions: none",
		"queue: setup ready",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("--check report missing %q:\n%s", frag, out)
		}
	}
}

// TestSetupSecondRunReportAllPresent re-runs a full write pass on a
// freshly seeded checkout: idempotency is visible in the report — every
// step reads present, no action items, and no label create runs twice.
func TestSetupSecondRunReportAllPresent(t *testing.T) {
	e, bin, listFile, logFile, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage")
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")

	if _, _, err := Setup(e, SetupOptions{}); err != nil {
		t.Fatalf("first pass: %v", err)
	}

	out, hint, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatalf("second pass must come back clean:\n%v\nout:\n%s", err, out)
	}
	if !strings.Contains(hint, "enable-linger") {
		t.Fatalf("hint must survive a clean pass, got %q", hint)
	}
	for _, frag := range []string{
		"labels: all 6 already present",
		"agents: tooling boundary already present",
		"config: factory.toml already present — left as is",
		"queue: setup report",
		"  app: present",
		"  key: present",
		"  labels: present",
		"  agents: present",
		"  template: present",
		"  label-state: present",
		"  push: ✓",
		"  config: present",
		"  units: present",
		"  sandbox: ✓",
		"queue: remaining manual actions: none",
		"queue: setup ready",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("second-run report missing %q:\n%s", frag, out)
		}
	}
	if got := readCreatedLog(t, logFile); len(got) != 0 {
		t.Fatalf("second pass must not recreate labels, logged:\n%v", got)
	}
}

// --- #803: the WSL2 environment preflight ---

const wsl2Osrelease = "5.15.167.4-microsoft-standard-WSL2"

func TestIsWSL2Meta(t *testing.T) {
	cases := []struct {
		meta    []string
		want    bool
		because string
	}{
		{[]string{wsl2Osrelease, "Linux version 5.15.167.4 (gcc (GCC) 11) #1 SMP"}, true, "wsl2 kernel names itself in both files"},
		{[]string{"4.4.0-18362-Microsoft", "Linux version 4.4.0-18362 (gcc) #47-Microsoft"}, true, "wsl1 also carries the markers"},
		{[]string{"5.15.163.0-WSL2", ""}, true, "osrelease alone decides"},
		{[]string{"", "Linux version 6.6 #1 SMP PREEMPT_DYNAMIC Debian"}, false, "a native kernel version is not a marker"},
		{[]string{"4.19.0-gvisor", "Linux version 4.19.0 ()"}, false, "gvisor reads native"},
		{[]string{"", ""}, false, "unreadable proc files read native"},
	}
	for _, tc := range cases {
		if got := isWSL2Meta(tc.meta...); got != tc.want {
			t.Errorf("isWSL2Meta(%q) = %v, want %v (%s)", tc.meta, got, tc.want, tc.because)
		}
	}
}

func TestWSL2SetupPreflightNativeReportsNothing(t *testing.T) {
	// The gate is the real entry's: this box's kernel reads native
	// (gvisor), so a full pass prints nothing and gains no rows —
	// non-WSL2 output stays byte-identical to the pre-#803 pass.
	report, steps := wsl2SetupPreflight(setupEnvOrDie(t))
	if report != "" || steps != nil {
		t.Fatalf("native host must print nothing, got report %q rows %v", report, steps)
	}
}

func TestWSL2SetupPreflightForSystemdMissingIsActionRequired(t *testing.T) {
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "", false, withinClockTolerance(), nil)
	// The exact enablement steps the drainer needs on a bare WSL2 distro.
	for _, want := range []string{
		"wsl2: WSL2 detected (osrelease " + wsl2Osrelease + ")",
		"wsl2: systemd is not running",
		"wsl2: enable systemd: append to /etc/wsl.conf:",
		"wsl2:   [boot]",
		"wsl2:   systemd=true",
		"wsl2: then exit the distro, run `wsl --shutdown` from Windows, and restart the distro",
		"clock: token minting rejects a skewed clock (the GitHub App JWT's iat/exp must track GitHub)",
		"clock: resync the distro clock with `hwclock -s` (root) or by restarting the distro",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report must spell out %q\nreport:\n%s", want, report)
		}
	}
	row := findStep(t, steps, "wsl2")
	if row.state != setupActionRequired {
		t.Errorf("wsl2 row = %q, want %q", row.state, setupActionRequired)
	}
	for _, want := range []string{"[boot]", "systemd=true", "/etc/wsl.conf", "wsl --shutdown"} {
		if !strings.Contains(row.fix, want) {
			t.Errorf("wsl2 row fix %q must carry %q", row.fix, want)
		}
	}
	if s := findStep(t, steps, "paths"); s.state != setupVerified {
		t.Errorf("clean paths row = %q, want %q (fixture env lives in temp space)", s.state, setupVerified)
	}
}

func TestWSL2SetupPreflightForSystemdUpIsReady(t *testing.T) {
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, withinClockTolerance(), nil)
	if !strings.Contains(report, "wsl2: systemd is running") {
		t.Errorf("running systemd must print its line, report:\n%s", report)
	}
	if s := findStep(t, steps, "wsl2"); s.state != setupVerified {
		t.Errorf("wsl2 row = %q, want %q", s.state, setupVerified)
	}
}

func TestWSL2SetupPreflightForPathsUnderMntIsActionRequired(t *testing.T) {
	env := setupEnvOrDie(t)
	env.Root = "/mnt/c/factory-state"
	env.WorktreeDir = "/mnt/c/factory-worktrees"
	env.LogDir = "/mnt/c/factory-logs"
	report, steps := wsl2SetupPreflightFor(env, wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, withinClockTolerance(), nil)
	for _, want := range []string{
		"/mnt/c/factory-state lives under /mnt/ — 9P file I/O is slow, permission bits and inotify do not survive",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report must flag %q\nreport:\n%s", want, report)
		}
	}
	s := findStep(t, steps, "paths")
	if s.state != setupActionRequired {
		t.Errorf("paths row = %q, want %q", s.state, setupActionRequired)
	}
	for _, want := range []string{"/mnt/c/factory-state", "/mnt/c/factory-worktrees", "/mnt/c/factory-logs", "out of /mnt/"} {
		if !strings.Contains(s.fix, want) {
			t.Errorf("paths row fix %q must name %q", s.fix, want)
		}
	}
}

func TestWSL2SetupPreflightForPathsDedupAndSkipEmpty(t *testing.T) {
	env := setupEnvOrDie(t)
	mnt := "/mnt/f/state"
	env.Root = mnt
	env.RepoDir = mnt           // the state root and the checkout coincide
	env.WorktreeDir = ""        // an unset anchor is skipped, never flagged as ""
	env.LogDir = "/mnt2/f/logs" // near-prefix is a native directory
	_, steps := wsl2SetupPreflightFor(env, wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, withinClockTolerance(), nil)
	s := findStep(t, steps, "paths")
	if s.state != setupActionRequired {
		t.Fatal("the shared /mnt/f/state anchor is the one finding")
	}
	if !strings.Contains(s.fix, "/mnt/f/state") || strings.Contains(s.fix, "/mnt2") {
		t.Errorf("fix must name only the real finding, got %q", s.fix)
	}
}

func TestWSL2SetupPreflightForClockSkewIsActionRequired(t *testing.T) {
	skewed := 10 * time.Minute
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, &skewed, nil)
	if !strings.Contains(report, "clock: live check: local clock is 10m0s off https://api.github.com — resync with `hwclock -s` (root) or restart the distro") {
		t.Errorf("skewed clock must print its off line, report:\n%s", report)
	}
	s := findStep(t, steps, "clock")
	if s.state != setupActionRequired || !strings.Contains(s.fix, "hwclock -s") {
		t.Errorf("clock row = %q fix %q, want action required pointing at hwclock -s", s.state, s.fix)
	}
}

func TestWSL2SetupPreflightForClockUnreachableIsSkipped(t *testing.T) {
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, nil, nil)
	if !strings.Contains(report, "clock: live check: skipped (unreachable)") {
		t.Errorf("nil skew must read as unreachable, report:\n%s", report)
	}
	if s := findStep(t, steps, "clock"); s.state != setupSkipped {
		t.Errorf("skipped clock row = %q, want %q", s.state, setupSkipped)
	}
}

func TestWSL2KeepaliveSnippetSubstitutesDistro(t *testing.T) {
	withDistro := `schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d Ubuntu-22.04 -- sleep infinity"`
	if got := wsl2KeepaliveSnippet("Ubuntu-22.04"); got != withDistro {
		t.Errorf("snippet with a distro = %q, want %q", got, withDistro)
	}
	placeholder := `schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d <DISTRO> -- sleep infinity"`
	if got := wsl2KeepaliveSnippet(""); got != placeholder {
		t.Errorf("snippet without a distro = %q, want the %q placeholder form", got, placeholder)
	}
}

func TestWSL2SetupPreflightForKeepaliveVerifiedSuppressesManualAction(t *testing.T) {
	verified := true
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "Ubuntu", true, withinClockTolerance(), &verified)
	if !strings.Contains(report, `keepalive: Task Scheduler entry "FactoryWSL2Keepalive" found via schtasks.exe query — verified`) {
		t.Errorf("a found entry must print its verified line, report:\n%s", report)
	}
	if strings.Contains(report, "keepalive:   schtasks") {
		t.Errorf("a verified keepalive must not still carry the manual snippet, report:\n%s", report)
	}
	s := findStep(t, steps, "keepalive")
	if s.state != setupVerified || s.fix != "" {
		t.Errorf("keepalive row = %q fix %q, want verified with no fix", s.state, s.fix)
	}
}

func TestWSL2SetupPreflightForKeepaliveMissingIsActionRequired(t *testing.T) {
	missing := false
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "Ubuntu-22.04", true, withinClockTolerance(), &missing)
	for _, want := range []string{
		"keepalive: schtasks.exe query found no Task Scheduler entry — missing",
		`keepalive:   schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d Ubuntu-22.04 -- sleep infinity"`,
	} {
		if !strings.Contains(report, want) {
			t.Errorf("a missing entry must print the manual action, want %q\nreport:\n%s", want, report)
		}
	}
	s := findStep(t, steps, "keepalive")
	if s.state != setupActionRequired || !strings.Contains(s.fix, `schtasks /create /tn "FactoryWSL2Keepalive"`) {
		t.Errorf("keepalive row = %q fix %q, want action required carrying the snippet", s.state, s.fix)
	}
}

func TestWSL2SetupPreflightForKeepaliveUnverifiableStillNamesManualAction(t *testing.T) {
	report, steps := wsl2SetupPreflightFor(setupEnvOrDie(t), wsl2Osrelease, "Linux version 5.15 (gcc)", "", true, withinClockTolerance(), nil)
	for _, want := range []string{
		"keepalive: schtasks.exe query unreachable through interop — cannot verify the Task Scheduler entry",
		`keepalive:   schtasks /create /tn "FactoryWSL2Keepalive" /sc onlogon /tr "wsl.exe -d <DISTRO> -- sleep infinity"`,
	} {
		if !strings.Contains(report, want) {
			t.Errorf("an unverifiable probe must still print the manual action, want %q\nreport:\n%s", want, report)
		}
	}
	s := findStep(t, steps, "keepalive")
	if s.state != setupActionRequired || !strings.Contains(s.fix, "<DISTRO>") {
		t.Errorf("keepalive row = %q fix %q, want action required with the placeholder snippet", s.state, s.fix)
	}
}

func TestWSL2ReportStepsOmitKeepaliveRowWhenUnmentioned(t *testing.T) {
	// Hand-built three-row report (the shape before #804): the row
	// derivation must not grow an empty keepalive row out of nothing.
	report := strings.Join([]string{
		"wsl2: WSL2 detected (osrelease " + wsl2Osrelease + ")",
		"wsl2: systemd is running — the per-repo systemd units can start",
		"paths: nothing lives under /mnt/ — OK",
		"clock: token minting rejects a skewed clock (the GitHub App JWT's iat/exp must track GitHub)",
		"clock: live check: local clock matches https://api.github.com (skew 30s) — OK",
		"",
	}, "\n")
	steps := wsl2ReportSteps(report)
	if len(steps) != 3 {
		t.Fatalf("no keepalive lines must keep the old three rows, got %v", steps)
	}
	for _, s := range steps {
		if s.name == "keepalive" {
			t.Errorf("keepalive row must be absent without keepalive lines, got %v", steps)
		}
	}
	for _, name := range []string{"wsl2", "paths", "clock"} {
		if findStep(t, steps, name).name != name {
			t.Errorf("%s row missing, got %v", name, steps)
		}
	}
}

func TestWSL2KeepaliveProbeWithoutWindowsRootIsUnverifiable(t *testing.T) {
	// Honest-host test: the probe is read-only and never creates the
	// entry, so anywhere without a mounted Windows System32 it must
	// answer unverifiable (nil, the manual action stands). A host
	// that really mounts a Windows root runs the real query — that
	// box is the #804 verify-on-hardware check, not a unit fixture.
	if wsl2FindWindowsTool("schtasks.exe") != "" {
		t.Skip("this host mounts a real Windows System32 — the nil-result fixture does not apply")
	}
	if got := wsl2KeepaliveProbe(); got != nil {
		t.Errorf("no Windows root must read as unverifiable, got %v", *got)
	}
}

func TestSkewFromDateHeader(t *testing.T) {
	serverAhead := time.Now().Add(30 * time.Second)
	skew := skewFromDateHeader(serverAhead.UTC().Format(http.TimeFormat), time.Now())
	if skew == nil || skew.Abs() > clockTolerance {
		t.Fatalf("30s ahead stays inside the token window, got %v", skew)
	}
	if skew.Abs() <= 20*time.Second || skew.Abs() >= 40*time.Second {
		t.Errorf("skew = %v, want roughly 30s", skew)
	}
	if skewFromDateHeader("", time.Now()) != nil {
		t.Error("no header is no skew")
	}
	if skewFromDateHeader("not an http date", time.Now()) != nil {
		t.Error("garbage header is no skew")
	}
}

func TestFetchClockSkewReadsTheDateHeader(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Date", time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat))
	}))
	defer srv.Close()
	skew := fetchClockSkew(srv.Client(), srv.URL, time.Now())
	if skew == nil {
		t.Fatal("a Date-carrying response yields a skew")
	}
	if skew.Abs() > 90*time.Second {
		t.Errorf("skew = %v, want around a minute", skew)
	}
	if got := fetchClockSkew(srv.Client(), "http://127.0.0.1:1/nope", time.Now()); got != nil {
		t.Error("an unreachable endpoint is report-only, no skew")
	}
}

// --- helpers ---

func setupEnvOrDie(t *testing.T) *Env {
	t.Helper()
	env, _, _, _, _ := setupEnv(t, "mlhamel/factory")
	return env
}

func findStep(t *testing.T, steps []setupStep, name string) setupStep {
	t.Helper()
	for _, s := range steps {
		if s.name == name {
			return s
		}
	}
	t.Fatalf("no %s row in %v", name, steps)
	return setupStep{}
}

func withinClockTolerance() *time.Duration {
	d := 30 * time.Second
	return &d
}
