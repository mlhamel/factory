package main

import (
	"fmt"
	"os"

	"github.com/mlhamel/factory/internal/queuedrain"
)

func Run(argv []string, self string, e *queuedrain.Env) (string, string, int) {
	cmd := ""
	if len(argv) > 0 {
		cmd = argv[0]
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
		out, err := queuedrain.Show(e, argv[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "clean":
		out, err := queuedrain.Clean(e, argv[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "logs":
		return runLogs(e, argv[1:])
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
		out, err := queuedrain.Run(e)
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "review":
		out, err := queuedrain.Review(e, argv[1:])
		if err != nil {
			return "", dieStderr(err), 1
		}
		return out, "", 0
	case "-h", "--help":
		return queuedrain.Help(), "", 0
	case "":
		return queuedrain.Help(), "", 2
	default:
		return "", fmt.Sprintf("usage: %s {run|review|install|status|list|logs|show|uninstall|clean} [--help]\n", self), 2
	}
}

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

func main() {
	out, errMsg, code := Run(os.Args[1:], os.Args[0], queuedrain.FromEnv())
	os.Stdout.WriteString(out)
	os.Stderr.WriteString(errMsg)
	os.Exit(code)
}
