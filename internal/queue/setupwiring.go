package queue

import (
	"os"

	"github.com/mlhamel/factory/internal/queue/setup"
)

// The setup slice moved to internal/queue/setup (#1184): the guided
// setup stages, the `factory install` unit writer, the sandbox
// preflight and the runsc recipe are pure moves out of the queue's
// setup files — behavior unchanged. Queue keeps its call-site
// spellings through the shims and aliases below, and its init wires
// the setup seams to queue's own gh and sandbox-check plumbing, the
// same shape the team slice wired (teamwiring.go): the seam vars in
// setup sit nil by default, so the dependency stays one-way (queue →
// setup).

func init() {
	setup.GhAppFn = GhApp
	setup.GhAppCombinedFn = ghAppCombined
	setup.SandboxCheckFn = sandboxCheck
}

// Setup walks the guided setup stages (app key, provider keys, unit
// templates, sandbox runsc install) and returns the CLI's summary and
// hint lines; the option struct and ErrSetupAction — the sentinel the
// CLI treats as a user-actionable step — moved with it. cmd spells
// queue.Setup, so the queue re-exports all three.
type SetupOptions = setup.SetupOptions

var ErrSetupAction = setup.ErrSetupAction

func Setup(e *Env, opts SetupOptions) (string, string, error) {
	return setup.Setup(e, opts)
}

// The install verbs the CLI drives (`factory install`, uninstall and
// the three respond commands) moved with the unit writer; cmd spells
// them queue.*.
func Install(e *Env) (string, string, error)        { return setup.Install(e) }
func Uninstall(e *Env) (string, error)              { return setup.Uninstall(e) }
func RespondInstall(e *Env) (string, string, error) { return setup.RespondInstall(e) }
func RespondRestart(e *Env) (string, string, error) { return setup.RespondRestart(e) }
func RespondUninstall(e *Env) (string, error)       { return setup.RespondUninstall(e) }

// The systemd unit name spellings and the bin-stamp env key moved with
// the install writer; queue's unit and env-file call sites keep the
// lowercase names.
const (
	legacyServiceName = setup.LegacyServiceName
	legacyTimerName   = setup.LegacyTimerName
	envBinStampKey    = setup.EnvBinStampKey
)

// The moved setup machinery's queue-side spellings: the instance unit
// names the env-file, unit and restart call sites read, the binary
// helpers, the provider default, the WSL2 identity probes and the
// runsc release URL the root fix recipe renders.
func instanceEnvName(e *Env) string               { return setup.InstanceEnvName(e) }
func instanceServiceName(e *Env) string           { return setup.InstanceServiceName(e) }
func instanceTimerName(e *Env) string             { return setup.InstanceTimerName(e) }
func instanceRespondServiceName(e *Env) string    { return setup.InstanceRespondServiceName(e) }
func instanceRollupServiceName(e *Env) string     { return setup.InstanceRollupServiceName(e) }
func selfBinary() (string, error)                 { return setup.SelfBinary() }
func stampInode(info os.FileInfo) (uint64, error) { return setup.StampInode(info) }
func providerModelDefault(provider string) string { return setup.ProviderModelDefault(provider) }
func readWSL2Meta() (osrel, version string)       { return setup.ReadWSL2Meta() }
func isWSL2Meta(meta ...string) bool              { return setup.IsWSL2Meta(meta...) }
func runscReleaseURL(pin string) string           { return setup.RunscReleaseURL(pin) }
func runscMarkerPath(binDir string) string        { return setup.RunscMarkerPath(binDir) }
func respondUnitSlug(unit string) string          { return setup.RespondUnitSlug(unit) }

// formatBinaryStamp renders the binary stamp for the env-file line:
// the renderer moved to setup as FormatBinaryStamp (the struct fields
// exported with it), the queue watch keeps its field-lowercase struct,
// so the shim lifts it field-by-field — same wire bytes.
func formatBinaryStamp(s binaryStamp) string {
	return setup.FormatBinaryStamp(setup.BinaryStamp{
		Path:  s.path,
		Inode: s.inode,
		Size:  s.size,
		Mtime: s.mtime,
	})
}

// sandboxRunscPins resolves the runsc pins the root fix text renders:
// the resolver moved to setup with the knob struct (#1184), and the
// root sandbox check keeps its lowercase knob spelling, so the shim
// converts field-by-field — same values.
func sandboxRunscPins(e *Env, k sandboxKnobs) (setup.RunscPins, error) {
	return setup.ResolveRunscPins(e, setup.SandboxKnobs{
		Sandbox: k.sandbox,
		Script:  k.script,
		Image:   k.image,
		Runtime: k.runtime,
	})
}
