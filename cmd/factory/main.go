package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlhamel/factory/internal/queuedrain"
)

const topUsage = "usage: factory {queue-drain} [-h|--help]\n" +
	"       factory queue-drain {run|review|resume|install|status|list|logs|show|uninstall|clean} [--help]\n" +
	"       factory queue-drain {respond|respond-install|respond-status|respond-uninstall} [--help]\n" +
	"try 'factory queue-drain --help' for the agent task queue drainer\n"

func dieStderr(err error) string {
	return fmt.Sprintf("queue-drain: %s\n", err.Error())
}

var follow = func(line, file string) int {
	os.Stdout.WriteString(line)
	return queuedrain.FollowOut(os.Stdout, os.Stderr, file)
}

var watchRun = func(spec queuedrain.WatchSpec) (string, string, int) {
	code, err := queuedrain.Watch(spec)
	if err != nil {
		return "", dieStderr(err), 1
	}
	return "", "", code
}

func runLogs(e *queuedrain.Env, args []string) (string, string, int) {
	line, file, err := queuedrain.Logs(e, args)
	if err != nil {
		return "", dieStderr(err), 1
	}
	if follow == nil {
		return line, "", 0
	}
	return "", "", follow(line, file)
}

func runQueueDrain(e *queuedrain.Env, args []string, self string) (string, string, int) {
	label := self + " queue-drain"
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	if len(args) > 1 {
		if help, ok := queuedrain.HelpRequested(cmd, args[1:]); ok {
			return help, "", 0
		}
	}
	switch cmd {
	case "status":
		return runReport(e, cmd, args[1:])
	case "list":
		return runReport(e, cmd, args[1:])
	case "show":
		return runReport(e, cmd, args[1:])
	case "clean":
		out, err := queuedrain.Clean(e, args[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "logs":
		return runLogs(e, args[1:])
	case "install":
		out, hint, err := queuedrain.Install(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, hint, 0
	case "uninstall":
		out, err := queuedrain.Uninstall(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "run":
		if len(args) > 1 {
			return "", dieStderr(queuedrain.ArgError("run", "run takes no arguments")), 1
		}
		live := e.Progress == nil
		if live {
			e.Progress = os.Stdout
		}
		out, err := queuedrain.Run(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		if live {
			return "", "", 0
		}
		return out, "", 0
	case "review":
		out, err := queuedrain.Review(e, args[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "resume":
		out, err := queuedrain.Resume(e, args[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "respond":
		live := e.Progress == nil
		if live {
			e.Progress = os.Stdout
		}
		out, err := queuedrain.Respond(e, args[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		if live {
			return "", "", 0
		}
		return out, "", 0
	case "respond-install":
		out, hint, err := queuedrain.RespondInstall(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, hint, 0
	case "respond-status":
		if len(args) > 1 {
			return "", dieStderr(queuedrain.ArgError("respond-status", "respond-status takes no arguments")), 1
		}
		out, code := queuedrain.RespondStatus(e)
		return out, "", code
	case "respond-uninstall":
		out, err := queuedrain.RespondUninstall(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "-h", "--help":
		return queuedrain.Help(), "", 0
	case "":
		return queuedrain.Help(), "", 2
	default:
		return "", fmt.Sprintf("usage: %s {run|review|resume|install|status|list|logs|show|uninstall|clean|respond|respond-install|respond-status|respond-uninstall} [--help]\n", label), 2
	}
}

func runReport(e *queuedrain.Env, cmd string, args []string) (string, string, int) {
	flags, rest, err := parseWatchArgs(args)
	if err != nil {
		return "", dieStderr(queuedrain.ArgError(cmd, err.Error())), 1
	}
	if cmd == "status" || cmd == "list" {
		if len(rest) > 0 {
			return "", dieStderr(queuedrain.ArgError(cmd, cmd+" takes no arguments")), 1
		}
	}
	if !flags.watch {
		return runReportOnce(e, cmd, rest)
	}
	interval, err := queuedrain.WatchInterval(flags.interval)
	if err != nil {
		return "", dieStderr(queuedrain.ArgError(cmd, err.Error())), 1
	}
	spec := queuedrain.WatchSpec{
		Interval: interval,
		Stdout:   os.Stdout,
		Render:   reportRender(e, cmd, rest),
	}
	return watchRun(spec)
}

func runReportOnce(e *queuedrain.Env, cmd string, rest []string) (string, string, int) {
	switch cmd {
	case "status":
		out, code := queuedrain.Status(e)
		return out, "", code
	case "list":
		out, err := queuedrain.List(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	default:
		out, err := queuedrain.Show(e, rest)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	}
}

func reportRender(e *queuedrain.Env, cmd string, rest []string) func() (string, int, error) {
	switch cmd {
	case "status":
		return func() (string, int, error) {
			out, code := queuedrain.Status(e)
			return out, code, nil
		}
	case "list":
		return func() (string, int, error) {
			out, err := queuedrain.List(e)
			if err != nil {
				return "", 0, err
			}
			return out, 0, nil
		}
	default:
		return func() (string, int, error) {
			out, err := queuedrain.Show(e, rest)
			if err != nil {
				return "", 0, err
			}
			return out, 0, nil
		}
	}
}

type watchFlags struct {
	watch    bool
	interval string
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

func Run(argv []string, self string, e *queuedrain.Env) (string, string, int) {
	cmd := ""
	if len(argv) > 0 {
		cmd = argv[0]
	}
	switch cmd {
	case "queue-drain":
		return runQueueDrain(e, argv[1:], self)
	case "-h", "--help":
		return topUsage, "", 0
	case "":
		return topUsage, "", 2
	default:
		return "", topUsage, 2
	}
}

func main() {
	out, errMsg, code := Run(os.Args[1:], filepath.Base(os.Args[0]), queuedrain.FromEnv())
	os.Stdout.WriteString(out)
	os.Stderr.WriteString(errMsg)
	os.Exit(code)
}
