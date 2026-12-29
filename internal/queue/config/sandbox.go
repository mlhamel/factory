package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// versionsEnvOpenCodeRe matches the ${OPENCODE_VERSION:-x.y.z} default
// assignment versions.env carries; a pre-set OPENCODE_VERSION env var wins
// over it — the same keep-pre-set rule the sourced file itself follows.
var versionsEnvOpenCodeRe = regexp.MustCompile(`\$\{OPENCODE_VERSION:-([^}"]+)\}`)

// SandboxImagePin resolves the image tag pin the session-run script will
// actually run with: a pre-set OPENCODE_VERSION wins, else the
// versions.env beside the script (its ../versions.env — under a
// QUEUE_DOCKER_SCRIPT override that is the override's checkout, exactly
// what sandboxScriptFor's own sourcing reads).
func SandboxImagePin(scriptPath string) (string, error) {
	if v := strings.TrimSpace(os.Getenv("OPENCODE_VERSION")); v != "" {
		return v, nil
	}
	versionsPath := filepath.Join(filepath.Dir(scriptPath), "..", "versions.env")
	data, err := os.ReadFile(versionsPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", versionsPath, err)
	}
	m := versionsEnvOpenCodeRe.FindSubmatch(data)
	if m == nil {
		return "", fmt.Errorf("no ${OPENCODE_VERSION:-x.y.z} default in %s", versionsPath)
	}
	return string(m[1]), nil
}

// SandboxDockerScript resolves the session-run script sandbox mode
// executes: the QUEUE_DOCKER_SCRIPT knob wins, else
// <RepoDir>/docker/session-run.sh. A missing or non-executable script
// dies before any session runs. sandbox passes the resolved QUEUE_SANDBOX
// for the error message; script passes the resolved knob — sessionRunDocker
// reads its process env, `sandbox check` backfills the knob from the
// installed drainer EnvironmentFile first.
func SandboxDockerScript(e *Env, sandbox, script string) (string, error) {
	if script != "" {
		info, err := os.Stat(script)
		if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
			return "", DieError{Msg: fmt.Sprintf("queue: QUEUE_DOCKER_SCRIPT=%q is missing or not executable", script)}
		}
		return script, nil
	}
	p := filepath.Join(e.RepoDir, "docker", "session-run.sh")
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Mode()&0o111 == 0 {
		return "", DieError{Msg: fmt.Sprintf("queue: QUEUE_SANDBOX=%s requires an executable %s (override with QUEUE_DOCKER_SCRIPT)", sandbox, p)}
	}
	return p, nil
}
