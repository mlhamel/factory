package queue

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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
  case "$2" in
  */installation)
    rc="${GH_STUB_INSTALLATION_RC:-0}"
    if [ "$rc" = "404" ]; then
      echo "gh api: GET $2: 404 Not Found" >&2
      exit 1
    fi
    if [ "$rc" != "0" ]; then
      echo "gh api: GET $2: simulated api failure" >&2
      exit "$rc"
    fi
    body='{"id":831,"app_slug":"mlhamel-factory-agent"}'
    if [ -n "$GH_STUB_INSTALLATION" ]; then body="$GH_STUB_INSTALLATION"; fi
    printf '%s\n' "$body"
    exit 0
    ;;
  repos/*/contents/*)
    for miss in ${GH_STUB_CONTENTS_404:-}; do
      case "$2" in
      *"$miss"*)
        echo "gh api: GET $2: 404 Not Found" >&2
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
	bin := stubPath(t)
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

	out, hint, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"queue: setup for mlhamel/second-velocity",
		"labels: created agent-ready, agent-working, agent-done, needs-human, needs-triage",
		"agents: created AGENTS.md with the tooling boundary",
		"template: created .github/ISSUE_TEMPLATE/agent-task.md",
		"label-state: created .github/workflows/label-state.yml",
		"label-state: created opencode/bin/enforce-label-state",
		"label-state: already pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)",
		"config: scaffolded factory.toml — every key commented out; uncomment to set",
		"queue: installed — the timer dispatches a pass every 5 minutes, each pass its own systemd-run unit",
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

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "app: installed on mlhamel/second-velocity (installation 831, app mlhamel-factory-agent)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
}

func TestSetupReportsAppNotInstalledWithInstallURL(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_INSTALLATION_RC", "404")
	e.BotUser = "acme-cicd[bot]"

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "app: not installed on mlhamel/second-velocity — open https://github.com/apps/acme-cicd/installations/new and install the App for this repo"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the missing App:\n%s", out)
	}
}

func TestSetupAppInstallURLFollowsDefaultBot(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_INSTALLATION_RC", "404")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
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
	t.Setenv("GH_STUB_INSTALLATION_RC", "7")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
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
	if err != nil {
		t.Fatal(err)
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
	if err != nil {
		t.Fatal(err)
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
	if err != nil {
		t.Fatal(err)
	}
	want := "key: not a regular file at " + key + " — put the GitHub App private key there instead (mode 600)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the bad key path:\n%s", out)
	}
}

func TestSetupReportsAppInstalledOverrideBody(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_INSTALLATION", `{"id":999,"app_slug":"other-app"}`)

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	want := "app: installed on mlhamel/second-velocity (installation 999, app other-app)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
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
	if err != nil {
		t.Fatal(err)
	}
	want := "label-state: written locally, not yet pushed to mlhamel/second-velocity@main (.github/workflows/label-state.yml, opencode/bin/enforce-label-state)"
	if !strings.Contains(out, want) {
		t.Fatalf("stdout missing %q:\n%s", want, out)
	}
	if !strings.Contains(out, "template: created") {
		t.Fatalf("setup did not continue past the unpushed files:\n%s", out)
	}
}

func TestSetupReportsLabelStateWorkflowMissingOnly(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	t.Setenv("GH_STUB_CONTENTS_404", "label-state.yml")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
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
	if err != nil {
		t.Fatal(err)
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
	if err != nil {
		t.Fatal(err)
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
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "needs-human", "needs-triage")

	out, hint, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"labels: all 5 already present",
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
	if got := readCreatedLog(t, logFile); len(got) != 5 {
		t.Fatalf("label creates after re-run: %d, want 5 — no duplicates", len(got))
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
	if !strings.HasPrefix(help, "usage: factory setup [--tooling-repo owner/repo] [--no-install]") {
		t.Fatalf("usage line:\n%s", help)
	}
	for _, frag := range []string{"arguments:", "env:", "example:"} {
		if !strings.Contains(help, frag) {
			t.Fatalf("help missing %q:\n%s", frag, help)
		}
	}
	if got := CommandUsage("setup"); got != "usage: factory setup [--tooling-repo owner/repo] [--no-install]" {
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
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	e, bin, listFile, _, _ := setupEnv(t, repo)
	writeLabelList(t, listFile)
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatalf("missing session image must not fail setup: %v\nout:\n%s", err, out)
	}
	if !strings.Contains(out, "FAIL: session image factory-queue-factory:1.2.3: absent locally; docker pull factory-queue-factory:1.2.3 failed: No such image on the registry") {
		t.Fatalf("out missing missing-image FAIL:\n%s", out)
	}
	if !strings.Contains(out, "fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry") {
		t.Fatalf("out missing make docker-build fix:\n%s", out)
	}
	if !strings.Contains(hint, "enable-linger") {
		t.Fatalf("hint changed: %q", hint)
	}
}

// A down daemon names its fix under the failure and setup still exits
// clean: only the drain pass aborts on the same check (#646).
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
	if err != nil {
		t.Fatalf("down daemon must not fail setup: %v\nout:\n%s", err, out)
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
