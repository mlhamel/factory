package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/mlhamel/factory/internal/queuedrain"
)

const topUsage = "usage: factory {queue-drain} [-h|--help]\n" +
	"       factory queue-drain {run|review|install|status|list|logs|show|uninstall|clean} [--help]\n" +
	"try 'factory queue-drain --help' for the agent task queue drainer\n"

func dieStderr(err error) string {
	return fmt.Sprintf("queue-drain: %s\n", err.Error())
}

var follow = func(line, file string) int {
	os.Stdout.WriteString(line)
	return queuedrain.FollowOut(os.Stdout, os.Stderr, file)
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
	case "show":
		out, err := queuedrain.Show(e, args[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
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
	case "-h", "--help":
		return queuedrain.Help(), "", 0
	case "":
		return queuedrain.Help(), "", 2
	default:
		return "", fmt.Sprintf("usage: %s {run|review|install|status|list|logs|show|uninstall|clean} [--help]\n", label), 2
	}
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
