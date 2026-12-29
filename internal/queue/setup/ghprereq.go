package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/queue/config"
)

const GhArtifactMin = "2.103.0"

func CheckPrereqs(e *Env) error {
	if !LookPath("opencode") {
		return errors.New("opencode not installed — run: factory setup")
	}
	return CheckGhPrereqs(e, "issue artifacts need")
}

// CheckGhPrereqs is the GitHub-side half of CheckPrereqs: what the
// verbs that only talk to GitHub (resume) need, no opencode required.
// #891: an empty TokenBin is the resolver's honest answer (no helper
// anywhere standard, no override) — those hosts mint in process, so
// the check passes; an explicit override naming a helper that is not
// there is a stale value and still dies loudly (clean's contract:
// never quietly mint in process when the operator pinned a helper).
func CheckGhPrereqs(e *Env, what string) error {
	if !LookPath("gh") {
		return errors.New("gh not installed — run: factory setup to install the pinned gh")
	}
	ghVer := GhVersion()
	if VersionBefore(ghVer, GhArtifactMin) {
		shown := ghVer
		if shown == "" {
			shown = "unknown"
		}
		return fmt.Errorf("gh %s is too old — %s gh >= %s; run: factory setup to upgrade gh to the pinned version", shown, what, GhArtifactMin)
	}
	if e.TokenBin != "" && !config.Executable(e.TokenBin) {
		return fmt.Errorf("GitHub App helper not found (%s) — run: factory setup to install the gh-app-token helper", e.TokenBin)
	}
	return nil
}

func GhVersion() string {
	out, _ := RunOutEnv(ghProbeEnv(), "gh", "--version")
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
// wants there. Other gh spawns (ghRun's child) keep the inherited
// env minus its own token variables — the minted token rides in on
// GH_TOKEN.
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

func VersionBefore(a, b string) bool {
	return CompareVersion(a, b) < 0
}

func CompareVersion(a, b string) int {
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
