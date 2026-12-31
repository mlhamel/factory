package setup

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/theme"
)

// #1260: a setup pass that seeds repo files ends with a consent gate —
// with a terminal it asks one yes/no after the consolidated report, and
// a yes ships the seeded files as one conventional commit on a dated
// branch, pushed, with the pull request opened via gh. Anything else —
// a refusal, an EOF, a non-terminal host, a rail finding or a failed
// step — leaves the checkout exactly as the pass made it and hands
// back the copy-paste block for the hand ship.

// shipCommitTitle is the single conventional commit the ship flow
// creates — and the title of the pull request the flow opens.
const shipCommitTitle = "chore: seed factory repo files"

// shipItems are the seeder rows and the repo paths they own — the
// ship flow's whole staging allowlist: the tooling boundary in
// AGENTS.md, the issue template and the factory.toml scaffold. A ship
// commit never carries anything else.
var shipItems = []struct {
	name string
	path string
}{
	{"agents", "AGENTS.md"},
	{"template", ".github/ISSUE_TEMPLATE/agent-task.md"},
	{"config", config.FactoryTomlName},
}

// shipSeededPaths maps a pass's three seeder rows to the repo paths
// the pass actually wrote: a row counts only in the setupCreated state
// — the state seedReportStep assigns when its detail line says the
// file was written now, not "absent" (--check) and not "already
// present" (an idempotent re-run). Empty is the pass's signal that no
// ship gate is owed at all.
func shipSeededPaths(seeders []setupStep) []string {
	var paths []string
	for _, item := range shipItems {
		for _, st := range seeders {
			if st.name == item.name && st.state == setupCreated {
				paths = append(paths, item.path)
			}
		}
	}
	return paths
}

// Ship gate seams — the defaults do the real work; tests pin fakes
// over the doc comments.
var (
	// shipStdout carries the interactive ask path's report print:
	// Setup returns only the ask/ship tail as its out (the caller
	// prints the return value once), so on the ask path the report
	// goes out here instead — exactly once, before the question.
	shipStdout io.Writer = os.Stdout

	// shipRunGit runs one captured git invocation in dir: stdout
	// trimmed (config.RunOut's contract), stderr folded into the
	// error with the argv, the exec error wrapped so an ExitError
	// stays readable with errors.As.
	shipRunGit = func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		var out, errOut strings.Builder
		cmd.Stdout = &out
		cmd.Stderr = &errOut
		runErr := cmd.Run()
		stdout := strings.TrimRight(out.String(), "\n")
		if runErr != nil {
			argv := strings.Join(args, " ")
			if stderr := strings.TrimSpace(errOut.String()); stderr != "" {
				return stdout, fmt.Errorf("git %s: %w: %s", argv, runErr, stderr)
			}
			return stdout, fmt.Errorf("git %s: %w", argv, runErr)
		}
		return stdout, nil
	}

	// shipPrFn opens the pull request and returns its URL. The default
	// mints the installation token and execs gh with the token in the
	// child's GH_TOKEN: ghapp.Run's gh mode owns its own stdio and
	// cannot return the URL, so the capture stays setup-local.
	shipPrFn = func(e *Env, repo, base, branch, title, body string) (string, error) {
		token, err := shipToken(e, repo)
		if err != nil {
			return "", fmt.Errorf("minting the PR token failed: %w", err)
		}
		return shipPrExec(token,
			"pr", "create",
			"--repo", repo,
			"--base", base,
			"--head", branch,
			"--title", title,
			"--body", body,
		)
	}

	// shipToken mints the PR create token — the same cached
	// installation mint every gh caller shares (config.GhAccessToken).
	shipToken = func(e *Env, repo string) (string, error) {
		return e.GhAccessToken()
	}

	// shipNow pins the branch date; tests freeze it.
	shipNow = func() time.Time { return time.Now() }
)

// shipPrExec runs gh once with the minted token in GH_TOKEN. The child
// env is the ambient env minus its own token variables — an inherited
// one would win gh's credential lookup, the fallback the mint exists
// to replace (ghChildEnv's rule) — stdout is captured for the URL and
// stderr folds into the error (the GhApp contract).
func shipPrExec(token string, args ...string) (string, error) {
	childEnv := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch name {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN":
			continue
		}
		childEnv = append(childEnv, kv)
	}
	childEnv = append(childEnv, "GH_TOKEN="+token)
	cmd := exec.Command("gh", args...)
	cmd.Env = childEnv
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	runErr := cmd.Run()
	stdout := strings.TrimRight(out.String(), "\n")
	if runErr != nil {
		argv := strings.Join(args, " ")
		if stderr := strings.TrimSpace(errOut.String()); stderr != "" {
			return stdout, fmt.Errorf("gh %s: %w: %s", argv, runErr, stderr)
		}
		return stdout, fmt.Errorf("gh %s: %w", argv, runErr)
	}
	return stdout, nil
}

// shipOrFinish closes a write pass: a pass whose seeders wrote repo
// file(s) goes through the #1260 consent gate, any other pass finishes
// exactly as before.
func shipOrFinish(e *Env, out *strings.Builder, root, repo string, sp *spinner.Spinner,
	seeders, steps []setupStep, hint string) (string, string, error) {
	paths := shipSeededPaths(seeders)
	if len(paths) == 0 {
		return finishSetupReport(out, steps, hint)
	}
	return shipGate(e, out, root, repo, sp, paths, steps, hint)
}

// shipGate runs the #1260 consent gate over a pass that wrote repo
// files. Rendering the consolidated report and the #746 ErrSetupAction
// wrap stay finishSetupReport's; the gate only replaces the returned
// out with the ask/ship tail — err and hint pass through untouched
// either way (#746 flow): ship trouble is reported in the tail, not in
// the pass's error. Two shapes:
//
//   - a terminal without FACTORY_SETUP_NO_PROMPTS: the report prints
//     here (once — the caller's print of the return value must not
//     repeat it), then one yes/no question. A yes ships; anything else
//     hands back the block with zero git mutation.
//   - any other host: no ask, no mutation — the returned out is the
//     report with the block appended.
func shipGate(e *Env, out *strings.Builder, root, repo string, sp *spinner.Spinner,
	paths []string, steps []setupStep, hint string) (string, string, error) {
	report, hint, err := finishSetupReport(out, steps, hint)
	branch := shipBranchName()
	if !setupPromptsAllowed() {
		// The non-terminal host never asks: the seeded files stay
		// uncommitted and the report carries the hand ship.
		return report + shipHandBlock(root, branch, paths, false), hint, err
	}

	// The ask path: the spinner yields, the report prints, then the
	// question — the report before the question is the #1260 order.
	// Direct callers (tests) may pass no spinner at all.
	if sp != nil {
		sp.Stop()
	}
	fmt.Fprint(shipStdout, report)
	fmt.Fprint(setupPromptOut, theme.Working(setupHUD, "ship setup changes")+
		fmt.Sprintf(" commit %s on %s and open a PR? (y/N): ",
			strings.Join(paths, ", "), branch))
	answer, askErr := readPromptLine(setupStdin)
	if askErr != nil {
		return "ship: reading the answer failed — " + askErr.Error() +
			"; nothing committed\n" + shipHandBlock(root, branch, paths, false), hint, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return shipRun(e, root, repo, branch, paths), hint, err
	default:
		return "ship: refused — nothing committed\n" +
			shipHandBlock(root, branch, paths, false), hint, err
	}
}

// shipBranchName is chore/setup-<YYYY-MM-DD> — the date suffix keeps a
// later re-seed on another day free of the branch-exists rail.
func shipBranchName() string {
	return fmt.Sprintf("chore/setup-%s", shipNow().Format("2006-01-02"))
}

// shipRun ships the seeded files on consent: the rails read the
// checkout before anything is written, then the mutations run one by
// one with a line in the tail, and any interruption reports its step
// with the hand block and stops cleanly — never touching the pass's
// own error.
func shipRun(e *Env, root, repo, branch string, paths []string) string {
	var b strings.Builder
	base, ok, refusal := shipPrecheck(root, branch, paths)
	if !ok {
		return refusal
	}

	if _, err := shipRunGit(root, "checkout", "-b", branch); err != nil {
		return shipInterrupt(&b, "the branch checkout", err, root, branch, paths, false)
	}
	b.WriteString("ship: branched " + branch + "\n")

	if _, err := shipRunGit(root, append([]string{"add", "--"}, paths...)...); err != nil {
		return shipInterrupt(&b, "the staging", err, root, branch, paths, true)
	}
	if _, err := shipRunGit(root, "commit", "-m", shipCommitTitle); err != nil {
		return shipInterrupt(&b, "the commit", err, root, branch, paths, true)
	}
	b.WriteString("ship: committed " + strings.Join(paths, ", ") + "\n")

	// The push leans on the checkout's own credential helper — the
	// same shape the drainer's pushes take.
	if _, err := shipRunGit(root, "push", "-u", "origin", branch); err != nil {
		return shipInterrupt(&b, "the push", err, root, branch, paths, true)
	}
	b.WriteString("ship: pushed " + branch + " to origin\n")

	url, err := shipPrFn(e, repo, base, branch, shipCommitTitle, shipPrBody(paths))
	if err != nil {
		return shipInterrupt(&b, "the pull request", err, root, branch, paths, true)
	}
	b.WriteString("ship: opened " + url + "\n")
	return b.String()
}

// shipPrecheck reads the checkout's shipping rails — the worktree
// carries only seeded-path changes, HEAD is a real branch, origin/HEAD
// names the default branch and the ship branch does not exist yet. ok
// is false with the refusal tail when any rail refuses: nothing has
// moved at that point, and base stays empty.
func shipPrecheck(root, branch string, paths []string) (base string, ok bool, tail string) {
	refuse := func(line string) (string, bool, string) {
		return "", false, line + shipHandBlock(root, branch, paths, false)
	}

	// -uall enumerates untracked files one by one: plain --porcelain
	// collapses a fresh directory to "?? .github/", which would refuse
	// every fresh checkout at the first template seed.
	st, err := shipRunGit(root, "status", "--porcelain", "-uall")
	if err != nil {
		return refuse("ship: reading the worktree failed — " + err.Error() + "\n")
	}
	if perr := shipPorcelain(st, paths); perr != nil {
		return refuse(perr.Error() + "\n")
	}

	head, err := shipRunGit(root, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return refuse("ship: reading HEAD failed — " + err.Error() + "\n")
	}
	if strings.TrimSpace(head) == "HEAD" {
		return refuse("ship: the checkout is on a detached HEAD — refusing to ship; switch to a real branch first\n")
	}

	originBase, err := shipRunGit(root, "rev-parse", "--abbrev-ref", "origin/HEAD")
	if err != nil || strings.TrimSpace(originBase) == "" {
		return refuse("ship: origin/HEAD is unset — refusing to ship without a default branch; fix it first with: git remote set-head origin --auto\n")
	}
	base = strings.TrimPrefix(strings.TrimSpace(originBase), "origin/")

	branches, err := shipRunGit(root, "branch", "--list", branch)
	if err != nil {
		return refuse("ship: reading the branches failed — " + err.Error() + "\n")
	}
	if strings.TrimSpace(branches) != "" {
		return refuse("ship: branch " + branch + " already exists — refusing; ship on a fresh branch by hand\n")
	}
	return base, true, ""
}

// shipPorcelain allows exactly the seeded paths' own changes — the
// created files' `??` and the appended boundary's ` M` classes — and
// refuses everything else: a worktree with foreign staged or unstaged
// work never sees a ship commit, the hand block keeps every file
// exactly where it is (#909's migration rows and any user change
// included).
func shipPorcelain(st string, paths []string) error {
	allowed := make(map[string]bool, len(paths))
	for _, p := range paths {
		allowed[p] = true
	}
	for _, line := range strings.Split(st, "\n") {
		if line == "" {
			continue
		}
		if len(line) < 4 {
			return fmt.Errorf("ship: unrecognizable status entry %q — refusing to ship", line)
		}
		path := strings.TrimSpace(line[3:])
		if !allowed[path] {
			return fmt.Errorf("ship: the worktree carries changes setup did not seed (%q) — refusing to commit foreign work", path)
		}
		if class := line[:2]; class != "??" && class != " M" {
			return fmt.Errorf("ship: %q sits in status class %q — a class this pass did not create; refusing to commit it", path, class)
		}
	}
	return nil
}

// shipInterrupt closes a failed ship step: the failure line, then the
// hand block — skipCheckout drops the branch line for a failure that
// already created the branch, so every printed command still applies
// to the checkout as the pass left it.
func shipInterrupt(b *strings.Builder, stage string, err error, root, branch string,
	paths []string, skipCheckout bool) string {
	fmt.Fprintf(b, "ship: %s failed — %v\n", stage, err)
	b.WriteString(shipHandBlock(root, branch, paths, skipCheckout))
	return b.String()
}

// shipPrBody is the pull request body — exactly one line per seeded
// file.
func shipPrBody(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		fmt.Fprintf(&b, "- seeds %s\n", p)
	}
	return strings.TrimRight(b.String(), "\n")
}

// shipHandBlock renders the copy-paste commands that finish the ship
// by hand — the only fallback the gate leaves behind. Printing it
// never touches the checkout.
func shipHandBlock(root, branch string, paths []string, skipCheckout bool) string {
	var b strings.Builder
	b.WriteString("queue: to ship the seeded file(s) by hand, copy-paste:\n\n")
	fmt.Fprintf(&b, "    cd %s\n", root)
	if !skipCheckout {
		fmt.Fprintf(&b, "    git checkout -b %s\n", branch)
	}
	fmt.Fprintf(&b, "    git add -- %s\n", strings.Join(paths, " "))
	fmt.Fprintf(&b, "    git commit -m %q\n", shipCommitTitle)
	fmt.Fprintf(&b, "    git push -u origin %s\n", branch)
	return b.String()
}
