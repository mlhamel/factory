package setup

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/theme"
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
//   - NoInstall stops one step before `factory install`; the
//     drainer units can be wired later with that command.
//   - Check runs every verification read-only (#746): no file write,
//     no label create, no unit install — each step reports what a
//     full setup would create, and absent artifacts become action
//     items whose fix is the command that creates them.
type SetupOptions struct {
	ToolingRepo string
	NoInstall   bool
	Check       bool
	// Provider and Model pre-answer the #858 prompts: a set value skips
	// its prompt in an interactive run and is the sole answer source in
	// a non-interactive one (the file's current value fills the gap).
	// --check ignores both — nothing is writable in a check.
	Provider string
	Model    string
}

// setupLabels mirrors .github/labels.yml in the factory checkout; gh
// label commands take the hex color bare, without the '#'.
var setupLabels = []struct {
	name, color, description string
}{
	{"agent-ready", "0e8a16", "Triaged, in the queue — ready for an agent session to pick up"},
	{"agent-working", "fbca04", "Claimed by an agent session — work in progress"},
	{"agent-done", "1d76db", "Agent finished — PR open, awaiting human review/merge"},
	{"agent-blocked", "d4c5f9", "Held — blocked by an open issue a queued session depends on"},
	{"needs-human", "d93f0b", "Agent blocked — needs a human decision or input"},
	{"needs-triage", "e99695", "Agent-created issue, awaiting human triage before work starts"},
	{"tracker", "5319e7", "Parent/tracker with open sub-issues — not a queue state"},
	{"team-integrate", "006b75", "Team tracker armed for the integrator — slices landed, assembling one PR"},
}

const toolingBoundaryHeading = "## Tooling boundary"

// toolingBoundaryBody is the boundary wording, wrapped at 78 columns;
// %s is the tooling repo.
const toolingBoundaryBody = "Defects of this project: file here as an agent task\n" +
	"(.github/ISSUE_TEMPLATE/agent-task.md), label it `agent-ready`. Defects of the\n" +
	"factory tooling itself (queue drainer, gh-app-token, opencode plumbing): file\n" +
	"them in `%s`, label `needs-triage`, and reference the issue here.\n" +
	"Never modify factory files from this repo — it is not checked out here.\n"

// ErrSetupAction marks a setup pass that completed but left at least
// one step wanting manual action (#746): Setup wraps it in the error
// it returns so cmd/factory can exit with the distinct code 2 while
// the full report still lands on stdout. Hard failures — unknown
// arguments, missing gh, a mid-pass error — keep exit 1.
var ErrSetupAction = errors.New("setup action required")

// setupState is one consolidated-report row's verdict (#746). absent
// exists only in --check ("setup would create the artifact"); action
// required marks manual work in either mode.
type setupState string

const (
	setupVerified       setupState = "✓"
	setupCreated        setupState = "created"
	setupPresent        setupState = "present"
	setupSkipped        setupState = "skipped"
	setupAbsent         setupState = "absent"
	setupActionRequired setupState = "action required"
	// waiting marks a wait-only finding (#1259): nothing is broken and
	// nothing for a human or agent to fix — the item sits out a
	// rate-limit window the limiter itself tracks, self-recovering at
	// the first successful mint after the reset. Rows render under
	// their own dim heading, outside "remaining manual actions" and
	// the exit-code count.
	setupWaiting setupState = "waiting"
	// removed is a settled write-pass finding (#909): the pass deleted
	// the artifact itself — no manual action, the detail line says what
	// to commit.
	setupRemoved setupState = "removed"
)

// setupHUD is the pass's palette carrier (#976): Setup seeds it from
// the env's HUD at entry — cmd/factory fills e.HUD through theme.For
// (the TTY and NO_COLOR gate lives there, not here) — and every setup
// render dresses through it. Its zero value, what tests and direct
// stage calls see, makes every dressing helper a no-op, keeping
// rendered text byte-identical to the plain form.
var setupHUD theme.Palette

// setupRole maps a step's verdict onto the theme role, matching the
// status/list mapping: settled findings (verified / created / present
// / removed) print as completed work, skipped and waiting recede, and
// the actionable verdicts — absent and action required — surface as
// blocked work. An unknown state renders unchanged.
func setupRole(state setupState) func(string) string {
	switch state {
	case setupVerified, setupCreated, setupPresent, setupRemoved:
		return func(s string) string { return theme.Done(setupHUD, s) }
	case setupSkipped, setupWaiting:
		return func(s string) string { return theme.Dim(setupHUD, s) }
	case setupAbsent, setupActionRequired:
		return func(s string) string { return theme.Blocked(setupHUD, s) }
	}
	return func(s string) string { return s }
}

// setupStageRole picks a concatenated stage line's role from its
// steps' worst verdict: the stage prints one line for several rows,
// and the row the reader must notice decides the tag's color. Waiting
// outranks skipped but stays under every actionable verdict (#1259):
// it is not work, only a window.
func setupStageRole(steps []setupStep) func(string) string {
	worst := setupVerified
	for _, st := range steps {
		switch st.state {
		case setupAbsent, setupActionRequired:
			return setupRole(st.state)
		case setupSkipped:
			if worst == setupVerified {
				worst = setupSkipped
			}
		case setupWaiting:
			if worst == setupVerified || worst == setupSkipped {
				worst = setupWaiting
			}
		}
	}
	return setupRole(worst)
}

// dressSetupLine colors a detail line's leading tag — everything
// before the first ": " — with the role fn of the report row derived
// from that line (#976): the tag carries the verdict color, the body
// — prose, URLs, commands, paths — stays plain and greppable. Lines
// without a "tag: " head, and continuations inside a multi-line
// finding, pass through untouched; on the zero palette the dressing
// is a no-op.
func dressSetupLine(line string, dress func(string) string) string {
	if dress == nil {
		return line
	}
	lines := strings.Split(line, "\n")
	for i, l := range lines {
		tag, rest, ok := strings.Cut(l, ": ")
		if !ok {
			continue
		}
		// The cut consumes the ": " separator whole — the space is
		// re-appended outside the color frame, so the styled line is
		// the plain line with one wrap added and no byte moved.
		lines[i] = dress(tag+":") + " " + rest
	}
	return strings.Join(lines, "\n")
}

// setupPromptAsk/Note/Err pick the prompt-line roles (#976): the
// question heads run hot (Working), informational notices recede
// (Dim) and re-ask failures raise (Alarm) — the same palette the
// report uses, on the stderr-bound prompt channel. Question bodies —
// URLs, commands, paths — carry no color: tag-shaped questions dress
// only their leading tag, via dressSetupLine, and tagless bodies pass
// through untouched; the provider/model/api-key heads dress their
// head word alone and keep the choices and trailing space plain.
func setupPromptAsk(s string) string  { return theme.Working(setupHUD, s) }
func setupPromptNote(s string) string { return theme.Dim(setupHUD, s) }
func setupPromptErr(s string) string  { return theme.Alarm(setupHUD, s) }

// setupStep couples a step's verdict with the manual fix it needs —
// fix carries text only on actionable steps. Each row is derived from
// the step's own detail line: the lines printed above the report stay
// the single source of truth.
type setupStep struct {
	name  string
	state setupState
	fix   string
}

// setupWaitHint is the single dim hint the waiting bucket ends with:
// the drainer recovers on its own — the limiter drops the hold at the
// first successful mint after the reset — and re-running setup is an
// optional confirmation, not an action (#1259).
const setupWaitHint = "drainer self-recovers: retries during the hold spend no quota, the hold lifts at the first successful mint after the reset — re-running setup is optional confirmation"

// renderSetupReport renders the consolidated block appended after the
// detail lines: one row per step, then the remaining-manual-actions
// list — "none" plus "setup ready" when every step is fine or nothing
// but wait-only rows is open, else one item per actionable step with
// the trailing count. Wait-only rows (#1259) render under their own
// dim heading with the hint, outside the manual-action list — they
// are windows, not work.
func renderSetupReport(steps []setupStep) string {
	var b strings.Builder
	b.WriteString(theme.Heading(setupHUD, "queue: setup report") + "\n")
	var items, waits []string
	for _, st := range steps {
		dress := setupRole(st.state)
		row := "  " + dress(st.name+": "+string(st.state))
		if st.fix != "" {
			row += " — " + st.fix
		}
		b.WriteString(row + "\n")
		if st.state == setupActionRequired || st.state == setupAbsent {
			items = append(items, fmt.Sprintf("  - %s: %s", st.name, st.fix))
		}
		if st.state == setupWaiting {
			waits = append(waits, fmt.Sprintf("  - %s: %s", st.name, st.fix))
		}
	}
	if len(waits) > 0 {
		b.WriteString("queue: " + theme.Dim(setupHUD, "waiting on the clock:") + "\n")
		for _, item := range waits {
			b.WriteString(item + "\n")
		}
		b.WriteString("queue: " + theme.Dim(setupHUD, setupWaitHint) + "\n")
	}
	if len(items) == 0 {
		b.WriteString("queue: " + theme.Dim(setupHUD, "remaining manual actions: none") + "\n")
		b.WriteString("queue: " + theme.Done(setupHUD, "setup ready") + "\n")
	} else {
		b.WriteString("queue: " + theme.Dim(setupHUD, "remaining manual actions:") + "\n")
		for _, item := range items {
			b.WriteString(item + "\n")
		}
		fmt.Fprint(&b, "queue: "+theme.Alarm(setupHUD,
			fmt.Sprintf("setup action required (%d)", len(items)))+"\n")
	}
	return "\n" + b.String()
}

// finishSetupReport appends the consolidated report to out and returns
// the pass's final (out, hint, error): a pass that left actions open
// wraps ErrSetupAction (#746) — exit 2 with the report kept on stdout;
// a clean pass returns the hint and a nil error.
func finishSetupReport(out *strings.Builder, steps []setupStep, hint string) (string, string, error) {
	out.WriteString(renderSetupReport(steps))
	if n := setupActionCount(steps); n > 0 {
		return out.String(), "", fmt.Errorf("%w: %d item(s) — see the report above", ErrSetupAction, n)
	}
	return out.String(), hint, nil
}

// setupActionCount counts the steps wanting manual work: action rows
// plus --check's absent artifacts (#746).
func setupActionCount(steps []setupStep) int {
	n := 0
	for _, st := range steps {
		if st.state == setupActionRequired || st.state == setupAbsent {
			n++
		}
	}
	return n
}

// appReportStep derives the app row (#744): installed is present; a
// rate-limited line is wait-only (#1259) — the fix carries the item
// text through, so the row reads item, stamp, delta; the
// not-installed and installation-unknown findings are actions whose
// fix is the detail line's own instruction.
func appReportStep(line string) setupStep {
	if strings.HasPrefix(line, "app: installed") {
		return setupStep{"app", setupPresent, ""}
	}
	if strings.Contains(line, "is rate limited (installation quota exhausted)") {
		return setupStep{"app", setupWaiting, strings.TrimPrefix(line, "app: ")}
	}
	return setupStep{"app", setupActionRequired, strings.TrimPrefix(line, "app: ")}
}

// keyReportStep derives the key row (#744): present, otherwise an
// action — all three findings (absent, not a regular file, wrong
// mode) end in a put/chmod instruction the line itself carries.
func keyReportStep(line string) setupStep {
	if strings.HasPrefix(line, "key: present") {
		return setupStep{"key", setupPresent, ""}
	}
	return setupStep{"key", setupActionRequired, strings.TrimPrefix(line, "key: ")}
}

// labelsReportStep derives the labels row: the whole set present, the
// absent set in --check (fix: re-run setup), or a create pass that
// wrote something.
func labelsReportStep(line string) setupStep {
	switch {
	case strings.HasPrefix(line, "labels: all"):
		return setupStep{"labels", setupPresent, ""}
	case strings.HasPrefix(line, "labels: absent"):
		return setupStep{"labels", setupAbsent, "run: factory setup"}
	case strings.HasPrefix(line, "labels: could not verify"):
		// The credential problem is the app row's finding (#779);
		// like #742's degrade-to-report-only rule, this row stays ✓
		// with the reason on the detail line above.
		return setupStep{"labels", setupVerified, ""}
	default:
		return setupStep{"labels", setupCreated, ""}
	}
}

// seedReportStep derives a file-seeding row (tooling boundary, issue
// template, factory.toml): absent in --check means setup would create
// it, "already present" is untouched, anything else was written now.
func seedReportStep(name, line string) setupStep {
	switch {
	case strings.Contains(line, "absent"):
		return setupStep{name, setupAbsent, "run: factory setup"}
	case strings.Contains(line, "already present"):
		return setupStep{name, setupPresent, ""}
	default:
		return setupStep{name, setupCreated, ""}
	}
}

// labelStateReportStep derives the label-state row (#908): the label
// state machine is the drainer's own Go reconciler — internal/labelstate,
// wired into every run pass (#907) — so setup distributes no per-repo
// files and has nothing to seed or verify on the repo. The row is
// constant ✓: the surface it reports is compiled into the binary.
func labelStateReportStep() setupStep {
	return setupStep{"label-state", setupVerified, ""}
}

// unitsReportStep derives the units row before Install touches
// anything (#746): units already on disk are a re-install in place (a
// second run reports every step present), a fresh render is created.
// Deliberately not is-active-derived — a stopped timer is honest on a
// dev box while the rendered files stay in place.
func unitsReportStep(e *Env) setupStep {
	if len(missingUnitFiles(e)) > 0 {
		return setupStep{"units", setupCreated, ""}
	}
	return setupStep{"units", setupPresent, ""}
}

// Setup seeds a workspace repo with the full queue tooling: the five
// queue labels, the agent-task issue template, the AGENTS.md tooling
// boundary and — unless NoInstall — the same units as `factory
// install`. Every step is idempotent and reported as created /
// already present / skipped so the command can be re-run.
//
// The pass closes with a consolidated report (#746): one row per step
// (✓, created, present, skipped, action required) followed by the
// remaining manual actions — none left means "setup ready"; any open
// action wraps ErrSetupAction so the CLI exits 2. With Check the pass
// is read-only: it reports what setup would create and writes nothing.
func Setup(e *Env, opts SetupOptions) (string, string, error) {
	if opts.ToolingRepo == "" {
		opts.ToolingRepo = defaultToolingRepo
	}
	// #976: the pass renders through the theme palette the env
	// carries — cmd/factory fills e.HUD via theme.For, whose TTY and
	// NO_COLOR gate decide styled vs plain. The carrier is scoped to
	// this pass: direct stage calls (tests, other commands) keep
	// dressing as a no-op.
	origHUD := setupHUD
	setupHUD = e.HUD
	defer func() { setupHUD = origHUD }()
	sp := spinner.Start("setting up the queue")
	defer sp.Stop()

	repo, ok := config.RepoSlug(e)
	if !ok {
		return "", "", fmt.Errorf("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}
	if e.Slug == "" {
		e.Slug = config.StateSlug(repo)
	}
	root := absRepoRoot(e)

	// #936: the prereq stage runs before every credential- or machine-
	// touching step — git and docker are the two binaries every later
	// stage silently leans on, so a missing or unreachable one stops
	// the pass early (write and --check alike) with its single
	// remediation instead of a storm of downstream failures. Healthy
	// prereqs change nothing on a full pass: the stage says nothing and
	// adds no rows; --check keeps reporting both of them read-only.
	prereqLine, prereqSteps, prereqStop := prereqSetupStage(opts.Check)
	if prereqStop {
		sp.Stop()
		early := &strings.Builder{}
		fmt.Fprintf(early, "queue: setup for %s\n", theme.Heading(setupHUD, repo))
		fmt.Fprintln(early, dressSetupLine(prereqLine, setupStageRole(prereqSteps)))
		return finishSetupReport(early, prereqSteps, "")
	}

	// #934: the host-CLI provisioning stage runs before every later
	// stage — on a fresh host there is no gh yet, so the gh prereq
	// check and the GitHub App stage would die before this pass could
	// install it. Each CLI gets one detail line and one report row;
	// stop marks a pass that must not continue past the CLIs (a hard
	// gh install failure, a refused unmanaged copy, or — in --check,
	// which never downloads — a gh this pass cannot use). opencode
	// findings alone never stop: nothing later needs it until the
	// first drain.
	cliLine, cliSteps, cliStop := provisionCLIStage(provisionTargets(), opts.Check, nil)
	if cliStop {
		sp.Stop()
		early := &strings.Builder{}
		fmt.Fprintf(early, "queue: setup for %s\n", theme.Heading(setupHUD, repo))
		fmt.Fprintln(early, dressSetupLine(cliLine, setupStageRole(cliSteps)))
		return finishSetupReport(early, cliSteps, "")
	}
	if err := CheckGhPrereqs(e, "issue artifacts need"); err != nil {
		return "", "", err
	}

	// #880: the GitHub App credentials stage runs before the reach
	// fail-fast below — with resolving credentials it verifies by
	// minting (never a second app), and every shape it cannot verify
	// reports the manual instructions and stops the pass; the reach
	// check must not run before a pair even exists. A stopped pass
	// leaves the stage's classified fix in an early minimal report
	// built from the same preflight the full pass would print.
	appStageLine, appStageStep, appStop, stageErr := githubAppSetupStage(e, repo, opts, sp)
	if stageErr != nil {
		return "", "", stageErr
	}
	if appStop {
		sp.Stop()
		preflightApp, preflightKey := credentialPreflight(e, repo)
		// The rows derive from the detail lines before they render:
		// dedicated step vars so the dressing below cannot outrun the
		// parse (the lines stay the single source of truth, #976).
		appStep, keyStep := appReportStep(preflightApp), keyReportStep(preflightKey)
		early := &strings.Builder{}
		fmt.Fprintf(early, "queue: setup for %s\n", theme.Heading(setupHUD, repo))
		fmt.Fprintln(early, dressSetupLine(preflightApp, setupRole(appStep.state)))
		fmt.Fprintln(early, dressSetupLine(preflightKey, setupRole(keyStep.state)))
		fmt.Fprintln(early, dressSetupLine(appStageLine, setupRole(appStageStep.state)))
		return finishSetupReport(early, []setupStep{appStep, keyStep, appStageStep}, "")
	}

	// Fail fast on the GitHub App token before touching the checkout:
	// label create is the only other network call and a dead token
	// would otherwise surface mid-setup.
	if _, err := GhAppFn(e, "repo", "view", repo, "--json", "nameWithOwner"); err != nil {
		// A mint the helper refuses (#881) is credentialPreflight's
		// finding, not this probe's: appInstallationLine classifies the
		// helper's die texts (not-installed action, could-not-verify —
		// #779/#746) and the pass must reach that report. Fall through
		// on mint-class errors; keep the hard abort for gh-level ones.
		var mint *config.GhMintError
		if !errors.As(err, &mint) {
			return "", "", fmt.Errorf("cannot reach %s with the GitHub App token — check the installation for this repo (%v)", repo, err)
		}
	}

	// #744: report-only credential preflight — two findings that never
	// abort the run: the GitHub App installation on this repo and the
	// App private key at the path the token helper reads.
	appLine, keyLine := credentialPreflight(e, repo)
	appStep, keyStep := appReportStep(appLine), keyReportStep(keyLine)

	// Every step runs (or, with Check, is mirrored read-only by) its
	// seeder and appends its detail line; the consolidated report's
	// row (#746) is derived from that line in the step list below, so
	// the detail lines stay the single source of truth.
	labelLine, err := createMissingLabels(e, repo, opts.Check)
	if err != nil {
		return "", "", err
	}
	labelStep := labelsReportStep(labelLine)
	agentsLine, err := seedToolingBoundary(root, opts.ToolingRepo, opts.Check)
	if err != nil {
		return "", "", err
	}
	agentsStep := seedReportStep("agents", agentsLine)
	templateLine, err := seedAgentTaskTemplate(root, opts.Check)
	if err != nil {
		return "", "", err
	}
	templateStep := seedReportStep("template", templateLine)

	// #908: the label-state mechanism lives in the drainer — the run
	// pass reconciles the repo's issues and pull requests every pass
	// (#907, internal/labelstate) — so setup seeds no per-repo files,
	// verifies nothing on the remote and reports the reconciler
	// surface instead.
	labelStateStep := labelStateReportStep()

	// #909: repos seeded before #908 stopped distributing the
	// label-state pair still carry it — the migration pins each
	// factory-managed stale copy against the last shipped bytes and
	// reports what to commit; a write pass also removes them itself.
	migrationLines, migrationSteps, err := LabelStateMigrationStage(root, opts.Check)
	if err != nil {
		return "", "", err
	}

	var configLine string
	if opts.Check {
		configLine, err = config.SeedRepoConfigCheck(root)
	} else {
		configLine, err = config.SeedRepoConfig(root)
	}
	if err != nil {
		return "", "", err
	}
	configStep := seedReportStep("config", configLine)

	// #858: the provider/model/key stage runs after the config seed so
	// factory.toml exists for the knob write. Its line prints right
	// after the config one and its row slots in right after config's
	// in the step list, in every branch.
	providerLine, providerStep, err := providerSetupStage(opts, root, sp)
	if err != nil {
		return "", "", err
	}

	// #933: the opencode config-home stage materializes the embedded
	// payload into the host's config dir — fresh write, symlink
	// migration, user-directory backup — whether a checkout exists or
	// not. Its lines print after the provider one and its single row
	// slots in after provider's, in every branch.
	ocConfigLines, ocConfigStep, err := opencodeConfigStage(opts.Check)
	if err != nil {
		return "", "", err
	}

	// #803: the WSL2 environment checks run inside setup's pass so a
	// WSL2 host surfaces its gaps here instead of at the first broken
	// drain. Gated on the host: a native Linux/macOS pass prints none
	// of it and its step list gains no rows.
	wsl2Report, wsl2Steps := wsl2SetupPreflight(e)

	out := &strings.Builder{}
	fmt.Fprintf(out, "queue: setup for %s\n", theme.Heading(setupHUD, repo))
	// #936: the prereqs detail line leads a --check pass; a full pass
	// with healthy prereqs prints nothing here — the stage adds no row.
	if prereqLine != "" {
		fmt.Fprintln(out, dressSetupLine(prereqLine, setupStageRole(prereqSteps)))
	}
	fmt.Fprintln(out, dressSetupLine(appLine, setupRole(appStep.state)))
	fmt.Fprintln(out, dressSetupLine(keyLine, setupRole(keyStep.state)))
	if e.Verbose {
		fmt.Fprint(out, e.VerboseTargets())
	}
	fmt.Fprintln(out, dressSetupLine(labelLine, setupRole(labelStep.state)))
	fmt.Fprintln(out, dressSetupLine(agentsLine, setupRole(agentsStep.state)))
	fmt.Fprintln(out, dressSetupLine(templateLine, setupRole(templateStep.state)))
	// #908: the label-state detail line is the reconciler surface —
	// the #907 run pass applies the internal/labelstate machine, so no
	// per-repo files are distributed and nothing is verified remotely.
	fmt.Fprintln(out, dressSetupLine(fmt.Sprintf(
		"label-state: reconciled by the drainer pass on %s — no per-repo files required", repo),
		setupRole(labelStateStep.state)))
	// #909: the migration findings follow it — at most one line per
	// once-seeded path, absent from a clean checkout entirely.
	for _, line := range migrationLines {
		fmt.Fprintln(out, dressSetupLine(line, setupStageRole(migrationSteps)))
	}
	fmt.Fprintln(out, dressSetupLine(configLine, setupRole(configStep.state)))
	fmt.Fprintln(out, dressSetupLine(providerLine, setupRole(providerStep.state)))
	// #933: the config-home report follows the provider one.
	for _, line := range ocConfigLines {
		fmt.Fprintln(out, dressSetupLine(line, setupRole(ocConfigStep.state)))
	}
	fmt.Fprintln(out, dressSetupLine(appStageLine, setupRole(appStageStep.state)))
	if opts.Check {
		unitsLine, unitsStep := checkUnits(e)
		fmt.Fprintln(out, dressSetupLine(unitsLine, setupRole(unitsStep.state)))
		sandboxReport, sandboxStep := sandboxSetupPreflight(e, opts.Check)
		out.WriteString(sandboxReport)
		gvisorLines, gvisorStep := gvisorSetupStage(e, opts.Check)
		for _, line := range gvisorLines {
			fmt.Fprintln(out, dressSetupLine(line, setupRole(gvisorStep.state)))
		}
		out.WriteString(wsl2Report)
		return finishSetupReport(out, append(append(prereqSteps, setupStepList(appStep, keyStep, labelStep, agentsStep,
			templateStep, labelStateStep, configStep, providerStep, ocConfigStep, appStageStep, unitsStep, sandboxStep,
			gvisorStep, migrationSteps)...), wsl2Steps...), "")
	}
	if opts.NoInstall {
		fmt.Fprintln(out, dressSetupLine("units: skipped (--no-install)", setupRole(setupSkipped)))
		sandboxReport, sandboxStep := sandboxSetupPreflight(e, false)
		out.WriteString(sandboxReport)
		gvisorLines, gvisorStep := gvisorSetupStage(e, false)
		for _, line := range gvisorLines {
			fmt.Fprintln(out, dressSetupLine(line, setupRole(gvisorStep.state)))
		}
		out.WriteString(wsl2Report)
		steps := append(append(prereqSteps, setupStepList(appStep, keyStep, labelStep, agentsStep,
			templateStep, labelStateStep, configStep, providerStep, ocConfigStep, appStageStep,
			setupStep{"units", setupSkipped, ""}, sandboxStep, gvisorStep, migrationSteps)...),
			wsl2Steps...)
		// #1260: a pass whose seeders wrote repo files ends in the
		// consent gate — ship on a yes, the hand block on anything
		// else; a pass with nothing seeded finishes exactly as
		// before.
		return shipOrFinish(e, out, root, repo, sp,
			[]setupStep{agentsStep, templateStep, configStep}, steps,
			"add the drainer later with: factory install\n")
	}
	// The write-mode units row is decided before Install touches
	// anything (#746): the artifacts already in UnitDir are a
	// re-install in place, a fresh render is created.
	unitsStep := unitsReportStep(e)
	sp.Stop()
	installOut, installHint, err := Install(e)
	if err != nil {
		return "", "", err
	}
	out.WriteString(installOut)
	sandboxReport, sandboxStep := sandboxSetupPreflight(e, false)
	out.WriteString(sandboxReport)
	gvisorLines, gvisorStep := gvisorSetupStage(e, false)
	for _, line := range gvisorLines {
		fmt.Fprintln(out, dressSetupLine(line, setupRole(gvisorStep.state)))
	}
	out.WriteString(wsl2Report)
	steps := append(append(prereqSteps, setupStepList(appStep, keyStep, labelStep, agentsStep,
		templateStep, labelStateStep, configStep, providerStep, ocConfigStep, appStageStep, unitsStep, sandboxStep,
		gvisorStep, migrationSteps)...),
		wsl2Steps...)
	// #1260: the same consent gate closes the full write pass — the
	// install hint rides along untouched, ship trouble reports in the
	// tail, never in the pass's own error.
	return shipOrFinish(e, out, root, repo, sp,
		[]setupStep{agentsStep, templateStep, configStep}, steps, installHint)
}

// setupStepList collects a pass's report rows in the order their detail
// lines print — the app and key preflight findings, then labels,
// agents, template, label-state (#908: the drainer-side reconciler
// surface, no per-repo rows), the #909 migration rows (only when the
// checkout carries once-seeded label-state files), config, provider,
// the #933 opencode config-home stage, the #880 github-app stage, units,
// sandbox and the #935 gvisor stage (the second sandbox-runtime stage,
// directly after its sibling). The #803 WSL2
// environment rows (wsl2, paths, clock) print when the host is WSL2;
// the caller appends them after sandbox so the list keeps tracking the
// detail lines' print order. The #936 prereq rows (git, docker) lead
// any report that carries them — their detail line leads the pass —
// so every caller prepends the stage's steps: --check always
// (read-only verified rows included), a full pass only when the stage
// surfaced them (a missing binary, or a down daemon as an action
// item); with healthy prereqs a full pass neither prints the line nor
// adds the rows.
func setupStepList(app, key, labels, agents, template, labelState, config, provider, opencode, githubApp, units, sandbox, gvisor setupStep, migration []setupStep) []setupStep {
	list := []setupStep{app, key, labels, agents, template, labelState}
	return append(append(list, migration...), config, provider, opencode, githubApp, units, sandbox, gvisor)
}

// sandboxSetupPreflight runs the #646 sandbox preflight inside setup's
// pass (#745): with a sandbox mode configured for the repo — the process
// env QUEUE_SANDBOX or the mode the install just rendered into the
// drainer env file (the #699 gvisor adoption included) — the exact
// report `factory sandbox check` prints lands in the setup output, per
// item, so a host that cannot drain surfaces at setup time instead of at
// the first aborted drain pass. The report is embedded verbatim — states
// and fixes come straight from the shared check core, so any refinement
// of the non-image checks carries over without a change here. One
// difference the caller selects: a write-mode pass still lets the image
// checks pull a missing tag host-side (#723), while --check reports the
// would-be pull instead — the docker image store is state a verification
// pass must not write (#746 review). With no sandbox configured the step
// reports skipped. It is report-only: nothing it checks is changed and
// failed items do not fail setup — the drain pass stays the gate that
// aborts claiming on this same check. The return pairs the report with
// its consolidated-report row (#746): skipped with no sandbox
// configured, action required on a failed check, ✓ otherwise.
func sandboxSetupPreflight(e *Env, check bool) (string, setupStep) {
	k := ResolveSandboxKnobs(e)
	if k.Sandbox == "" {
		return "sandbox: skipped (no sandbox configured)\n", setupStep{"sandbox", setupSkipped, ""}
	}
	report, err := SandboxCheckFn(e, false, !check)
	if err != nil {
		// The failure text is "sandbox preflight failed: N of M checks
		// failed"; the row's fix points at the per-item fixes the
		// report above already printed.
		msg := strings.TrimPrefix(err.Error(), "sandbox preflight failed: ")
		return report, setupStep{"sandbox", setupActionRequired, msg + " — fixes in the sandbox report above"}
	}
	return report, setupStep{"sandbox", setupVerified, ""}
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

// #803 — the WSL2 environment preflight on a Windows host. A WSL2
// distro is a full Linux userland, but three setup-relevant facts hold
// only there: the drainer's per-repo systemd units need the distro to
// run systemd (opt-in via /etc/wsl.conf), a checkout or state root the
// user put under /mnt/ sits on a Windows drive mount that loses the
// 9P-performant I/O, the permission bits and inotify the queue's file
// watching relies on, and a distro clock that drifts outside GitHub's
// token-window makes token minting reject the GitHub App JWT's iat/exp.
// Every check below is gated on the host actually being WSL2: a native
// Linux or macOS pass prints none of it and gains no report rows, and
// all of it is report-only — nothing is written or mutated, findings
// land as action-required rows and setup exits 2 with the report, per
// the #746 report contract.
const (
	wslOsreleasePath = "/proc/sys/kernel/osrelease"
	wslVersionPath   = "/proc/version"
	// systemdRuns reads this marker directory: it exists exactly while
	// the distro's init is systemd — pid 1 on a systemd boot populates
	// it during early boot and keeps it through runtime.
	systemdRunDir = "/run/systemd/system"
	// The live clock check pings GitHub's API endpoint and reads the
	// response's Date header — one HEAD, no auth, no body, stdlib only.
	clockCheckURL     = "https://api.github.com"
	clockCheckTimeout = 5 * time.Second
	// GitHub rejects App tokens whose iat/exp sit outside a window
	// measured from API server time; skew inside this tolerance cannot
	// trip that window (git fetches alone tolerate more).
	clockTolerance = 2 * time.Minute
	// #804: the keepalive Task Scheduler entry has a fixed name — the
	// name is the whole verification surface (a read-only schtasks
	// /query on it is the only thing setup can verify), so a hold
	// registered under any other name stays unverified forever.
	wsl2KeepaliveTask    = "FactoryWSL2Keepalive"
	wsl2KeepaliveTimeout = 5 * time.Second
)

// wsl2SetupPreflight runs the #803 WSL2 environment checks plus the
// #804 keepalive verification. The detection is best-effort: /proc's
// two identity files name a WSL kernel in their release strings, and
// both are absent or silent on a native boot, which reads as
// not-WSL2. On a WSL2 host the return is the detail lines plus their
// four consolidated rows (wsl2, paths, clock, keepalive); on any other
// host ("", nil) — the caller's report and step list are left
// untouched.
func wsl2SetupPreflight(e *Env) (string, []setupStep) {
	osrel, version := ReadWSL2Meta()
	if !IsWSL2Meta(osrel, version) {
		return "", nil
	}
	client := &http.Client{Timeout: clockCheckTimeout}
	return wsl2SetupPreflightFor(e, osrel, version, os.Getenv("WSL_DISTRO_NAME"), systemdRunning(), fetchClockSkew(client, clockCheckURL, time.Now()), wsl2KeepaliveProbe())
}

// wsl2KeepaliveProbe asks Windows, read-only through the drive mounts
// and interop, whether the keepalive Task Scheduler entry already
// exists: schtasks.exe /query on the fixed name is a lookup, never a
// create — #804 keeps Windows-side registration manual. The probe
// maps to the row states: the entry present → verified; schtasks
// running but holding no such name → missing (setup names the manual
// action); anything the probe cannot answer through — no Windows root
// found, interop refusing the exec, a hang past the timeout → nil,
// unverifiable, and the manual action stays printed anyway (the
// report is loud by construction, #746). The exact not-found answer
// (exit status, wording) is one of the #804 verify-on-real-hardware
// mechanics; classifying "schtasks answered nonzero" as missing is
// the code's best-effort reading until real hardware says otherwise.
func wsl2KeepaliveProbe() *bool {
	tool := wsl2FindWindowsTool("schtasks.exe")
	if tool == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), wsl2KeepaliveTimeout)
	defer cancel()
	// Output, not CombinedOutput: the classification reads stdout
	// only; schtasks' own stderr rides the ExitError and never
	// leaks into the report.
	out, err := exec.CommandContext(ctx, tool, "/query", "/tn", wsl2KeepaliveTask).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			// Interop refused to run the host binary (unregistered,
			// wrong format): the probe cannot answer either way.
			return nil
		}
		missing := false
		return &missing
	}
	found := strings.Contains(strings.ToLower(string(out)), strings.ToLower(wsl2KeepaliveTask))
	return &found
}

// wsl2FindWindowsTool locates a Windows host tool through the drive
// mounts — System32 under /mnt/<drive>/Windows — so a query runs the
// host's own binary and nothing new ships inside the distro.
// Best-effort: an unmounted, differently-arranged or case-shifted
// host reads as absent, which leaves the keepalive row unverifiable
// (the fix text below carries the manual action either way).
func wsl2FindWindowsTool(name string) string {
	matches, err := filepath.Glob(filepath.Join("/mnt", "*", "Windows", "System32", name))
	if err != nil || len(matches) == 0 {
		return ""
	}
	return matches[0]
}

// wsl2KeepaliveSnippet renders the recipe's schtasks line with the
// distro name the host exposes — or the <DISTRO> placeholder when it
// does not — so the printed snippet pastes into Windows as-is on a
// known distro and instructs plainly on an unknown one.
func wsl2KeepaliveSnippet(distro string) string {
	if distro == "" {
		distro = "<DISTRO>"
	}
	hold := "sleep infinity"
	return fmt.Sprintf("schtasks /create /tn %q /sc onlogon /tr \"wsl.exe -d %s -- %s\"", wsl2KeepaliveTask, distro, hold)
}

// wsl2SetupPreflightFor is the WSL2 preflight's testable form: the
// host's identity files, the systemd marker, the live clock result,
// the distro name and the keepalive probe are passed in, so a fixture
// host needs no /proc, network or Windows root.
func wsl2SetupPreflightFor(e *Env, osrel, version, distro string, systemd bool, skew *time.Duration, keepalive *bool) (string, []setupStep) {
	var b strings.Builder
	fmt.Fprintf(&b, "wsl2: WSL2 detected (osrelease %s)\n", osrel)
	if systemd {
		b.WriteString("wsl2: systemd is running — the per-repo systemd units can start\n")
	} else {
		b.WriteString("wsl2: systemd is not running — the drainer's per-repo systemd units need it\n")
		b.WriteString("wsl2: enable systemd: append to /etc/wsl.conf:\n")
		b.WriteString("wsl2:   [boot]\n")
		b.WriteString("wsl2:   systemd=true\n")
		b.WriteString("wsl2: then exit the distro, run `wsl --shutdown` from Windows, and restart the distro\n")
	}
	under := wsl2PathFindings(e)
	for _, p := range under {
		b.WriteString("paths: " + p + " lives under /mnt/ — 9P file I/O is slow, permission bits and inotify do not survive; move it into the distro's own filesystem\n")
	}
	if len(under) == 0 {
		b.WriteString("paths: nothing lives under /mnt/ — OK\n")
	}
	b.WriteString("clock: token minting rejects a skewed clock (the GitHub App JWT's iat/exp must track GitHub)\n")
	b.WriteString("clock: resync the distro clock with `hwclock -s` (root) or by restarting the distro\n")
	switch {
	case skew == nil:
		b.WriteString("clock: live check: skipped (unreachable)\n")
	case skew.Abs() <= clockTolerance:
		fmt.Fprintf(&b, "clock: live check: local clock matches %s (skew %s) — OK\n", clockCheckURL, skew.Abs())
	default:
		fmt.Fprintf(&b, "clock: live check: local clock is %s off %s — resync with `hwclock -s` (root) or restart the distro\n", skew.Abs(), clockCheckURL)
	}
	// #804: the drain dies where the distro dies — the WSL2 VM stops
	// when the last Linux session closes (and after its idle timeout),
	// taking the drain timer with it. The fix is a Windows-side manual
	// action, printed here in exact snippet form, and the only lift to
	// verified is the schtasks probe answering that the entry exists.
	// A nil probe (unverifiable) and a missing entry both print the
	// snippet — never silently green.
	b.WriteString("keepalive: the WSL2 VM stops when the last Linux session closes (and when idle) — the drain timer dies with it\n")
	switch {
	case keepalive == nil:
		b.WriteString("keepalive: schtasks.exe query unreachable through interop — cannot verify the Task Scheduler entry\n")
		b.WriteString("keepalive: hold the distro alive from Windows: a Task Scheduler entry that starts it at logon\n")
	case *keepalive:
		fmt.Fprintf(&b, "keepalive: Task Scheduler entry %q found via schtasks.exe query — verified\n", wsl2KeepaliveTask)
	default:
		b.WriteString("keepalive: schtasks.exe query found no Task Scheduler entry — missing\n")
		b.WriteString("keepalive: hold the distro alive from Windows: a Task Scheduler entry that starts it at logon\n")
	}
	if keepalive == nil || !*keepalive {
		fmt.Fprintf(&b, "keepalive:   %s\n", wsl2KeepaliveSnippet(distro))
	}
	report := b.String()
	// #976: the parse above ran on the plain bytes — the lines are
	// wsl2ReportSteps' single source of truth — so the color lands
	// only now, riding each line's leading tag matched to the row of
	// the same name. Tag-only: prose, commands, paths and the indented
	// snippet stay plain and greppable.
	steps := wsl2ReportSteps(report)
	roles := make(map[string]func(string) string, len(steps))
	for _, st := range steps {
		roles[st.name] = setupRole(st.state)
	}
	var dressed strings.Builder
	for line := range strings.SplitSeq(report, "\n") {
		if tag, rest, found := strings.Cut(line, ": "); found {
			if dress, ok := roles[tag]; ok {
				// As in dressSetupLine: the cut eats the ": " whole,
				// the space is re-appended outside the frame.
				dressed.WriteString(dress(tag+":") + " " + rest + "\n")
				continue
			}
		}
		dressed.WriteString(line + "\n")
	}
	return dressed.String(), steps
}

// wsl2ReportSteps derives the preflight's four consolidated rows from
// the detail lines above them — the lines stay the single source of
// truth, so a wording change reflows into the rows instead of
// drifting. Rows carry fix text only where theirs is action-required:
// on a clean step the fix slot stays empty (a ✓ or skipped row is no
// work order). The keepalive row appears only when the report names
// the keepalive at all (the snippet line doubles as the row's fix,
// distro substitution included); a hand-built report without those
// lines gains no row.
func wsl2ReportSteps(report string) []setupStep {
	var (
		systemdMissing, systemdUp     bool
		clockOK, clockSkip, clockSeen bool
		keepaliveOK, keepaliveNo      bool
		keepaliveSnippet              string
		under                         []string
	)
	for line := range strings.SplitSeq(report, "\n") {
		switch {
		case strings.Contains(line, "systemd is not running"):
			systemdMissing = true
		case strings.Contains(line, "systemd is running"):
			systemdUp = true
		}
		if rest, ok := strings.CutPrefix(line, "paths: "); ok {
			// The finding phrase — the path plus the mount-drawn cost —
			// keys the row: the nothing-under-/mnt/ OK line shares the
			// prefix and must not parse as a finding.
			if p, _, found := strings.Cut(rest, " lives under /mnt/ — 9P file I/O"); found {
				under = append(under, p)
			}
		}
		if rest, ok := strings.CutPrefix(line, "clock: live check: "); ok {
			clockSeen = true
			switch {
			case strings.Contains(rest, "— OK"):
				clockOK = true
			case strings.Contains(rest, "skipped"):
				clockSkip = true
			}
		}
		if rest, ok := strings.CutPrefix(line, "keepalive: "); ok {
			switch {
			case strings.Contains(rest, "found via schtasks.exe query"):
				keepaliveOK = true
			case strings.Contains(rest, "unreachable through interop"):
				// unverifiable: the manual action stands
				keepaliveNo = true
			case strings.Contains(rest, "found no Task Scheduler entry"):
				keepaliveNo = true
			}
		}
		// The indented snippet line carries the distro-substituted
		// command; the row's fix reuses it so the manual action in the
		// remaining-manual-actions block never drifts from what the
		// pass printed above it.
		if keepaliveSnippet == "" {
			if rest, ok := strings.CutPrefix(line, "keepalive:   "); ok {
				keepaliveSnippet = strings.TrimSpace(rest)
			}
		}
	}
	wsl2 := setupStep{name: "wsl2", state: setupVerified}
	if systemdMissing {
		wsl2.state = setupActionRequired
		wsl2.fix = "enable systemd: [boot] systemd=true in /etc/wsl.conf, then wsl --shutdown from Windows and restart the distro"
	} else if systemdUp {
		wsl2.state = setupVerified
	}
	paths := setupStep{name: "paths", state: setupVerified}
	if len(under) > 0 {
		paths.state = setupActionRequired
		paths.fix = strings.Join(under, ", ") + " out of /mnt/ into the distro's own filesystem"
	}
	clock := setupStep{name: "clock", state: setupSkipped}
	switch {
	case !clockSeen:
	case clockOK:
		clock.state = setupVerified
	case clockSkip:
		clock.state = setupSkipped
	default:
		clock.state = setupActionRequired
		clock.fix = "resync with hwclock -s (root) or restart the distro"
	}
	steps := []setupStep{wsl2, paths, clock}
	if keepaliveOK || keepaliveNo || keepaliveSnippet != "" {
		keepalive := setupStep{name: "keepalive", state: setupActionRequired, fix: keepaliveSnippet + " (Windows, docs/wsl2.md)"}
		if keepaliveOK {
			keepalive.state = setupVerified
			keepalive.fix = ""
		}
		steps = append(steps, keepalive)
	}
	return steps
}

// ReadWSL2Meta reads the two /proc files a WSL kernel names itself in,
// best-effort: unreadable or missing reads stay empty and leave the
// not-WSL2 verdict to whatever metadata did land.
func ReadWSL2Meta() (osrel, version string) {
	if data, err := os.ReadFile(wslOsreleasePath); err == nil {
		osrel = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile(wslVersionPath); err == nil {
		version = strings.TrimSpace(string(data))
	}
	return osrel, version
}

// IsWSL2Meta reports whether kernel metadata names a WSL host — the
// release strings carry "microsoft" or "WSL" on WSL1 and WSL2 alike,
// case-insensitively, and neither marker occurs on a native kernel.
func IsWSL2Meta(meta ...string) bool {
	low := strings.ToLower(strings.Join(meta, "\n"))
	return strings.Contains(low, "microsoft") || strings.Contains(low, "wsl")
}

// systemdRunning reports whether the distro's init is systemd — the
// /run/systemd/system marker directory exists exactly while systemd is
// pid 1 and keeps the user manager the drainer's units run under.
func systemdRunning() bool {
	info, err := os.Stat(systemdRunDir)
	return err == nil && info.IsDir()
}

// wsl2PathFindings returns the env's filesystem anchors that sit under
// a /mnt/ drive mount, first-seen order, checkout included: the repo
// checkout plus the state root, worktree dir and log dir. Empty values
// are skipped and repeated anchors dedup — e.Root and the state
// base often coincide.
func wsl2PathFindings(e *Env) []string {
	var found []string
	seen := map[string]bool{}
	for _, p := range []string{absRepoRoot(e), e.Root, e.WorktreeDir, e.LogDir} {
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if !underMnt(p) || seen[p] {
			continue
		}
		seen[p] = true
		found = append(found, p)
	}
	return found
}

// underMnt reports whether p is /mnt itself or lives below it — the
// drive mount root and its children are all 9P-mounted Windows space.
// Only exact-prefix matches count: /mnt2 is a native directory.
func underMnt(p string) bool {
	p = filepath.Clean(p)
	return p == "/mnt" || strings.HasPrefix(p, "/mnt/")
}

// fetchClockSkew reads GitHub's API endpoint and returns the skew
// between the response's Date header and local now — nil when the
// request or the header parse fails. The failure is deliberate in the
// type: a skipped live check keeps the pass report-only instead of
// turning network trouble into a setup action.
func fetchClockSkew(client *http.Client, url string, now time.Time) *time.Duration {
	resp, err := client.Head(url)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	return skewFromDateHeader(resp.Header.Get("Date"), now)
}

// skewFromDateHeader parses an HTTP Date header (RFC 7231, GMT, what
// http.ParseTime reads) and returns the server-vs-local skew.
func skewFromDateHeader(header string, now time.Time) *time.Duration {
	if header == "" {
		return nil
	}
	server, err := http.ParseTime(header)
	if err != nil {
		return nil
	}
	d := server.Sub(now)
	return &d
}

// appInstallationLine proves the App can act on the repo by minting a
// repo-scoped installation token (gh-app-token token --repo, #779):
// one mint walks the whole credential chain — the App key signs the
// identity JWT, the JWT (the auth type GET /repos/{owner}/{repo}/installation
// actually requires) resolves the installation, the grant covers the
// repo, and the helper's final check verifies the minted token against
// the repo itself. Asking that endpoint through the helper's gh mode —
// the old check — authenticated with an installation token, which the
// endpoint rejects, so a working installation reported 401 "unknown".
// Findings: mint success is "installed"; the helper's "App is not
// installed for" and "token cannot reach" dies are the not-installed
// action (its fix is the installation URL); any other failure
// (unreadable key, unset App ID, network) stays in the
// could-not-verify class, report-only per #746. The minted token is the
// proof, not a result: it is dropped immediately — never logged,
// printed, or stored.
func appInstallationLine(e *Env, repo string) string {
	// A limiter record that already holds answers the quota question
	// before the probe mints (#1259): the mint is the API spend, and
	// the hold says the refusal is already known (#1218) — render the
	// rate-limited line from the record untouched. Retries under the
	// hold spend no quota; the record clears at the first successful
	// mint after the reset.
	if hold, note := config.LimiterHoldNote(e); hold {
		return fmt.Sprintf("app: %s is rate limited (installation quota exhausted) — %s",
			repo, appRateLimitAction(strings.TrimPrefix(note, "quota resets at "), time.Now()))
	}
	args := []string{"token", "--repo", repo}
	// The ambient env never re-reads the conf the manual pass recorded:
	// when GITHUB_APP_ID is unset (the e2e leg masks the prod pair)
	// pin the conf's id so a helper predating the GITHUB_APP_CONF ring
	// still signs with the recorded pair — env wins when it is set,
	// matching the helper's own precedence, and no id -> no pin, so
	// the unset-id die stays truthful ("no --app-id given").
	if os.Getenv("GITHUB_APP_ID") == "" {
		if id := appConfID(config.AppConfPath()); id != "" {
			args = append(args, "--app-id", id)
		}
	}
	_, err := appProbeMint(e, args...)
	if err != nil {
		// withStderr appends the helper's die text (the classification
		// keys on those messages — a bare "exit status 1" is useless);
		// the built-in leg's error is already the flattened die text
		// and passes through unchanged.
		msg := strings.ReplaceAll(config.WithStderr(err).Error(), "\n", " ")
		if reset, limited := config.AppRateLimited(msg); limited {
			return fmt.Sprintf("app: %s is rate limited (installation quota exhausted) — %s", repo, appRateLimitAction(reset, time.Now()))
		}
		if strings.Contains(msg, "App is not installed for") || strings.Contains(msg, "token cannot reach") {
			return fmt.Sprintf("app: not installed on %s — open %s and install the App for this repo", repo, appInstallURL(e))
		}
		return fmt.Sprintf("app: installation unknown for %s (%s)", repo, msg)
	}
	return fmt.Sprintf("app: installed on %s (installation token minted)", repo)
}

// appRateLimitAction is the fix text the rate-limit folds append: the
// reset window stamped absolutely with a relative delta computed from
// the render-time clock (#1259) — past reads apart from future at a
// glance — or the bare wait instruction when no stamp is known. The
// action is waiting, never an installation, and nothing here asks for
// a re-run: the limiter drops the hold itself.
func appRateLimitAction(reset string, now time.Time) string {
	if reset == "" {
		return "wait for the reset window"
	}
	until, ok := config.ParseRateReset(reset)
	if !ok {
		return "wait for the " + reset + " window"
	}
	if !until.After(now) {
		return fmt.Sprintf("quota resets at %s (window passed; the next mint re-probes)", reset)
	}
	return fmt.Sprintf("quota resets at %s (%s)", reset, rateResetDelta(until.Sub(now)))
}

// rateResetDelta renders a wait as a coarse relative delta: minutes
// up to an hour and a half, hours up to two days, days beyond — each
// integer-ceil, so the reader never sees "~0 min" and a sub-minute
// wait floors to "in ~1 min". The tilde keeps the coarseness honest;
// the absolute stamp rides beside it (#1259).
func rateResetDelta(d time.Duration) string {
	const min = time.Minute
	switch {
	case d < 90*min:
		return fmt.Sprintf("in ~%d min", (d+min-1)/min)
	case d < 48*time.Hour:
		return fmt.Sprintf("in ~%d h", (d+time.Hour-1)/time.Hour)
	default:
		return fmt.Sprintf("in ~%d d", (d+24*time.Hour-1)/(24*time.Hour))
	}
}

// appInstallURL names the App's installation page from the configured
// bot login (QUEUE_BOT_USER, config.DefaultBotUser): stripping the bot
// suffix gives the app slug, so the URL follows from configuration —
// never a guessed address.
func appInstallURL(e *Env) string {
	slug := strings.TrimSuffix(e.BotUser, "[bot]")
	if slug == "" {
		slug = strings.TrimSuffix(config.DefaultBotUser, "[bot]")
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
	return filepath.Join(config.Home(), ".config", "openhands", "github-app.pem")
}

// missingQueueLabels lists the repo's labels once and returns the
// queue labels absent from it — the discovery half of the label step,
// shared by the creating pass and the read-only --check (#746).
func missingQueueLabels(e *Env, repo string) ([]string, error) {
	listed, err := GhAppFn(e, "label", "list", "--repo", repo, "--json", "name", "--limit", "1000")
	if err != nil {
		return nil, fmt.Errorf("gh label list failed for %s — %w", repo, err)
	}
	var rows []struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal([]byte(listed), &rows); err != nil {
		return nil, fmt.Errorf("gh label list returned unexpected output — %v", err)
	}
	existing := map[string]bool{}
	for _, row := range rows {
		existing[row.Name] = true
	}
	var missing []string
	for _, label := range setupLabels {
		if !existing[label.name] {
			missing = append(missing, label.name)
		}
	}
	return missing, nil
}

// createMissingLabels creates the queue labels missing from the repo,
// mirroring .github/labels.yml — or, with check (#746), reports which
// ones a full pass would create without creating anything.
func createMissingLabels(e *Env, repo string, check bool) (string, error) {
	missing, err := missingQueueLabels(e, repo)
	if err != nil {
		// A mint the helper refuses (#881) is already the preflight's
		// finding above (#779): degrade this step to the report-only
		// could-not-verify row and let the pass finish — #742's
		// report-only precedent, which never aborts on an unverifiable
		// answer. gh-level list failures stay fatal.
		var mint *config.GhMintError
		if errors.As(err, &mint) {
			return fmt.Sprintf("labels: could not verify — %v", err), nil
		}
		return "", err
	}
	if len(missing) == 0 {
		return fmt.Sprintf("labels: all %d already present", len(setupLabels)), nil
	}
	if check {
		return "labels: absent " + strings.Join(missing, ", ") +
			" — factory setup would create them (--check)", nil
	}
	missingSet := map[string]bool{}
	for _, name := range missing {
		missingSet[name] = true
	}
	var created []string
	for _, label := range setupLabels {
		if !missingSet[label.name] {
			continue
		}
		if _, err := GhAppCombinedFn(e, "label", "create", label.name, "--repo", repo,
			"--color", label.color, "--description", label.description); err != nil {
			return "", fmt.Errorf("gh label create %s failed — %v", label.name, err)
		}
		created = append(created, label.name)
	}
	if len(created) == len(setupLabels) {
		return "labels: created " + strings.Join(created, ", "), nil
	}
	present := make([]string, 0, len(setupLabels)-len(created))
	for _, label := range setupLabels {
		if !missingSet[label.name] {
			present = append(present, label.name)
		}
	}
	return fmt.Sprintf("labels: created %s (already present: %s)",
		strings.Join(created, ", "), strings.Join(present, ", ")), nil
}

// seedToolingBoundary appends the `## Tooling boundary` section to
// AGENTS.md, creating the file when the repo has none. It never
// modifies an existing section, and always separates the appended
// heading from the previous content with exactly one blank line.
// With check (#746) it only verifies — the absent line names what a
// full pass would add.
func seedToolingBoundary(root, tooling string, check bool) (string, error) {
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
	if check {
		return "agents: absent — factory setup would add the tooling boundary to AGENTS.md (--check)", nil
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
	// A pre-existing AGENTS.md gains a section; a missing one is
	// created whole.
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
// clobbered. With check (#746) it only verifies — the absent line
// names what a full pass would create.
func seedAgentTaskTemplate(root string, check bool) (string, error) {
	path := filepath.Join(root, ".github", "ISSUE_TEMPLATE", "agent-task.md")
	if _, err := os.Stat(path); err == nil {
		return "template: already present (.github/ISSUE_TEMPLATE/agent-task.md)", nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if check {
		return "template: absent — factory setup would create .github/ISSUE_TEMPLATE/agent-task.md (--check)", nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, agentTaskTemplate, 0o644); err != nil {
		return "", err
	}
	return "template: created .github/ISSUE_TEMPLATE/agent-task.md", nil
}
