package setup

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// SandboxKnobFileKeys are the knobs a `sandbox check` backfills from the
// drainer EnvironmentFile: from a shell the process env often lacks what
// systemd feeds the drain pass, and the check must test what the drainer
// will actually see. The same keys envFileKnobs carries.
var SandboxKnobFileKeys = []string{
	"QUEUE_SANDBOX",
	"QUEUE_DOCKER_SCRIPT",
	"QUEUE_DOCKER_IMAGE",
	"QUEUE_DOCKER_RUNTIME",
}

// SandboxKnobs is the resolved QUEUE_SANDBOX / QUEUE_DOCKER_* set the
// preflight tests: the drain pass holds these in its environment (systemd
// EnvironmentFile), while a shell `sandbox check` may only have them in
// the env file — ResolveSandboxKnobs fills the gap.
type SandboxKnobs struct {
	Sandbox string
	Script  string
	Image   string
	Runtime string
}

// ResolveSandboxKnobs reads QUEUE_SANDBOX and the QUEUE_DOCKER_* knobs
// with the process env winning and each knob it leaves unset backfilled
// from the installed drainer EnvironmentFile
// (<UnitDir>/opencode-queue@<slug>.env) — the same file systemd feeds the
// drain pass, so the report from a shell matches what the next pass runs
// under. On that drainer env the env-file read is a no-op. The image
// knob has one more layer behind the env file (#722): the repo's
// factory.toml image key, already folded into e.DockerImage (env beats
// file), fills the image knob when neither the process env nor the env
// file names one — the same precedence the run walks.
func ResolveSandboxKnobs(e *Env) SandboxKnobs {
	fileVals := EnvFileKnobValues(filepath.Join(e.UnitDir, InstanceEnvName(e)), SandboxKnobFileKeys)
	pick := func(key, proc string) string {
		if v := strings.TrimSpace(proc); v != "" {
			return v
		}
		return fileVals[key]
	}
	knobs := SandboxKnobs{
		Sandbox: pick("QUEUE_SANDBOX", os.Getenv("QUEUE_SANDBOX")),
		Script:  pick("QUEUE_DOCKER_SCRIPT", os.Getenv("QUEUE_DOCKER_SCRIPT")),
		Image:   pick("QUEUE_DOCKER_IMAGE", os.Getenv("QUEUE_DOCKER_IMAGE")),
		Runtime: pick("QUEUE_DOCKER_RUNTIME", os.Getenv("QUEUE_DOCKER_RUNTIME")),
	}
	if knobs.Image == "" {
		knobs.Image = strings.TrimSpace(e.DockerImage)
	}
	return knobs
}

// EnvFileKnobValues parses KEY=value lines and keeps the first value for
// each requested key. Comment and blank lines are skipped — the format
// writeEnvFile writes and systemd's EnvironmentFile reads.
func EnvFileKnobValues(path string, keys []string) map[string]string {
	vals := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return vals
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, seen := vals[key]; !seen && slices.Contains(keys, key) {
			vals[key] = strings.TrimSpace(value)
		}
	}
	return vals
}
