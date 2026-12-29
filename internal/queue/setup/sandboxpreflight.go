package setup

import (
	"fmt"

	"github.com/mlhamel/factory/internal/queue/config"
)

// SandboxValidate accepts the QUEUE_SANDBOX knob values. Empty keeps the
// host opencode path identical to the pre-knob behavior; "docker" and
// "gvisor" route sessions through docker/session-run.sh (gvisor asks the
// script for the runsc runtime, see sessionRunDocker). An unknown value
// dies at entry so a typo cannot silently fall back to the host path.
func SandboxValidate(v string) error {
	switch v {
	case "", "docker", "gvisor":
		return nil
	default:
		return config.DieError{Msg: fmt.Sprintf("queue: QUEUE_SANDBOX=%q is not supported (want empty, \"docker\" or \"gvisor\")", v)}
	}
}

// runscPinMissing is the recipe placeholder for an unresolved pin —
// the install preflight has no versions.env in scope — never a version
// literal that could go stale next to versions.env (#935).
const runscPinMissing = "<RUNSC_VERSION-pin-from-versions.env>"

// sandboxRunscFix renders the manual root-side recipe quoted from
// docs/queue-docker.md, "Prereq: the daemon must know the runtime", with
// the release pin interpolated: versions.env is the single source of the
// runsc pins, so this text carries no version of its own (#935).
func sandboxRunscFix(pin string) string {
	return `needs root on the docker host:
curl -L -o /tmp/gvisor.tar.bz2 ` + RunscReleaseURL(pin) + `
tar -xjf /tmp/gvisor.tar.bz2 -C /tmp/gvisor/
mv /tmp/gvisor/runsc /tmp/gvisor/containerd-shim-runsc-v1 /usr/local/bin/
# /etc/docker/daemon.json (create or merge):
{ "runtimes": { "runsc": { "path": "/usr/local/bin/runsc" } } }
systemctl restart docker — drain first: production containers run on this daemon
see docs/queue-docker.md, "Prereq: the daemon must know the runtime"`
}

// SandboxRunscFixText renders the recipe for the sandbox check: the pin
// versions.env beside the session-run script resolves to, or the
// placeholder when it doesn't carry the pair.
func SandboxRunscFixText(e *Env, k SandboxKnobs) string {
	if pins, err := ResolveRunscPins(e, k); err == nil {
		return sandboxRunscFix(pins.Version)
	}
	return sandboxRunscFix(runscPinMissing)
}
