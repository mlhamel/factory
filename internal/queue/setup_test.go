package queue

import (
	"fmt"
	"os"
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
	sysBody := readOrEmpty(t, sysLog)
	if !strings.Contains(sysBody, "--user daemon-reload") ||
		!strings.Contains(sysBody, "--user enable --now opencode-queue@mlhamel--second-velocity.timer") {
		t.Fatalf("systemctl log:\n%s", sysBody)
	}
}

func TestSetupIdempotentSecondRun(t *testing.T) {
	e, _, listFile, logFile, sysLog := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)

	if _, _, err := Setup(e, SetupOptions{NoInstall: true}); err != nil {
		t.Fatal(err)
	}
	firstAgents := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md"))
	writeLabelList(t, listFile, "agent-ready", "agent-working", "agent-done", "needs-human", "needs-triage")

	out, hint, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"labels: all 5 already present",
		"agents: tooling boundary already present",
		"template: already present (.github/ISSUE_TEMPLATE/agent-task.md)",
		"units: skipped (--no-install)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if hint != "add the drainer later with: factory queue install\n" {
		t.Fatalf("hint: %q", hint)
	}
	if got := readCreatedLog(t, logFile); len(got) != 5 {
		t.Fatalf("label creates after re-run: %d, want 5 — no duplicates", len(got))
	}
	if got := readOrEmpty(t, filepath.Join(e.RepoDir, "AGENTS.md")); got != firstAgents {
		t.Fatalf("AGENTS.md changed on re-run:\nfirst:\n%s\nsecond:\n%s", firstAgents, got)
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
