package queue

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlhamel/factory/internal/spinner"
)

//go:embed templates/agent-task.md
var agentTaskTemplate []byte

//go:embed templates/label-state.yml
var labelStateWorkflow []byte

//go:embed templates/enforce-label-state
var enforceLabelStateScript []byte

// defaultToolingRepo is where defects of the factory tooling itself
// are filed; --tooling-repo overrides it in the AGENTS.md boundary
// text.
const defaultToolingRepo = "mlhamel/factory"

// SetupOptions tunes Setup:
//   - ToolingRepo replaces `mlhamel/factory` in the AGENTS.md boundary
//     text for shops that vendor their own factory checkout.
//   - NoInstall stops one step before `factory install`; the
//     drainer units can be wired later with that command.
type SetupOptions struct {
	ToolingRepo string
	NoInstall   bool
}

// setupLabels mirrors .github/labels.yml in the factory checkout; gh
// label commands take the hex color bare, without the '#'.
var setupLabels = []struct {
	name, color, description string
}{
	{"agent-ready", "0e8a16", "Triaged, in the queue — ready for an agent session to pick up"},
	{"agent-working", "fbca04", "Claimed by an agent session — work in progress"},
	{"agent-done", "1d76db", "Agent finished — PR open, awaiting human review/merge"},
	{"needs-human", "d93f0b", "Agent blocked — needs a human decision or input"},
	{"needs-triage", "e99695", "Agent-created issue, awaiting human triage before work starts"},
}

const toolingBoundaryHeading = "## Tooling boundary"

// toolingBoundaryBody is the boundary wording, wrapped at 78 columns;
// %s is the tooling repo.
const toolingBoundaryBody = "Defects of this project: file here as an agent task\n" +
	"(.github/ISSUE_TEMPLATE/agent-task.md), label it `agent-ready`. Defects of the\n" +
	"factory tooling itself (queue drainer, gh-app-token, opencode plumbing): file\n" +
	"them in `%s`, label `needs-triage`, and reference the issue here.\n" +
	"Never modify factory files from this repo — it is not checked out here.\n"

// Setup seeds a workspace repo with the full queue tooling: the five
// queue labels, the agent-task issue template, the AGENTS.md tooling
// boundary and — unless NoInstall — the same units as `factory
// install`. Every step is idempotent and reported as created /
// already present / skipped so the command can be re-run.
func Setup(e *Env, opts SetupOptions) (string, string, error) {
	if opts.ToolingRepo == "" {
		opts.ToolingRepo = defaultToolingRepo
	}
	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	if err := checkGhPrereqs(e, "issue artifacts need"); err != nil {
		return "", "", err
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", "", fmt.Errorf("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}
	if e.Slug == "" {
		e.Slug = StateSlug(repo)
	}
	root := absRepoRoot(e)

	// Fail fast on the GitHub App token before touching the checkout:
	// label create is the only other network call and a dead token
	// would otherwise surface mid-setup.
	if _, err := GhApp(e, "repo", "view", repo, "--json", "nameWithOwner"); err != nil {
		return "", "", fmt.Errorf("cannot reach %s with the GitHub App token — check the installation for this repo (%v)", repo, err)
	}

	// #744: report-only credential preflight — two findings that never
	// abort the run: the GitHub App installation on this repo and the
	// App private key at the path the token helper reads.
	appLine, keyLine := credentialPreflight(e, repo)

	labelLine, err := createMissingLabels(e, repo)
	if err != nil {
		return "", "", err
	}
	agentsLine, err := seedToolingBoundary(root, opts.ToolingRepo)
	if err != nil {
		return "", "", err
	}
	templateLine, err := seedAgentTaskTemplate(root)
	if err != nil {
		return "", "", err
	}

	stateLines, err := seedLabelStateMechanism(root)
	if err != nil {
		return "", "", err
	}

	// #742: report whether the two label-state files are on the repo's
	// default branch yet — setup writes but never commits or pushes,
	// so a locally seeded file set still absent from the remote is an
	// action item for the repo owner, like the preflight findings.
	pushLine := verifyLabelStatePushed(e, repo)

	configLine, err := seedRepoConfig(root)
	if err != nil {
		return "", "", err
	}

	out := &strings.Builder{}
	fmt.Fprintf(out, "queue: setup for %s\n", repo)
	fmt.Fprintln(out, appLine)
	fmt.Fprintln(out, keyLine)
	if e.Verbose {
		fmt.Fprint(out, e.VerboseTargets())
	}
	fmt.Fprintln(out, labelLine)
	fmt.Fprintln(out, agentsLine)
	fmt.Fprintln(out, templateLine)
	for _, line := range stateLines {
		fmt.Fprintln(out, line)
	}
	fmt.Fprintln(out, pushLine)
	fmt.Fprintln(out, configLine)
	if opts.NoInstall {
		fmt.Fprintln(out, "units: skipped (--no-install)")
		out.WriteString(sandboxSetupPreflight(e))
		return out.String(), "add the drainer later with: factory install\n", nil
	}
	sp.Stop()
	installOut, installHint, err := Install(e)
	if err != nil {
		return "", "", err
	}
	out.WriteString(installOut)
	out.WriteString(sandboxSetupPreflight(e))
	return out.String(), installHint, nil
}

// sandboxSetupPreflight runs the #646 sandbox preflight inside setup's
// pass (#745): with a sandbox mode configured for the repo — the process
// env QUEUE_SANDBOX or the mode the install just rendered into the
// drainer env file (the #699 gvisor adoption included) — the exact
// report `factory sandbox check` prints lands in the setup output, per
// item, so a host that cannot drain surfaces at setup time instead of at
// the first aborted drain pass. The report is embedded verbatim — states
// and fixes come straight from SandboxCheck, so a pullable image (#723)
// or any later refinement of the checks carries over without a change
// here. With no sandbox configured the step reports skipped. It is
// report-only: nothing it checks is changed and failed items do not fail
// setup — the drain pass stays the gate that aborts claiming on this
// same check.
func sandboxSetupPreflight(e *Env) string {
	k := resolveSandboxKnobs(e)
	if k.sandbox == "" {
		return "sandbox: skipped (no sandbox configured)\n"
	}
	report, _ := SandboxCheck(e, false)
	return report
}

// credentialPreflight reports the state of the two GitHub App
// credentials so a missing installation or a mis-permissioned key
// surfaces during setup (as an action item with the exact fix) instead
// of later as a confusing drainer failure (#744). Report-only by
// design: neither check aborts setup or changes any step, and the key
// file is only stat'd — its bytes are never read, created, copied, or
// printed.
func credentialPreflight(e *Env, repo string) (app, key string) {
	return appInstallationLine(e, repo), appKeyLine()
}

// appInstallationLine asks GitHub whether the App is installed on the
// repo (GET /repos/{owner}/{repo}/installation). A 404 means "not
// installed" and reports the installation URL derived from the
// configured bot login; any other failure is reported inline because
// the drainer works as long as the token itself is valid.
func appInstallationLine(e *Env, repo string) string {
	body, err := GhApp(e, "api", "repos/"+repo+"/installation")
	if err != nil {
		if strings.Contains(err.Error(), "404") { // gh prints "404 Not Found"
			return fmt.Sprintf("app: not installed on %s — open %s and install the App for this repo", repo, appInstallURL(e))
		}
		return fmt.Sprintf("app: installation unknown for %s (%s)", repo, strings.ReplaceAll(err.Error(), "\n", " "))
	}
	var installed struct {
		ID      int64  `json:"id"`
		AppSlug string `json:"app_slug"`
	}
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(body)), &installed); jsonErr != nil || installed.ID == 0 {
		return fmt.Sprintf("app: installation unknown for %s — unexpected gh output %q", repo, strings.TrimSpace(body))
	}
	if installed.AppSlug == "" {
		return fmt.Sprintf("app: installed on %s (installation %d)", repo, installed.ID)
	}
	return fmt.Sprintf("app: installed on %s (installation %d, app %s)", repo, installed.ID, installed.AppSlug)
}

// appInstallURL names the App's installation page from the configured
// bot login (QUEUE_BOT_USER, defaultBotUser): stripping the bot
// suffix gives the app slug, so the URL follows from configuration —
// never a guessed address.
func appInstallURL(e *Env) string {
	slug := strings.TrimSuffix(e.BotUser, "[bot]")
	if slug == "" {
		slug = strings.TrimSuffix(defaultBotUser, "[bot]")
	}
	return "https://github.com/apps/" + slug + "/installations/new"
}

// appKeyLine reports the state of the App private key where the token
// helper reads it: present (mode 600), absent, the wrong mode, or not
// a regular file.
func appKeyLine() string {
	path := appKeyPath()
	fi, err := os.Stat(path) // stat only — never open the key
	if err != nil {
		return fmt.Sprintf("key: absent at %s — put the GitHub App private key there (mode 600), see docs/github-app-opencode.md", path)
	}
	if !fi.Mode().IsRegular() {
		return fmt.Sprintf("key: not a regular file at %s — put the GitHub App private key there instead (mode 600)", path)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		return fmt.Sprintf("key: mode %o at %s — the key file must be visible only to the owner: chmod 600 %s", perm, path, path)
	}
	return fmt.Sprintf("key: present at %s (mode 600)", path)
}

// appKeyPath mirrors the token helper's key lookup (gh-app-token):
// GITHUB_APP_KEY_FILE wins, then the container key path, then the
// user config path.
func appKeyPath() string {
	if v := os.Getenv("GITHUB_APP_KEY_FILE"); v != "" {
		return v
	}
	if _, err := os.Stat("/run/openhands-github-app.pem"); err == nil {
		return "/run/openhands-github-app.pem"
	}
	return filepath.Join(Home(), ".config", "openhands", "github-app.pem")
}

// createMissingLabels lists the repo's labels once and creates only
// the missing queue ones, mirroring .github/labels.yml.
func createMissingLabels(e *Env, repo string) (string, error) {
	listed, err := GhApp(e, "label", "list", "--repo", repo, "--json", "name", "--limit", "1000")
	if err != nil {
		return "", fmt.Errorf("gh label list failed for %s — %v", repo, err)
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(listed), &rows); err != nil {
		return "", fmt.Errorf("gh label list returned unexpected output — %v", err)
	}
	existing := map[string]bool{}
	for _, row := range rows {
		existing[row.Name] = true
	}
	var created, present []string
	for _, label := range setupLabels {
		if existing[label.name] {
			present = append(present, label.name)
			continue
		}
		if _, err := ghAppCombined(e, "label", "create", label.name, "--repo", repo,
			"--color", label.color, "--description", label.description); err != nil {
			return "", fmt.Errorf("gh label create %s failed — %v", label.name, err)
		}
		created = append(created, label.name)
	}
	switch {
	case len(created) == 0:
		return fmt.Sprintf("labels: all %d already present", len(setupLabels)), nil
	case len(present) == 0:
		return "labels: created " + strings.Join(created, ", "), nil
	default:
		return fmt.Sprintf("labels: created %s (already present: %s)",
			strings.Join(created, ", "), strings.Join(present, ", ")), nil
	}
}

// seedToolingBoundary appends the `## Tooling boundary` section to
// AGENTS.md, creating the file when the repo has none. It never
// modifies an existing section, and always separates the appended
// heading from the previous content with exactly one blank line.
func seedToolingBoundary(root, tooling string) (string, error) {
	path := filepath.Join(root, "AGENTS.md")
	body, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	existed := err == nil
	content := string(body)
	if boundaryPresent(content) {
		return "agents: tooling boundary already present", nil
	}
	// Exactly one blank line separates the existing content from the
	// appended heading, however AGENTS.md terminates: a file ending
	// mid-line is completed with its missing terminator, then the
	// blank line is appended on top — the file's own bytes are never
	// rewritten.
	if content != "" && !strings.HasSuffix(content, "\n\n") {
		if !strings.HasSuffix(content, "\n") {
			content += "\n"
		}
		content += "\n"
	}
	content += toolingBoundaryHeading + "\n\n" + fmt.Sprintf(toolingBoundaryBody, tooling)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	if existed {
		return "agents: tooling boundary appended to AGENTS.md", nil
	}
	return "agents: created AGENTS.md with the tooling boundary", nil
}

// boundaryPresent reports whether the AGENTS.md body already carries
// the boundary heading as one of its own lines — a prose mention of
// the heading string must not read as the section itself.
func boundaryPresent(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if line == toolingBoundaryHeading {
			return true
		}
	}
	return false
}

// seedAgentTaskTemplate writes the embedded agent-task issue template
// the first time only: an existing template is human-owned and never
// clobbered.
func seedAgentTaskTemplate(root string) (string, error) {
	path := filepath.Join(root, ".github", "ISSUE_TEMPLATE", "agent-task.md")
	if _, err := os.Stat(path); err == nil {
		return "template: already present (.github/ISSUE_TEMPLATE/agent-task.md)", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, agentTaskTemplate, 0o644); err != nil {
		return "", err
	}
	return "template: created .github/ISSUE_TEMPLATE/agent-task.md", nil
}

// labelStateWorkflowRel and labelStateScriptRel are the label state
// machine's paths in the target checkout — the workflow the state
// script needs is the one the script itself runs at.
const (
	labelStateWorkflowRel = ".github/workflows/label-state.yml"
	labelStateScriptRel   = "opencode/bin/enforce-label-state"
)

// labelStateAssets are the two embedded copies of the factory
// checkout's `.github/workflows/label-state.yml` and
// `opencode/bin/enforce-label-state` (pinned byte-identical by tests,
// like agent-task.md). Modes are the sources' bits: the distributed
// script stays executable (invocable directly by path; the workflow
// runs it through `bash`, so nothing breaks either way). The refresh
// re-pins the mode; an `already present` file whose bits were dropped
// is left as-is, matching the byte-identical-untouched policy.
var labelStateAssets = []struct {
	rel  string
	body []byte
	mode os.FileMode
}{
	{labelStateWorkflowRel, labelStateWorkflow, 0o644},
	{labelStateScriptRel, enforceLabelStateScript, 0o755},
}

// seedLabelStateMechanism installs the queue label state machine —
// .github/workflows/label-state.yml plus opencode/bin/enforce-label-state —
// into the target checkout. It never touches GitHub: the files arrive as
// repo content and the repo owner reviews, commits and pushes them
// themselves (setup never pushes; the GitHub App token cannot write
// workflow files, GH006). One asset at a time:
//   - missing → created;
//   - byte-identical to the factory copy → already present, untouched;
//   - different but git-restorable (the working-tree bytes equal the
//     index or the HEAD copy) → refreshed to the factory copy, reported
//     for the owner's commit;
//   - different and not restorable (a tracked local modification, or an
//     untracked file) → left untouched: content that exists nowhere in
//     git is never clobbered.
func seedLabelStateMechanism(root string) ([]string, error) {
	lines := make([]string, 0, len(labelStateAssets))
	for _, asset := range labelStateAssets {
		line, err := seedLabelStateAsset(root, asset.rel, asset.body, asset.mode)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// seedLabelStateAsset applies the distribution policy to one file and
// reports its outcome as a `label-state:` line.
func seedLabelStateAsset(root, rel string, body []byte, mode os.FileMode) (string, error) {
	path := filepath.Join(root, filepath.FromSlash(rel))
	current, err := os.ReadFile(path)
	switch {
	case os.IsNotExist(err):
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return "", err
		}
		if err := writeFileMode(path, body, mode); err != nil {
			return "", err
		}
		return "label-state: created " + rel, nil
	case err != nil:
		return "", err
	case bytes.Equal(current, body):
		return "label-state: already present (" + rel + ")", nil
	}
	if gitRestorable(root, rel, current) {
		if err := writeFileMode(path, body, mode); err != nil {
			return "", err
		}
		return "label-state: refreshed stale " + rel + " (git-restorable — commit to apply)", nil
	}
	if gitTracked(root, rel) {
		return "label-state: left locally modified " + rel + " untouched — never clobbered", nil
	}
	return "label-state: left untracked " + rel + " untouched — never clobbered", nil
}

// writeFileMode writes body and pins the mode: os.WriteFile applies
// mode only at creation, so a refreshed file would otherwise keep the
// stale copy's bits.
func writeFileMode(path string, body []byte, mode os.FileMode) error {
	if err := os.WriteFile(path, body, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

// gitRestorable reports whether the file's current bytes can still be
// recovered from the target checkout's git state — equal to the staged
// (index) copy or the HEAD copy — so replacing it with the factory copy
// loses nothing. Any git failure (not a repo, unborn HEAD, path absent
// from it) answers false: the file is then never rewritten.
func gitRestorable(root, rel string, current []byte) bool {
	for _, spec := range []string{":" + rel, "HEAD:" + rel} {
		if have, ok := gitBlob(root, spec); ok && bytes.Equal(have, current) {
			return true
		}
	}
	return false
}

// gitBlob reads one blob through `git show` byte-exactly (runOutRaw —
// runOut trims the terminating newline these files carry).
func gitBlob(root, spec string) ([]byte, bool) {
	out, err := runOutRaw("git", "-C", root, "show", spec)
	if err != nil {
		return nil, false
	}
	return out, true
}

// gitTracked reports whether the path has an entry in the checkout's
// index; a failed ls-files (no git repo) answers false.
func gitTracked(root, rel string) bool {
	out, err := runOut("git", "-C", root, "ls-files", "--", rel)
	return err == nil && out != ""
}

// verifyLabelStatePushed reports (#742) whether the two label-state
// files the seed step just dealt with are on the repo's default branch
// yet: setup writes them to the checkout but never commits or pushes
// (GH006 — the App token cannot write workflow files), so files that
// exist locally but not on the remote are an action item for the repo
// owner, reported like the credential preflight lines — never a
// failure. A 404 from the contents API means "not on the branch"; any
// other API error degrades the whole step to one "unable to verify"
// line so a dead token or network loss cannot abort setup or fake a
// present answer.
func verifyLabelStatePushed(e *Env, repo string) string {
	body, err := GhApp(e, "api", "repos/"+repo)
	if err != nil {
		return labelStateUnverified(repo, "", err)
	}
	var meta struct {
		DefaultBranch string `json:"default_branch"`
	}
	if jsonErr := json.Unmarshal([]byte(strings.TrimSpace(body)), &meta); jsonErr != nil || meta.DefaultBranch == "" {
		return fmt.Sprintf("label-state: unable to verify on %s — unexpected gh output %q", repo, strings.TrimSpace(body))
	}
	branch := meta.DefaultBranch
	var missing []string
	for _, rel := range []string{labelStateWorkflowRel, labelStateScriptRel} {
		if _, err := GhApp(e, "api", "repos/"+repo+"/contents/"+rel+"?ref="+branch); err != nil {
			if strings.Contains(err.Error(), " 404 Not Found") { // exact gh 404 stderr suffix
				missing = append(missing, rel)
				continue
			}
			return labelStateUnverified(repo, branch, err)
		}
	}
	at := repo + "@" + branch
	if len(missing) == 0 {
		return fmt.Sprintf("label-state: already pushed to %s (%s, %s)", at, labelStateWorkflowRel, labelStateScriptRel)
	}
	return "label-state: written locally, not yet pushed to " + at + " (" + strings.Join(missing, ", ") + ")"
}

// labelStateUnverified flattens a gh failure into the #742 report
// line: multi-line stderr becomes one line, and the branch is named
// only when it was resolved before the failure.
func labelStateUnverified(repo, branch string, cause error) string {
	at := repo
	if branch != "" {
		at += "@" + branch
	}
	return fmt.Sprintf("label-state: unable to verify on %s (%s)", at, strings.ReplaceAll(cause.Error(), "\n", " "))
}
