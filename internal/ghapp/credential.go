package ghapp

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

// credential dispatches the git credential helper actions: `get`
// answers the credential protocol, `store`/`erase` are no-ops (the
// token is minted per call, nothing to save), unknown actions die.
func (a *app) credential(args []string) (string, string, int) {
	action := ""
	if len(args) > 0 {
		action = args[0]
	}
	switch action {
	case "get":
		out, err := a.credentialGet(a.stdin())
		if err != nil {
			return "", a.die(err), 1
		}
		return out, "", 0
	case "store", "erase":
		return "", "", 0
	case "help":
		return a.o.credUsage(), "", 0
	default:
		return "", a.die(fmt.Errorf("credential: unknown action '%s' (get|store|erase)", action)), 1
	}
}

func (a *app) stdin() io.Reader {
	if a.o.Stdin != nil {
		return a.o.Stdin
	}
	return os.Stdin
}

// credentialGet parses the git credential protocol from stdin, deriving
// the OWNER/NAME repo when the host is github.com, then mints: a
// repo-scoped token when a repo is derivable, an installation-wide one
// otherwise. It accepts both dialects — the field form (`protocol=`,
// `host=`, `path=`; what git >= 2.46 sends, whose initial 401 query
// carries no url= and often no path=) and the legacy single `url=`
// line.
func (a *app) credentialGet(stdin io.Reader) (string, error) {
	host, path, url := "", "", ""
	data, err := io.ReadAll(stdin)
	if err != nil {
		return "", fmt.Errorf("credential get: read stdin: %w", err)
	}
	// The script's `while IFS= read -r` loop never runs for the
	// unterminated tail of an input lacking a final newline; drop it
	// too (empty input already parses to zero lines).
	lines := strings.Split(string(data), "\n")
	if !strings.HasSuffix(string(data), "\n") && len(lines) > 0 {
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "url="):
			url = line[len("url="):]
		case strings.HasPrefix(line, "host="):
			host = line[len("host="):]
		case strings.HasPrefix(line, "path="):
			path = line[len("path="):]
		}
	}
	// Legacy `url=` line: strip the scheme, then the host is up to the
	// first slash and the path is everything after it (only when the
	// field form did not already carry a path).
	if url != "" && host == "" {
		if idx := strings.Index(url, "://"); idx >= 0 {
			url = url[idx+len("://"):]
		}
		host = beforeFirst(url, "/")
		if strings.Contains(url, "/") && path == "" {
			path = afterFirst(url, "/")
		}
	}
	if host == "" {
		return "", fmt.Errorf("credential get: no host= or url= on stdin")
	}
	if host != "github.com" {
		return "", fmt.Errorf("credential get: unsupported host '%s' (only github.com)", host)
	}
	// Strip ?query, #fragment and a trailing .git, then the repo is the
	// first two path fields; no slash in them means no repo derivable
	// (mint installation-wide).
	path = beforeFirst(path, "?")
	path = beforeFirst(path, "#")
	path = strings.TrimSuffix(path, ".git")
	repo := ""
	fields := strings.Split(path, "/")
	if len(fields) > 1 {
		repo = fields[0] + "/" + fields[1]
	}
	if !strings.Contains(repo, "/") {
		repo = ""
	}
	token, err := a.mintToken(repo)
	if err != nil {
		return "", err
	}
	out := fmt.Sprintf("username=x-access-token\npassword=%s\n", token)
	return out, nil
}

func beforeFirst(s, sep string) string {
	if idx := strings.Index(s, sep); idx >= 0 {
		return s[:idx]
	}
	return s
}

func afterFirst(s, sep string) string {
	if idx := strings.Index(s, sep); idx >= 0 {
		return s[idx+len(sep):]
	}
	return s
}

// runGH executes the real gh with GH_TOKEN set to the minted token,
// streaming its stdout/stderr into the given writers and returning its
// exit code.
func runGH(path string, args []string, token string, stdout, stderr io.Writer) (int, error) {
	cmd := exec.Command(path, args...)
	// `exec env GH_TOKEN=` in the script sets or overrides only
	// GH_TOKEN and leaves the rest of the environment (GITHUB_TOKEN
	// included) untouched; gh prefers GH_TOKEN anyway.
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GH_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "GH_TOKEN="+token)
	cmd.Env = env
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil {
		return 0, nil
	}
	if exit, ok := err.(*exec.ExitError); ok {
		// A signal death is not a normal exit; bash reports 128+sig.
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal()), nil
		}
		return exit.ExitCode(), nil
	}
	// The child never started: 126 when it was found but not
	// executable (EACCES), 127 otherwise — matching bash's `exec` on
	// an unrunnable command.
	if errors.Is(err, os.ErrPermission) {
		return 126, err
	}
	return 127, err
}
