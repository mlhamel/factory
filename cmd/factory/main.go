package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/banner"
	"github.com/mlhamel/factory/internal/changelog"
	"github.com/mlhamel/factory/internal/ghapp"
	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
	"github.com/mlhamel/factory/internal/triage"
)

// topHelp renders the top-level help (issue #697): the usage synopsis,
// the one-line description, the verbs grouped into the day's reading
// (daily), the operator interventions (manual) and the lifecycle and
// digest work (admin), and two pointers — ten lines, one screen, no
// prose wall. The per-verb synopsis lines this used to carry live in
// the per-command help behind the `<cmd> --help` pointer. On the zero
// palette every span helper is a pass-through, so topUsage below is
// the plain-bytes contract; on a TTY the group labels and command
// names wear Heading (Or 220), the flags and pointer lines Dim (Fer
// 240), and the usage and description lines stay plain.
func topHelp(p theme.Palette) string {
	group := func(label string, cmds ...string) string {
		line := theme.Heading(p, label+":") + strings.Repeat(" ", 7-len(label)) + " "
		for i, cmd := range cmds {
			if i > 0 {
				line += " "
			}
			line += theme.Heading(p, cmd)
		}
		return line
	}
	try := theme.Dim(p, "try 'factory <command> --help' for usage, arguments, env and an example")
	docs := theme.Dim(p, "docs: docs/queue-drainer.md — the drainer, the responder, the triage digest")
	return "usage: factory {setup|triage|changelog} " + theme.Dim(p, "[-h|--help]") + "\n" +
		"\n" +
		"the press: filed agent-ready issues in, reviewed pull requests out.\n" +
		"\n" +
		group("daily", "status", "list", "logs", "show") + "\n" +
		group("manual", "run", "review", "resume", "ready", "respond", "sandbox", "egress", "rollup", "stats", "gatecheck") + "\n" +
		group("admin", "setup", "install", "uninstall", "clean", "config", "spawn", "triage", "changelog", "zombies") + "\n" +
		"\n" +
		try + "\n" +
		docs + "\n"
}

// topUsage is the plain-bytes form of the top-level help: what an
// unknown verb prints on stderr and what `factory -h` prints to a
// pipe — byte-identical to topHelp's zero-palette output.
var topUsage = topHelp(theme.Palette{})

func dieStderr(err error) string {
	p := theme.For(os.Stderr)
	lines := strings.Split(err.Error(), "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "usage: ") {
			continue
		}
		lines[i] = theme.Alarm(p, l)
	}
	return "queue: " + strings.Join(lines, "\n") + "\n"
}

var follow = func(line, file string, raw bool) int {
	os.Stdout.WriteString(line)
	return queue.FollowOut(os.Stdout, os.Stderr, file, raw)
}

var watchRun = func(spec queue.WatchSpec) (string, string, int) {
	code, err := queue.Watch(spec)
	if err != nil {
		return "", dieStderr(err), 1
	}
	return "", "", code
}

// watchDial installs the brass manometer as the spec's dial face when
// the HUD palette is on; the zero palette (colors off — pipe,
// NO_COLOR) gets no dial, so watched output stays byte-identical when
// not drawn to a live screen.
func watchDial(spec queue.WatchSpec, hud theme.Palette) queue.WatchSpec {
	if hud.Reset == "" {
		return spec
	}
	spec.DialFace = dialFace(hud)
	return spec
}

// dialFace builds the gauge face: a one-line brass manometer whose
// needle sweeps left to right and back — ping-pong over the raw step
// watch passes in — along an iron track studded with brass rivets.
func dialFace(p theme.Palette) func(int) string {
	const ticks = 16
	return func(step int) string {
		pos := step % (2*ticks - 2)
		if pos > ticks-1 {
			pos = 2*ticks - 2 - pos
		}
		track := p.Fer
		for i := 0; i < ticks; i++ {
			switch {
			case i == pos:
				track += p.Or + "◆" + p.Fer
			case i%4 == 0 && i != 0 && i != ticks-1:
				track += p.Laiton + "╸" + p.Fer
			default:
				track += "─"
			}
		}
		return p.Laiton + "⟨" + track + p.Laiton + "⟩" + p.Reset
	}
}

var showSign = banner.Sign

var foldRun = func() (changelog.Result, error) {
	return changelog.Fold(changelog.ExecGit{}, changelog.ExecPrettier{})
}

var pendingRun = func() (changelog.Result, error) {
	return changelog.Pending(changelog.ExecGit{})
}

var listRun = func() (changelog.Result, error) {
	return changelog.Since(changelog.ExecGit{})
}

func runSetup(e *queue.Env, args []string) (string, string, int) {
	opts := queue.SetupOptions{}
	check := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-h" || a == "--help" {
			return queue.ColorHelp(e.HUD, "setup"), "", 0
		}
		if a == "--check" {
			check = true
			continue
		}
		if a == "--no-install" {
			opts.NoInstall = true
			continue
		}
		if a == "--verbose" || a == "-v" {
			e.Verbose = true
			e.TraceOut = os.Stderr
			continue
		}
		if a == "--tooling-repo" {
			if i+1 >= len(args) {
				return "", dieStderr(queue.ArgError("setup", "setup: --tooling-repo requires a value")), 1
			}
			opts.ToolingRepo = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--tooling-repo="); ok {
			opts.ToolingRepo = v
			continue
		}
		// #858: --provider/--model pre-answer setup's prompts — a
		// supplied value skips its prompt in a TTY run and is the only
		// answer in a non-interactive one. The key deliberately rides no
		// flag: a secret on a command line leaks into shell history.
		if a == "--provider" {
			if i+1 >= len(args) {
				return "", dieStderr(queue.ArgError("setup", "setup: --provider requires a value")), 1
			}
			opts.Provider = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--provider="); ok {
			opts.Provider = v
			continue
		}
		if a == "--model" {
			if i+1 >= len(args) {
				return "", dieStderr(queue.ArgError("setup", "setup: --model requires a value")), 1
			}
			opts.Model = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--model="); ok {
			opts.Model = v
			continue
		}
		return "", dieStderr(queue.ArgError("setup", fmt.Sprintf("setup: unknown argument %q", a))), 1
	}
	// --check verifies without installing, so an install skip flag next
	// to it is a contradiction, not a supported pair (#746).
	if check && opts.NoInstall {
		return "", dieStderr(queue.ArgError("setup", "setup: --check and --no-install are mutually exclusive")), 1
	}
	opts.Check = check
	if e.ConfigErr != nil {
		return "", dieStderr(e.ConfigErr), 1
	}
	out, hint, err := queue.Setup(e, opts)
	if err != nil {
		if errors.Is(err, queue.ErrSetupAction) {
			// #746: an action-required pass is not a failure — the
			// report on stdout is the product, exit 2 tells automation
			// there are manual steps left.
			return out, hint, 2
		}
		return "", dieStderr(err), 1
	}
	return out, hint, 0
}

func triageUsage(label string) string {
	return fmt.Sprintf("usage: %s {issues|install|<issue-number>} [--help]\n", label)
}

func runTriage(e *queue.Env, args []string, self string) (string, string, int) {
	label := self + " triage"
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	if verb == "-h" || verb == "--help" {
		return triageUsage(label), "", 0
	}
	issueN := 0
	if n, err := strconv.Atoi(verb); err == nil && n > 0 {
		issueN = n
	} else if verb != "issues" && verb != "install" {
		return "", triageUsage(label), 2
	}
	for _, a := range args[1:] {
		if a == "-h" || a == "--help" {
			return queue.ColorHelp(e.HUD, "triage"), "", 0
		}
	}
	flags, rest, err := parseTargetArgs(args[1:])
	if err != nil {
		return e.ContextLine() + "\n", dieStderr(queue.ArgError("triage", err.Error())), 1
	}
	if flags.repo != "" || flags.dir != "" {
		hud := e.HUD
		e = queue.WithTarget(flags.repo, flags.dir)
		e.HUD = hud
	}
	if e.ConfigErr != nil {
		return "", dieStderr(e.ConfigErr), 1
	}
	if flags.verbose {
		e.Verbose = true
		e.TraceOut = os.Stderr
	}
	tag := e.ContextLine() + "\n"
	live := e.Progress == nil
	if live {
		e.Progress = os.Stdout
	}
	fmt.Fprint(e.Progress, tag)
	var out string
	switch {
	case issueN > 0:
		out, err = triage.One(e, issueN, rest)
	case verb == "issues":
		out, err = triage.Issues(e, rest)
	default:
		out, err = triage.Install(e, rest)
	}
	if err != nil {
		return "", dieStderr(err), 1
	}
	if live {
		return "", "", 0
	}
	return tag + out, "", 0
}

func changelogUsage(label string) string {
	return fmt.Sprintf("usage: %s list|fold|aggregate|pending\n", label)
}

// runGhapp dispatches the GitHub App token helper (issue #889): the
// four opencode/bin/gh-app-token modes — jwt, token, credential, gh —
// ported into internal/ghapp. The queue env plays no part (minting
// reads the App config, not the queue), usage lines carry the invoked
// name like the changelog verb, and the package answers its own
// usage/help so the verb stays off help-cmds.txt.
func runGhapp(args []string, self string) (string, string, int) {
	return ghapp.Run(args, ghapp.Options{Prog: self + " ghapp"})
}

func runChangelog(e *queue.Env, args []string, self string) (string, string, int) {
	label := self + " changelog"
	verb := ""
	if len(args) > 0 {
		verb = args[0]
	}
	// With no verb the default is the read-only view of every change since
	// the last reachable release tag (issue #851).
	if verb == "-h" || verb == "--help" {
		return changelogUsage(label), "", 0
	}
	if verb != "" && verb != "list" && verb != "fold" && verb != "aggregate" && verb != "pending" {
		return "", changelogUsage(label) + theme.Alarm(e.HUD,
			"changelog: unknown subcommand: "+verb+" (try '"+label+" list')") + "\n", 2
	}
	if len(args) > 1 {
		return "", theme.Alarm(e.HUD, "changelog: "+verb+" takes no arguments") + "\n" + changelogUsage(label), 1
	}
	runner := listRun
	if verb == "fold" || verb == "aggregate" {
		runner = foldRun
	}
	if verb == "pending" {
		runner = pendingRun
	}
	res, err := runner()
	out := ""
	if res.Stdout != "" {
		out = "changelog: " + theme.Done(e.HUD, res.Stdout)
	}
	msg := ""
	for _, w := range res.Warnings {
		msg += "changelog: " + theme.Blocked(e.HUD, w) + "\n"
	}
	if err != nil {
		return out, msg + "changelog: " + theme.Alarm(e.HUD, err.Error()) + "\n", 1
	}
	return out, msg, 0
}

func runLogs(e *queue.Env, args []string, tag string) (string, string, int) {
	line, file, raw, err := queue.Logs(e, args)
	if err != nil {
		return tag, dieStderr(err), 1
	}
	if follow == nil {
		return tag + line, "", 0
	}
	return "", "", follow(tag+line, file, raw != "")
}

// runQueue dispatches the drainer verbs, reached from the top level
// (`factory status`, issue #698); the usage label renders the
// top-level form.
func runQueue(e *queue.Env, args []string, self string) (string, string, int) {
	label := self
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if cmd == "respond" && len(args) > 1 {
		switch args[1] {
		case "install", "restart", "status", "uninstall":
			cmd = "respond " + args[1]
			args = append([]string{cmd}, args[2:]...)
		}
	}
	if cmd == "sandbox" && len(args) > 1 && (args[1] == "prune" || args[1] == "check") {
		cmd = "sandbox " + args[1]
		args = append([]string{cmd}, args[2:]...)
	}
	if len(args) > 1 {
		if _, ok := queue.HelpRequested(cmd, args[1:]); ok {
			return queue.ColorHelp(e.HUD, cmd), "", 0
		}
	}
	rest := []string(nil)
	if len(args) > 1 {
		rest = args[1:]
	}
	// explicit scopes `stats` to one repo's cost log (--repo/--dir or
	// QUEUE_REPO; the default reads every repo; QUEUE_COST_FILE wins
	// inside the lens).
	explicit := strings.TrimSpace(os.Getenv("QUEUE_REPO")) != ""
	tag := ""
	if queue.Dispatched(cmd) {
		flags, stripped, err := parseTargetArgs(rest)
		if err != nil {
			return e.ContextLine() + "\n", dieStderr(queue.ArgError(cmd, err.Error())), 1
		}
		if flags.repo != "" || flags.dir != "" {
			e = queue.WithTarget(flags.repo, flags.dir)
			explicit = true
		}
		if flags.verbose {
			e.Verbose = true
			e.TraceOut = os.Stderr
		}
		rest = stripped
		tag = e.ContextLine() + "\n"
	}
	if e.ConfigErr != nil {
		return tag, dieStderr(e.ConfigErr), 1
	}
	switch cmd {
	case "status":
		return runReport(e, cmd, rest, tag)
	case "list":
		return runReport(e, cmd, rest, tag)
	case "show":
		return runReport(e, cmd, rest, tag)
	case "clean":
		out, err := queue.Clean(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "zombies":
		out, err := queue.Zombies(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "config":
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError("config", "config takes no arguments")), 1
		}
		out, err := queue.QueueConfig(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "rollup":
		out, err := queue.Rollup(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "gatecheck":
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError("gatecheck", "gatecheck takes no arguments")), 1
		}
		out, err := queue.GateCheck(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "egress":
		jsonOut := false
		for _, a := range rest {
			if a == "--json" {
				jsonOut = true
				continue
			}
			return tag, dieStderr(queue.ArgError("egress", fmt.Sprintf("egress: unknown argument %q", a))), 1
		}
		out, err := queue.EgressCheck(e, jsonOut)
		if err != nil {
			var verdictErr *queue.EgressVerdictError
			if !errors.As(err, &verdictErr) {
				return tag, dieStderr(err), 1
			}
			if jsonOut {
				// --json is machine-readable stdout: pure JSON, the
				// verdict rides the exit code, no stderr die (the
				// status --json precedent), no context tag before
				// the document.
				return out, "", verdictErr.Code
			}
			return tag + out, dieStderr(err), verdictErr.Code
		}
		if jsonOut {
			return out, "", 0
		}
		return tag + out, "", 0
	case "stats":
		return runStatsCmd(e, cmd, rest, tag, explicit)
	case "logs":
		return runLogs(e, rest, tag)
	case "install":
		out, hint, err := queue.Install(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, hint, 0
	case "uninstall":
		out, err := queue.Uninstall(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "run":
		if len(rest) > 0 {
			if err := queue.RunIssueArgError(rest); err != nil {
				return tag, dieStderr(err), 1
			}
		}
		live := e.Progress == nil
		if live {
			e.Progress = os.Stdout
		}
		fmt.Fprint(e.Progress, tag)
		var out string
		var err error
		if len(rest) > 0 {
			out, err = queue.RunTargeted(e, rest)
		} else {
			out, err = queue.Run(e)
		}
		if err != nil {
			return "", dieStderr(err), 1
		}
		if live {
			return "", "", 0
		}
		return out, "", 0
	case "spawn":
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError("spawn", "spawn takes no arguments")), 1
		}
		out, err := queue.Spawn(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "review":
		out, err := queue.Review(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "resume":
		out, err := queue.Resume(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "ready":
		out, err := queue.Ready(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "respond":
		live := e.Progress == nil
		if live {
			e.Progress = os.Stdout
		}
		fmt.Fprint(e.Progress, tag)
		out, err := queue.Respond(e, rest)
		if err != nil {
			return "", dieStderr(err), 1
		}
		if live {
			return "", "", 0
		}
		return out, "", 0
	case "respond install":
		out, hint, err := queue.RespondInstall(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, hint, 0
	case "respond restart":
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError("respond restart", "respond restart takes no arguments")), 1
		}
		out, _, err := queue.RespondRestart(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "respond status":
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError("respond status", "respond status takes no arguments")), 1
		}
		out, code := queue.RespondStatus(e)
		return tag + out, "", code
	case "respond uninstall":
		out, err := queue.RespondUninstall(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "sandbox prune":
		out, err := queue.PruneSandboxFences(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	case "sandbox check":
		live := false
		for _, a := range rest {
			if a == "--live" {
				live = true
				continue
			}
			return tag, dieStderr(queue.ArgError("sandbox check", fmt.Sprintf("sandbox check: unknown argument %q", a))), 1
		}
		out, err := queue.SandboxCheck(e, live)
		if err != nil {
			return tag + out, dieStderr(err), 1
		}
		return tag + out, "", 0
	default:
		return "", fmt.Sprintf("usage: %s {run|review|resume|ready|install|status|list|logs|show|uninstall|clean|config|rollup|stats|respond|sandbox|gatecheck|egress} [--help]\n", label), 2
	}
}

// targetFlags carries the --repo/--dir pointers and the --verbose
// switch: the GitHub slug, the checkout path and the verbosity
// override for QUEUE_REPO/QUEUE_REPO_DIR for one call. --verbose is
// stripped here (the parse-once point) so every dispatched verb —
// current and future — accepts it without its own arg loop knowing.
type targetFlags struct {
	repo    string
	dir     string
	verbose bool
}

// parseTargetArgs strips the --repo/--dir pointers and the --verbose
// switch (-v or --verbose) from the command line, taking
// `--flag value` or `--flag=value` forms; a bare flag without a value
// is an error.
func parseTargetArgs(args []string) (targetFlags, []string, error) {
	var f targetFlags
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--verbose" || a == "-v" {
			f.verbose = true
			continue
		}
		if a == "--repo" || a == "--dir" {
			if i+1 >= len(args) {
				hint := "owner/repo"
				if a == "--dir" {
					hint = "path to the repo checkout"
				}
				return f, nil, fmt.Errorf("flag %s requires a value (%s)", a, hint)
			}
			if a == "--repo" {
				f.repo = args[i+1]
			} else {
				f.dir = args[i+1]
			}
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--repo="); ok {
			f.repo = v
			continue
		}
		if v, ok := strings.CutPrefix(a, "--dir="); ok {
			f.dir = v
			continue
		}
		rest = append(rest, a)
	}
	return f, rest, nil
}

func runReport(e *queue.Env, cmd string, args []string, tag string) (string, string, int) {
	flags, rest, err := parseWatchArgs(args)
	if err != nil {
		return tag, dieStderr(queue.ArgError(cmd, err.Error())), 1
	}
	if cmd == "status" || cmd == "list" {
		if len(rest) > 0 {
			return tag, dieStderr(queue.ArgError(cmd, cmd+" takes no arguments")), 1
		}
	}
	if flags.jsonOut && cmd != "status" {
		return tag, dieStderr(queue.ArgError(cmd, "--json is only supported by status")), 1
	}
	if !flags.watch {
		return runReportOnce(e, cmd, rest, tag, flags.jsonOut)
	}
	interval, err := queue.WatchInterval(flags.interval)
	if err != nil {
		return tag, dieStderr(queue.ArgError(cmd, err.Error())), 1
	}
	if cmd == "show" && flags.watch {
		// A running session gets the live view: current activity,
		// blended progress, and the session's end frame. Live redraws
		// cheap local state, so its default steps at 1s — an explicit
		// --watch-interval keeps its parsed value. ok=false (nothing
		// live: no fresh log, or the session already ended) falls
		// through to the classic redraw below.
		liveInterval := interval
		if flags.interval == "" {
			liveInterval = time.Second
		}
		if live, ok := queue.LiveShow(e, rest, liveInterval, os.Stdout); ok {
			return watchRun(live)
		}
	}
	spec := watchDial(queue.WatchSpec{
		Interval: interval,
		Stdout:   os.Stdout,
		Render:   reportRender(e, cmd, rest, tag, flags.jsonOut),
	}, e.HUD)
	return watchRun(spec)
}

func runReportOnce(e *queue.Env, cmd string, rest []string, tag string, jsonOut bool) (string, string, int) {
	switch cmd {
	case "status":
		if jsonOut {
			out, code := queue.StatusJSON(e)
			return out, "", code
		}
		out, code := queue.Status(e)
		return tag + out, "", code
	case "list":
		out, err := queue.List(e)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	default:
		out, err := queue.Show(e, rest)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	}
}

// runStatsCmd runs `factory stats`, one-shot or --watch. The watch
// peels only its own two flags — stats owns --json for its aggregate
// view, so parseWatchArgs's peel would steal a flag the job view must
// refuse itself — and hands the rest to queue.StatsWatch, whose parse
// of the stats arguments decides whether a watch is a job view at all.
func runStatsCmd(e *queue.Env, cmd string, args []string, tag string, explicit bool) (string, string, int) {
	wf, rest, err := parseStatsWatchArgs(args)
	if err != nil {
		return tag, dieStderr(queue.ArgError(cmd, err.Error())), 1
	}
	if !wf.watch {
		out, err := queue.Stats(e, rest, explicit)
		if err != nil {
			return tag, dieStderr(err), 1
		}
		return tag + out, "", 0
	}
	interval, err := queue.StatsWatchInterval(wf.interval)
	if err != nil {
		return tag, dieStderr(queue.ArgError(cmd, err.Error())), 1
	}
	spec, err := queue.StatsWatch(e, rest, explicit, interval, os.Stdout)
	if err != nil {
		return tag, dieStderr(err), 1
	}
	return watchRun(watchDial(spec, e.HUD))
}

func reportRender(e *queue.Env, cmd string, rest []string, tag string, jsonOut bool) func() (string, int, error) {
	frame := reportFrame(e, cmd, rest, tag, jsonOut)
	tick := 0
	return func() (string, int, error) {
		e.WavePhase = tick
		tick++
		return frame()
	}
}

// reportFrame renders the one-shot frame for one cmd; reportRender's
// watch wrapper above advances e.WavePhase around it so the waveRule
// glides between ticks.
func reportFrame(e *queue.Env, cmd string, rest []string, tag string, jsonOut bool) func() (string, int, error) {
	switch cmd {
	case "status":
		return func() (string, int, error) {
			if jsonOut {
				out, code := queue.StatusJSON(e)
				return out, code, nil
			}
			out, code := queue.Status(e)
			return tag + out, code, nil
		}
	case "list":
		return func() (string, int, error) {
			out, err := queue.List(e)
			if err != nil {
				return "", 0, err
			}
			return tag + out, 0, nil
		}
	default:
		return func() (string, int, error) {
			out, err := queue.Show(e, rest)
			if err != nil {
				return "", 0, err
			}
			return tag + out, 0, nil
		}
	}
}

type watchFlags struct {
	watch    bool
	interval string
	jsonOut  bool
}

func parseWatchArgs(args []string) (watchFlags, []string, error) {
	var f watchFlags
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--watch" {
			f.watch = true
			continue
		}
		if a == "--json" {
			f.jsonOut = true
			continue
		}
		if a == "--watch-interval" {
			if i+1 >= len(args) {
				return f, nil, fmt.Errorf("flag --watch-interval requires a value (seconds)")
			}
			f.interval = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--watch-interval="); ok {
			f.interval = v
			continue
		}
		rest = append(rest, a)
	}
	return f, rest, nil
}

// parseStatsWatchArgs peels stats's watch flags. parseWatchArgs
// cannot be reused here: it would steal --json, which stats owns —
// its aggregate view prints it and its job view refuses it — so the
// stats peel takes only --watch and --watch-interval, leaving every
// other flag for queue.Stats's or queue.StatsWatch's own parse.
func parseStatsWatchArgs(args []string) (watchFlags, []string, error) {
	var f watchFlags
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--watch" {
			f.watch = true
			continue
		}
		if a == "--watch-interval" {
			if i+1 >= len(args) {
				return f, nil, fmt.Errorf("flag --watch-interval requires a value (seconds)")
			}
			f.interval = args[i+1]
			i++
			continue
		}
		if v, ok := strings.CutPrefix(a, "--watch-interval="); ok {
			f.interval = v
			continue
		}
		rest = append(rest, a)
	}
	return f, rest, nil
}

// queueVerbs is the top-level drainer surface (issue #705): every
// verb the queue answers at the top level, promoted out of the older
// `factory queue <verb>` namespace (#698) whose alias #705 removed.
var queueVerbs = map[string]bool{
	"run": true, "spawn": true, "review": true, "resume": true,
	"install": true, "status": true, "list": true, "logs": true,
	"show": true, "uninstall": true, "clean": true, "config": true,
	"rollup": true, "stats": true, "respond": true, "sandbox": true,
	"ready": true, "zombies": true, "gatecheck": true, "egress": true,
}

// version is the release stamp the binary reports. The release
// workflow sub-issue (#842) stamps the semver git tag into it at
// release build time via the go linker flag
//
//	go build -ldflags "-X main.version=<tag>"
//
// Unstamped builds — `make build`, `go run`, a dev checkout — keep
// this `dev` default, marking a build that came from no release tag.
// `factory --version` prints it as exactly one plain line,
// "factory version <value>" — the one-line output style the help
// verbs share (help-cmds.txt usage: lines): fixed word order, plain
// bytes, parseable.
var version = "dev"

func Run(argv []string, self string, e *queue.Env) (string, string, int) {
	// One palette decision per process, from the final stdout sink:
	// the zero palette — plain bytes — whenever stdout is not a TTY or
	// NO_COLOR is set, matching the sign's gate.
	e.HUD = theme.For(os.Stdout)
	cmd := ""
	if len(argv) > 0 {
		cmd = argv[0]
	}
	switch cmd {
	case "setup":
		return runSetup(e, argv[1:])
	case "triage":
		return runTriage(e, argv[1:], self)
	case "run", "spawn", "review", "resume", "ready", "install", "status",
		"list", "logs", "show", "uninstall", "clean", "config", "rollup",
		"stats", "respond", "sandbox", "zombies", "gatecheck", "egress":
		// The verb sits at slot 0 — pass argv through untouched (issue
		// #698); the `factory queue <verb>` alias was removed (#705).
		return runQueue(e, argv, self)
	case "changelog":
		return runChangelog(e, argv[1:], self)
	case "ghapp":
		return runGhapp(argv[1:], self)
	case "--version":
		// One plain line, no theme, no arguments honored past the
		// flag — same posture as the -h/--help case below.
		return "factory version " + version + "\n", "", 0
	case "-h", "--help":
		return topHelp(e.HUD), "", 0
	case "":
		return showSign(os.Stdout) + topHelp(e.HUD), "", 2
	default:
		return "", topUsage, 2
	}
}

func main() {
	out, errMsg, code := Run(os.Args[1:], filepath.Base(os.Args[0]), queue.FromEnv())
	os.Stdout.WriteString(out)
	os.Stderr.WriteString(errMsg)
	os.Exit(code)
}
