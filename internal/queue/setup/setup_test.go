package setup

import (
	"errors"
	"fmt"
	"github.com/mlhamel/factory/internal/queue"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
    printf '{"name":"stub"}\n'
    exit 0
    ;;
  repos/*)
    printf '{"default_branch":"main"}\n'
    exit 0
    ;;
  esac
fi
echo "gh stub: unexpected args: $*" >&2
exit 1
`

func setupEnv(t *testing.T, repo string) (*queue.Env, string, string, string, string) {
	t.Helper()
	// #858: the provider stage prompts only with a terminal on stdin —
	// not under `go test`, whatever the invoking shell carries. Pin the
	// probe non-TTY for every Setup call in the shared fixture; the
	// prompt tests re-pin it themselves via pinSetupHooks.
	pinSetupIsTTY(t, false)
	// The restart guard a write-mode pass runs (alignRespondUnit →
	// guardRespondQueue) derives its lock paths from the process HOME —
	// queue.StateQueueBase, not queue.Env.LockFile. Pin the fixture home so those
	// locks and the state root land in the fixture instead of the real
	// home or, with an empty ambient HOME, the package dir (#746
	// review: the untracked internal/queue/.local leak).
	t.Setenv("HOME", t.TempDir())
	// #933: the opencode config-home stage acts on $XDG_CONFIG_HOME/opencode
	// when the override is set (env.go's xdg closure). Scrub it exactly like
	// the runner env intends (#248) or the stage acts on the invoking
	// shell's live config home instead of the fixture — under the temp
	// fixture home every Setup test resolves HOME/.config/opencode.
	t.Setenv("XDG_CONFIG_HOME", "")
	bin := stubPath(t)
	stubBin(t, bin, "gh", setupGhStubBody)
	stubBin(t, bin, "opencode", "exit 0")
	tokenPath := stubToken(t, bin)
	sysLog := stubSystemctl(t, bin)
	// #699: the queue install inside Setup adopts the gvisor default, so
	// the shared fixture runs a docker daemon with runsc registered.
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
	// #936: the git prereq is LookPath only and the shared fixture keeps
	// PATH the stub dir — a present git keeps every Setup test past the
	// new earliest stage.
	stubBin(t, bin, "git", "exit 0")
	// #935: the write pass runs the gvisor setup stage once the install
	// leg has rendered QUEUE_SANDBOX=gvisor into the unit env — keep the
	// shared fixture a gvisor host aligned to the pin so a plain install
	// stays clean: pins by env (the outer checkout's versions.env must
	// not leak in), the pinned stub runsc plus its exact-line install
	// marker under GVISOR_BIN_DIR, and the daemon config redirect away
	// from /etc/docker. The registration leg reads the docker stub's
	// info above.
	gvisorBin := t.TempDir()
	t.Setenv("GVISOR_BIN_DIR", gvisorBin)
	t.Setenv("GVISOR_DAEMON_JSON", filepath.Join(t.TempDir(), "daemon.json"))
	const fixtureRunscPin = "20260311.0"
	t.Setenv("RUNSC_VERSION", fixtureRunscPin)
	t.Setenv("RUNSC_SHA512", "b013e6a67a2ae0bfa4f65fdd6f0093d2c9ef1ecf0f3c2d0f6f5c46b4f449c8ca4052b3d2a5a0922af1e0d4de0e355f9e6dcf8c4b7ed8a2e6fd63cc5f4e9cf914")
	if err := os.WriteFile(runscMarkerPath(gvisorBin), []byte("release-"+fixtureRunscPin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// #973: the runsc stub keeps the real binary's argv contract — only
	// the --version flag reports the release (the real binary appends a
	// spec line), every other argument — the positional `version`
	// included — is not a subcommand: usage on stderr, empty stdout,
	// exit 128. An argv-blind stub echoed the pin for either spelling
	// and masked the positional/flag divergence the real host showed.
	stubBin(t, gvisorBin, "runsc", `if [ "$1" = "--version" ]; then
		echo "runsc version release-${RUNSC_VERSION:-none}"
		echo "spec: 1.2.1"
		exit 0
fi
echo "usage: runsc [flags]" >&2
exit 128`)
	// #745: the sandbox preflight setup embeds checks python3 with a bare
	// LookPath — stub the boundary so the report is deterministic here.
	stubBin(t, bin, "python3", "exit 0")
	// #746: the key preflight finding is an action item, so the shared
	// fixture presents a real 0600 key — the tests that exercise key
	// findings point GITHUB_APP_KEY_FILE elsewhere themselves.
	// #890: the pair verifier mints in process now, so the fixture key
	// must parse as a real PEM and the ambient GITHUB_API must serve
	// the mint chain — the appMintStub stands in for it; tests that
	// need their own shapes re-pin the env vars (t.Setenv last-wins).
	key := filepath.Join(t.TempDir(), "app-key.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	appMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`)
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
	e := &queue.Env{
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
		"labels: created agent-ready, agent-working, agent-done, agent-blocked, needs-human, needs-triage, tracker, team-integrate",
		"agents: created AGENTS.md with the tooling boundary",
		"template: created .github/ISSUE_TEMPLATE/agent-task.md",
		// #908: the label-state line reports the drainer-side
		// reconciler surface, not seeded files.
		"label-state: reconciled by the drainer pass on mlhamel/second-velocity — no per-repo files required",
		"config: scaffolded factory.toml — every key commented out; uncomment to set",
		"queue: installed — the timer dispatches a pass every 1 minute, each pass its own systemd-run unit",
		// #746: the consolidated report block closes the pass — one row
		// per step and no manual actions left on a fresh install.
		"queue: setup report",
		"  app: present",
		"  key: present",
		"  labels: created",
		"  agents: created",
		"  template: created",
		"  label-state: ✓",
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
	if tmpl != string(queue.AgentTaskTemplate) {
		t.Fatal("seeded template differs from the embedded one")
	}
	cfgBody := readOrEmpty(t, filepath.Join(e.RepoDir, "factory.toml"))
	if cfgBody != queue.RepoConfigScaffold {
		t.Fatal("scaffolded factory.toml differs from the embedded queue.RepoConfigScaffold")
	}
	// #908: the label-state machine is the drainer-side Go reconciler —
	// setup distributes no per-repo files, so neither seeded artifact
	// may appear in a fresh repo.
	for _, rel := range []string{
		filepath.Join(".github", "workflows", "label-state.yml"),
		filepath.Join("opencode", "bin", "enforce-label-state"),
	} {
		if _, err := os.Stat(filepath.Join(e.RepoDir, rel)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s must not exist after a fresh setup (stat: %v)", rel, err)
		}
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
	tokenLog := filepath.Join(t.TempDir(), "token-mint.log")
	t.Setenv("GH_STUB_TOKEN_LOG", tokenLog)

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
	assertTokenMinted(t, tokenLog, "mlhamel/second-velocity")
}

func TestSetupReportsAppNotInstalledWithInstallURL(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: the helper's die for "no installation matches this repo",
	// verbatim.
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "App is not installed for 'mlhamel' (installed for: acme other-org)")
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
	// #779: the helper's die for "no installation matches this repo",
	// verbatim.
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "App is not installed for 'mlhamel' (installed for: acme other-org)")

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
	// could-not-verify class.
	t.Setenv("GH_STUB_TOKEN_RC", "7")
	t.Setenv("GH_STUB_TOKEN_ERR", "failed to sign JWT with /run/openhands-github-app.pem")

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
	// #890: the pair verifier mints in process, so the recorded key
	// must parse — the fixture presents a real PEM; the test still
	// pins its own 0600 file to keep the row's path literal.
	key := filepath.Join(t.TempDir(), "github-app.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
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
	// the key bytes must never print — the PEM payload marker is the
	// discriminating probe
	if strings.Contains(out, "PRIVATE KEY") {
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
	// #890: on a pair the verifier cannot mint the stage stops the pass
	// and the early minimal report renders these hygiene rows; the
	// template step never runs in that path.
}

func TestSetupReportsGrantExcludedRepoAsNotInstalled(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// #779: the helper's die for "installed, but the repo is outside the
	// grant" — mint succeeds, then the repo check refuses. Same action
	// as a missing installation: install / grant the App on this repo.
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "token cannot reach mlhamel/second-velocity (grant repository access to the App, or check OWNER/NAME)")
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

func TestSetupReportsAppAsRateLimited(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	// A rate-limit 403 shares the refusal's status and must never fold
	// into the not-installed row: the fix is waiting out the window,
	// not opening the installation URL.
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "installation rate limit exceeded (HTTP 403): API rate limit exceeded for installation ID 186818739 — quota resets at 2026-12-25 21:31:04 EST; wait out the window, then retry")
	e.BotUser = "acme-cicd[bot]"

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("App finding must come back action-required: %v", err)
	}
	want := "app: mlhamel/second-velocity is rate limited (installation quota exhausted) — wait for the 2026-12-25 21:31:04 EST window, then re-run factory setup"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if strings.Contains(out, "not installed") || strings.Contains(out, "installations/new") {
		t.Fatalf("rate limit folded into an installation row:\n%s", out)
	}
}

// #779 regression pin, from both sides: the app preflight mints through
// the token helper (logged in GH_STUB_TOKEN_LOG), and the gh stub —
// which refuses the JWT-only installation endpoint outright — was never
// asked for it. A regression that re-asks "is the App installed" with
// gh+installation-token auth dies in the stub with the real-world 401
// and turns the run into an installation-unknown action.
func TestSetupAppCheckMintsAndNeverQueriesInstallationEndpoint(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	tokenLog := filepath.Join(t.TempDir(), "token-mint.log")
	apiLog := filepath.Join(t.TempDir(), "gh-api.log")
	t.Setenv("GH_STUB_TOKEN_LOG", tokenLog)
	t.Setenv("GH_STUB_API_LOG", apiLog)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	assertTokenMinted(t, tokenLog, "mlhamel/second-velocity")
	// #908: the #742 push verification is gone, so this pass drives no
	// gh api call at all — when the log never materializes that is the
	// strongest never-queried proof; when it does (stub reuse), any
	// /installation hit is still a hard failure.
	if raw, readErr := os.ReadFile(apiLog); readErr == nil && strings.Contains(string(raw), "/installation") {
		t.Fatalf("installation endpoint queried with helper auth (must be mint-only):\n%s", raw)
	}
	if !strings.Contains(out, "app: installed on mlhamel/second-velocity (installation token minted)") {
		t.Fatalf("stdout missing installed line:\n%s", out)
	}
}

// appMintStub is the compact api.github.com stand-in for the in-process
// mint leg: the installations list and the access_tokens POST. It
// mirrors internal/ghapp's stubAPI in ghapp_test.go — keep the two in
// step. JWT signing and parsing stay covered there; here only the
// wiring matters, and the ambient resolution is driven entirely by env
// — GITHUB_API points at the stub, GITHUB_APP_ID and GITHUB_APP_KEY_FILE
// come from setupEnv.
func appMintStub(t *testing.T, insts string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, insts)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			fmt.Fprintf(w, `{"token":"tok-%s"}`,
				strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/app/installations/"), "/access_tokens"))
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

// appMintStubRepos mirrors appMintStub with an explicit /repos leg:
// body and optional x-ratelimit-reset are attached, so a stage test can
// force the reach check into a rate-limit 403. Paths outside /repos/
// keep appMintStub's default (200 {"name":"stub"}) — mirrors stubAPI
// in ghapp_test.go, keep the two in step.
func appMintStubRepos(t *testing.T, insts, reposStatus, reposBody, reposReset string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, insts)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			fmt.Fprintf(w, `{"token":"tok-%s"}`,
				strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/app/installations/"), "/access_tokens"))
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/repos/"):
			code, err := strconv.Atoi(reposStatus)
			if err != nil {
				code = http.StatusOK
			}
			if reposReset != "" {
				w.Header().Set("x-ratelimit-reset", reposReset)
			}
			w.WriteHeader(code)
			fmt.Fprint(w, reposBody)
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

// assertTokenMinted checks the token-helper stub's invocation log: the
// app preflight must have driven the token mode with --repo set to the
// target repo (the mint that proves the installation).
func assertTokenMinted(t *testing.T, tokenLog, repo string) {
	t.Helper()
	log := readFileOrFatal(t, tokenLog)
	if !strings.Contains(log, "token --repo "+repo) {
		t.Fatalf("token helper log missing the repo-scoped mint (token --repo %s):\n%s", repo, log)
	}
}

func readFileOrFatal(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSetupIdempotentSecondRun(t *testing.T) {
	e, _, listFile, logFile, sysLog := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	firstAgents := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	firstConfig := readOrEmpty(t, filepath.Join(e.RepoDir, "factory.toml"))
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage", "tracker", "team-integrate")

	out, hint, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"labels: all 8 already present",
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
	if got := readCreatedLog(t, logFile); len(got) != len(setupLabels) {
		t.Fatalf("label creates after re-run: %d, want %d — no duplicates", len(got), len(setupLabels))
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

func TestE2ERunShTracksLabelCatalogPin(t *testing.T) {
	runSh, err := os.ReadFile(filepath.Join("..", "..", "..", "test", "e2e", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	pin := fmt.Sprintf("'labels: all %d already present'", len(setupLabels))
	if !strings.Contains(string(runSh), pin) {
		t.Errorf("test/e2e/run.sh misses the %d-label rerun pin %s; setupLabels and the e2e literal must move together", len(setupLabels), pin)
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
	body := readOrEmpty(t, filepath.Join("..", "..", "..", ".github", "labels.yml"))
	if body == "" {
		t.Fatal("cannot read ../../../.github/labels.yml")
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
	want := readOrEmpty(t, filepath.Join("..", "..", "..", ".github", "ISSUE_TEMPLATE", "agent-task.md"))
	if want == "" {
		t.Fatal("cannot read ../../../.github/ISSUE_TEMPLATE/agent-task.md")
	}
	if string(queue.AgentTaskTemplate) != want {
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
	help := queue.CommandHelp("setup")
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
	if got := queue.CommandUsage("setup"); got != "usage: factory setup [--tooling-repo owner/repo] [--provider anthropic|ollama|openai] [--model name] [--no-install] [--check]" {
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

// initGitRepo turns a setupEnv RepoDir into a real checkout: fixture
// commits run with the repo-local identity, nothing user-global.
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
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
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
// alone aborts on the report. #936's prereq stage adds its own row for
// the same condition from the earliest stage — as an action item, still
// without stopping: only a missing binary stops.
func TestSetupSandboxPreflightDaemonDownReportsFixNonFatal(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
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
		// #936: the earliest stage's action-required row, from the
		// same down probe the preflight runs.
		"prereqs: git ok; docker: not reachable (Cannot connect to the Docker daemon at unix:///var/run/docker.sock) — start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		"docker: action required — start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		// #646/#746: the preflight still runs behind the prereq row —
		// an unreachable daemon never aborts the pass.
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
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	// The knob comes from the rendered drainer env file, as a real
	// checkout holds it after a write pass.
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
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
	// A real empty checkout: the snapshot and the trailing clean-status
	// check both run the real git binary, and the stub PATH is the
	// whole PATH, so it is symlinked beside the stubs.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	e, bin, listFile, logFile, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	// setupEnv's #936 git stub holds LookPath down for this test too,
	// but the snapshot and the trailing clean-status check need the
	// real binary: drop the stub and symlink the real git in its place.
	if err := os.Remove(filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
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
	status, err := queue.RunOut("git", "-C", e.RepoDir, "status", "--porcelain", "-uall")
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
		"  label-state: ✓",
		"  config: absent — run: factory setup",
		// #933: the opencode payload stage joins the report; with the
		// fixture XDG scrubbed the config home reads HOME/.config/opencode.
		"  opencode-config: absent — run: factory setup",
		"opencode-config: ~/.config/opencode is missing — factory setup would write the 19 payload paths",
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
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage", "tracker", "team-integrate")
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
		"labels: all 8 already present",
		"agents: tooling boundary already present",
		"template: already present (.github/ISSUE_TEMPLATE/agent-task.md)",
		"label-state: reconciled by the drainer pass on mlhamel/second-velocity — no per-repo files required",
		"units: all 6 present",
		"queue: setup report",
		"  labels: present",
		"  agents: present",
		"  template: present",
		"  label-state: ✓",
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
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "agent-blocked", "needs-human", "needs-triage", "tracker", "team-integrate")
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
		"labels: all 8 already present",
		"agents: tooling boundary already present",
		"config: factory.toml already present — left as is",
		"queue: setup report",
		"  app: present",
		"  key: present",
		"  labels: present",
		"  agents: present",
		"  template: present",
		"  label-state: ✓",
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
		if got := queue.IsWSL2Meta(tc.meta...); got != tc.want {
			t.Errorf("queue.IsWSL2Meta(%q) = %v, want %v (%s)", tc.meta, got, tc.want, tc.because)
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
	if !strings.Contains(report, `keepalive: Task Scheduler entry "FactoryWSL2Keepalive" found via schtasks.exe queue.Query — verified`) {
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
		"keepalive: schtasks.exe queue.Query found no Task Scheduler entry — missing",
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
		"keepalive: schtasks.exe queue.Query unreachable through interop — cannot verify the Task Scheduler entry",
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
	// that really mounts a Windows root runs the real queue.Query — that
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

// #909 label-state migration — setup identifies the factory-managed
// stale copies of the once-seeded label-state pair against the last
// shipped bytes, removes them itself in write mode and reports what to
// commit; locally modified copies are named by exact path and never
// touched, and a checkout without the pair stays silent.

// migrateLabelStatePair seeds the once-seeded checkout paths with the
// embedded goldens; an entry in tails is appended to that one file to
// make it locally modified.
func migrateLabelStatePair(t *testing.T, root string, tails map[string][]byte) {
	t.Helper()
	for _, target := range labelStateMigrationTargets {
		path := filepath.Join(root, target.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		body := append([]byte(nil), target.golden...)
		if tail := tails[target.rel]; len(tail) > 0 {
			body = append(body, tail...)
		}
		if err := os.WriteFile(path, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSetupRemovesLabelStateStaleCopies(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	migrateLabelStatePair(t, e.RepoDir, nil)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"label-state migration: removed opencode/bin/enforce-label-state — safe to commit: removal",
		"label-state migration: removed .github/workflows/label-state.yml — safe to commit: removal",
		"  label-state migration: removed",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	for _, rel := range []string{
		filepath.Join(".github", "workflows", "label-state.yml"),
		filepath.Join("opencode", "bin", "enforce-label-state"),
	} {
		if _, statErr := os.Stat(filepath.Join(e.RepoDir, rel)); !errors.Is(statErr, fs.ErrNotExist) {
			t.Fatalf("%s must be gone after a write pass (stat: %v)", rel, statErr)
		}
	}
	// The migration row tracks the detail lines' print order: it lands
	// between the constant label-state row and config's.
	lblState, migr, config := strings.Index(out, "  label-state: ✓"),
		strings.Index(out, "  label-state migration: removed"), strings.Index(out, "  config: ")
	if lblState < 0 || migr < 0 || config < 0 || !(lblState < migr && migr < config) {
		t.Fatalf("migration row out of order in:\n%s", out)
	}
}

func TestSetupCheckWouldRemoveLabelStateStaleCopies(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	migrateLabelStatePair(t, e.RepoDir, nil)

	out, _, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("a --check over stale copies must leave the removal open (err: %v)", err)
	}
	for _, frag := range []string{
		"label-state migration: would remove opencode/bin/enforce-label-state — safe to commit: removal (--check)",
		"label-state migration: would remove .github/workflows/label-state.yml — safe to commit: removal (--check)",
		"  label-state migration: action required — run: factory setup (removes the factory-managed copies)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "migration: removed") {
		t.Fatalf("--check must not remove anything:\n%s", out)
	}
	// A check pass is read-only: both copies survive byte-identical.
	for _, target := range labelStateMigrationTargets {
		if got := readOrEmpty(t, filepath.Join(e.RepoDir, target.rel)); got != string(target.golden) {
			t.Fatalf("--check rewrote %s (%d bytes)", target.rel, len(got))
		}
	}
}

func TestSetupRemovesOnlyByteIdenticalLabelStateCopies(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	tails := map[string][]byte{
		filepath.Join("opencode", "bin", "enforce-label-state"): []byte("\n# local edit — not factory-managed\n"),
	}
	migrateLabelStatePair(t, e.RepoDir, tails)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("a locally modified copy must stay an open action (err: %v)", err)
	}
	for _, frag := range []string{
		// The factory-managed copy is removed by setup itself...
		"label-state migration: removed .github/workflows/label-state.yml — safe to commit: removal",
		// ...while the modified one is named by exact path and kept.
		"label-state migration: locally modified opencode/bin/enforce-label-state — not factory-managed; review and remove by hand",
		"  label-state migration: action required — review and remove by hand: opencode/bin/enforce-label-state",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	scriptPath := filepath.Join(e.RepoDir, "opencode", "bin", "enforce-label-state")
	if got := readOrEmpty(t, scriptPath); got != string(enforceLabelStateGolden)+"\n# local edit — not factory-managed\n" {
		t.Fatalf("a locally modified copy must not be touched by setup:\n%q", got)
	}
	if _, statErr := os.Stat(filepath.Join(e.RepoDir, ".github", "workflows", "label-state.yml")); !errors.Is(statErr, fs.ErrNotExist) {
		t.Fatalf("the byte-identical copy must be removed (stat: %v)", statErr)
	}
}

func TestSetupCheckNeverDeletesModifiedLabelStateCopies(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	migrateLabelStatePair(t, e.RepoDir, map[string][]byte{
		filepath.Join("opencode", "bin", "enforce-label-state"):  []byte("\n# local edit\n"),
		filepath.Join(".github", "workflows", "label-state.yml"): []byte("# local edit\n"),
	})

	out, _, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("a --check over modified copies must leave the review open (err: %v)", err)
	}
	for _, frag := range []string{
		"label-state migration: locally modified opencode/bin/enforce-label-state — not factory-managed; review and remove by hand",
		"label-state migration: locally modified .github/workflows/label-state.yml — not factory-managed; review and remove by hand",
		"  label-state migration: action required — review and remove by hand: opencode/bin/enforce-label-state, .github/workflows/label-state.yml",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	// A check pass is read-only: the modified bytes survive untouched.
	edited := map[string]string{
		filepath.Join("opencode", "bin", "enforce-label-state"):  string(enforceLabelStateGolden) + "\n# local edit\n",
		filepath.Join(".github", "workflows", "label-state.yml"): string(labelStateYmlGolden) + "# local edit\n",
	}
	for rel, want := range edited {
		if got := readOrEmpty(t, filepath.Join(e.RepoDir, rel)); got != want {
			t.Fatalf("--check rewrote the modified %s:\n%s", rel, got)
		}
	}
}

func TestSetupLabelStateMigrationIdempotent(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	// A checkout that never carried the pair reports nothing.
	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "label-state migration") || strings.Contains(out, "safe to commit") {
		t.Fatalf("a clean checkout must carry no migration lines:\n%s", out)
	}

	// A pair seeded after that pass is gone by the next one.
	migrateLabelStatePair(t, e.RepoDir, nil)
	out, _, err = Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "label-state migration: removed opencode/bin/enforce-label-state") {
		t.Fatalf("out missing the removal lines:\n%s", out)
	}

	// After the removal a further pass is silent again (#909).
	out, _, err = Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "label-state migration") || strings.Contains(out, "safe to commit") {
		t.Fatalf("the pass after removal must report nothing:\n%s", out)
	}
}

// TestLabelStateMigrationGoldensPinLastShippedBytes pins the embedded
// goldens to the exact bytes factory setup shipped for the pair: any
// change to them changes what migration calls factory-managed, so a
// drift is loud (and the #899 agent-blocked STATE_LABELS entry stays
// part of the script bytes).
func TestLabelStateMigrationGoldensPinLastShippedBytes(t *testing.T) {
	if len(enforceLabelStateGolden) != 8502 {
		t.Fatalf("enforce-label-state golden is %d bytes — want the 8502 shipped through e51b939^", len(enforceLabelStateGolden))
	}
	if !strings.Contains(string(enforceLabelStateGolden), "agent-blocked") {
		t.Fatal("enforce-label-state golden lost the #899 agent-blocked STATE_LABELS entry")
	}
	if len(labelStateYmlGolden) != 2764 {
		t.Fatalf("label-state.yml golden is %d bytes — want the 2764 shipped through e51b939^", len(labelStateYmlGolden))
	}
}

// --- helpers ---

func setupEnvOrDie(t *testing.T) *queue.Env {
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
