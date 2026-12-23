// Package pins is the Go-visible view of versions.env: the file is
// embedded into every binary at build time, so the provision stage's
// pins come from the same single source operators bump — no mirror
// consts, no drift window. Renovate edits versions.env in place and a
// rebuild compiles the pins in; the file stays the runtime source for
// the shell-side consumers, which keep reading it from disk.
package pins

import (
	_ "embed"
	"fmt"
	"strings"
)

//go:embed versions.env
var versionsEnv string

// parsed holds every versions.env pin, resolved once at package init: a
// malformed versions.env fails the build's tests and the first binary
// start alike, instead of letting the provisioner install unpinned.
var parsed = mustParse()

func mustParse() map[string]string {
	pins, err := Parse(versionsEnv)
	if err != nil {
		panic(fmt.Sprintf("pins: embedded versions.env: %v", err))
	}
	return pins
}

// Parse reads versions.env's assignment shape — export KEY="${KEY:-value}"
// — the only shape renovate's regex managers and the workflow sed
// extractions emit, so the parser accepts nothing else.
func Parse(raw string) (map[string]string, error) {
	pins := map[string]string{}
	for n, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, err := parseAssign(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n+1, err)
		}
		pins[key] = value
	}
	return pins, nil
}

func parseAssign(line string) (string, string, error) {
	rest, ok := strings.CutPrefix(line, "export ")
	if !ok {
		return "", "", malformed(line)
	}
	key, rest, ok := strings.Cut(rest, "=")
	if !ok {
		return "", "", malformed(line)
	}
	if !strings.HasSuffix(rest, `}"`) {
		return "", "", malformed(line)
	}
	name, value, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(rest, `"${`), `}"`), ":-")
	if !ok || name != key {
		return "", "", malformed(line)
	}
	if value == "" {
		return "", "", fmt.Errorf("export %s has an empty default", key)
	}
	return key, value, nil
}

func malformed(line string) error {
	return fmt.Errorf("%q, want `export KEY=\"${KEY:-value}\"`", line)
}

// The pins the provision stage consumes (internal/queue/provision.go):
// opencode pinned at its own version, gh at the artifact-min floor.
var (
	OpencodeVersion   = pin("OPENCODE_VERSION")
	OpencodeSha256X64 = pin("OPENCODE_SHA256_X64")
	OpencodeSha256Arm = pin("OPENCODE_SHA256_ARM64")
	GhVersion         = pin("GH_VERSION")
	GhSha256Amd64     = pin("GH_SHA256_AMD64")
	GhSha256Arm64     = pin("GH_SHA256_ARM64")
)

// ModelDefault is the shared session model (issue #1097): what a
// keyless session is billed as and what the drainer's provenance falls
// back to — the same pin docker/session-run.sh sources for -e MODEL.
var ModelDefault = pin("MODEL_DEFAULT")

func pin(key string) string {
	value, ok := parsed[key]
	if !ok {
		panic(fmt.Sprintf("pins: versions.env lost the %s pin", key))
	}
	return value
}
