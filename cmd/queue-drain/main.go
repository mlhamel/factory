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
			return "", fmt.Sprintf("queue-drain: %s\n", err.Error()), 1
		}
		return out, "", 0
	case "run", "review", "install", "logs", "show", "uninstall", "clean":
		return "", fmt.Sprintf("queue-drain: %s is not implemented in the Go spike — use opencode/queue-drain.sh\n", cmd), 2
	case "-h", "--help":
		return queuedrain.Help(), "", 0
	case "":
		return queuedrain.Help(), "", 2
	default:
		return "", fmt.Sprintf("usage: %s {run|review|install|status|list|logs|show|uninstall|clean} [--help]\n", self), 2
	}
}

func main() {
	out, errMsg, code := Run(os.Args[1:], os.Args[0], queuedrain.FromEnv())
	os.Stdout.WriteString(out)
	os.Stderr.WriteString(errMsg)
	os.Exit(code)
}
