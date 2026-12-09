package queue

import (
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

// defaultToolingRepo is where defects of the factory tooling itself
// are filed; --tooling-repo overrides it in the AGENTS.md boundary
// text.
const defaultToolingRepo = "mlhamel/factory"

// SetupOptions tunes Setup:
//   - ToolingRepo replaces `mlhamel/factory` in the AGENTS.md boundary
//     text for shops that vendor their own factory checkout.
//   - NoInstall stops one step before `factory queue install`; the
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
// boundary and — unless NoInstall — the same units as `factory queue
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

	configLine, err := seedRepoConfig(root)
	if err != nil {
		return "", "", err
	}

	out := &strings.Builder{}
	fmt.Fprintf(out, "queue: setup for %s\n", repo)
	if e.Verbose {
		fmt.Fprint(out, e.VerboseTargets())
	}
	fmt.Fprintln(out, labelLine)
	fmt.Fprintln(out, agentsLine)
	fmt.Fprintln(out, templateLine)
	fmt.Fprintln(out, configLine)
	if opts.NoInstall {
		fmt.Fprintln(out, "units: skipped (--no-install)")
		return out.String(), "add the drainer later with: factory queue install\n", nil
	}
	sp.Stop()
	installOut, installHint, err := Install(e)
	if err != nil {
		return "", "", err
	}
	out.WriteString(installOut)
	return out.String(), installHint, nil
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
