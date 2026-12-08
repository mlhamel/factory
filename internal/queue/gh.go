package queue

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const ghArtifactMin = "2.103.0"

const jqLinkedPr = `.[0] as $pr | if $pr == null then empty else [($pr.url // ""), ($pr.state // ""), ($pr.createdAt // ""), ($pr.mergedAt // "")] | .[] end`

func jqBrokenAt(label string) string {
	return `[.[] | select(.event == "labeled" and .label.name == ` + strconv.Quote(label) + `) | .created_at] | last // empty`
}

func GhApp(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := runOut(e.TokenBin, append([]string{"gh"}, args...)...)
	if err != nil {
		err = withStderr(err)
		e.trace.ghLog(args, started, err)
		return out, err
	}
	e.trace.ghLog(args, started, nil)
	return out, nil
}

func GhQuery(e *Env, args ...string) string {
	out, _ := GhApp(e, args...)
	return out
}

func ghAppCombined(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := runCombined(e.TokenBin, append([]string{"gh"}, args...)...)
	e.trace.ghLog(args, started, err)
	return out, err
}

func checkPrereqs(e *Env) error {
	if !lookPath("opencode") {
		return errors.New("opencode not installed — re-run: make opencode-install")
	}
	return checkGhPrereqs(e, "issue artifacts need")
}

// checkGhPrereqs is the GitHub-side half of checkPrereqs: what the
// verbs that only talk to GitHub (resume) need, no opencode required.
func checkGhPrereqs(e *Env, what string) error {
	if !lookPath("gh") {
		return errors.New("gh not installed — install it, then re-run: make gh-app-install")
	}
	ghVer := ghVersion()
	if versionBefore(ghVer, ghArtifactMin) {
		shown := ghVer
		if shown == "" {
			shown = "unknown"
		}
		return fmt.Errorf("gh %s is too old — %s gh >= %s; upgrade gh, then re-run: make gh-app-install", shown, what, ghArtifactMin)
	}
	if !executable(e.TokenBin) {
		return fmt.Errorf("GitHub App helper not found (%s) — re-run: make gh-app-install", e.TokenBin)
	}
	return nil
}

// CheckGhPrereqs is the exported checkGhPrereqs for other packages'
// GitHub-only verbs, like triage install; what fills the error's needs
// clause, e.g. "triage install needs".
func CheckGhPrereqs(e *Env, what string) error {
	return checkGhPrereqs(e, what)
}

func ghVersion() string {
	out, _ := runOutEnv(ghProbeEnv(), "gh", "--version")
	firstLine, _, _ := strings.Cut(out, "\n")
	fields := strings.Fields(firstLine)
	if len(fields) >= 3 {
		return fields[2]
	}
	return ""
}

// ghProbeEnv pins a throwaway home for the stateless gh --version
// probe: real gh writes gh state (a device-id) on every invocation,
// and with HOME unset and XDG_STATE_HOME set-but-empty its XDG
// defaults resolve CWD-relative — a full test run then leaves
// .local/state/gh/device-id inside the package dir (#374). --version
// needs no gh state (unwritable or missing probe state changes
// nothing on stdout), so HOME and the XDG homes all point at one
// throwaway dir under os.TempDir(); gh creates whatever tree it
// wants there. Other gh spawns (GhApp) keep the inherited env —
// they read real gh config and auth.
func ghProbeEnv() []string {
	probe := filepath.Join(os.TempDir(), "factory-gh-probe")
	_ = os.MkdirAll(probe, 0o700)
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch name {
		case "HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+probe,
		"XDG_STATE_HOME="+filepath.Join(probe, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(probe, "config"),
		"XDG_DATA_HOME="+filepath.Join(probe, "data"),
	)
}

func versionBefore(a, b string) bool {
	return compareVersion(a, b) < 0
}

func compareVersion(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, bv := "", ""
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av == bv {
			continue
		}
		ai, aOK := strconv.Atoi(av)
		bi, bOK := strconv.Atoi(bv)
		if aOK == nil && bOK == nil {
			if ai != bi {
				return int(sign(ai - bi))
			}
			continue
		}
		return strings.Compare(av, bv)
	}
	return 0
}

func sign(v int) int {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

func RepoSlug(e *Env) (string, bool) {
	if e.Repo != "" {
		return e.Repo, true
	}
	url := query("git", "-C", e.RepoDir, "remote", "get-url", "origin")
	rest := ""
	switch {
	case strings.HasPrefix(url, "https://github.com/"):
		rest = url[len("https://github.com/"):]
	case strings.HasPrefix(url, "git@github.com:"):
		rest = url[len("git@github.com:"):]
	default:
		return "", false
	}
	rest = strings.TrimSuffix(rest, ".git")
	if !strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}
