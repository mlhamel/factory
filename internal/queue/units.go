package queue

// Carve-out home for the setup-cluster members that staying code
// needs (issue #1184): the setup surface itself lives in the
// internal/queue/setup package now, and these stay behind so
// queue-prod code keeps the unexported names unchanged, with
// exported aliases for the moved callers.

import (
	"context"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

//go:embed templates/opencode-queue@.service templates/opencode-queue@.timer templates/opencode-queue-respond@.service templates/opencode-queue-rollup@.service templates/opencode-queue-rollup@.timer
var unitTemplates embed.FS

// Pre-rename unit names (issue #135): only the legacy-removal and
// legacy-status code may spell them — install/uninstall/status use
// them to clear or report the single-repo era layout so users land on
// the per-repo units.
const (
	legacyServiceName = "opencode-queue-drain.service"
	legacyTimerName   = "opencode-queue-drain.timer"
)

// LegacyServiceName and LegacyTimerName hand the pre-rename names to
// the moved install code.
const (
	LegacyServiceName = legacyServiceName
	LegacyTimerName   = legacyTimerName
)

// More staying knobs and template names the moved setup code reads.
const (
	ServiceTemplateName = serviceTemplateName
	TimerTemplateName   = timerTemplateName
	RespondServiceTempl = respondServiceTempl
	RollupServiceTempl  = rollupServiceTempl
	RollupTimerTempl    = rollupTimerTempl
	FactoryTomlName     = factoryTomlName
	DefaultBotUser      = defaultBotUser
	GhArtifactMin       = ghArtifactMin
	RunscPinMissing     = runscPinMissing
)

// Env wrappers for the moved setup code: it reaches staying knobs and
// slot locks only through exported methods.
func (e *Env) TimerIntervalMinutes() int { return e.timerIntervalMinutes() }

func (e *Env) WatchIntervalSeconds() int { return e.watchSeconds() }

func (e *Env) EffectiveMaxParallel() int { return e.effectiveMaxParallel() }

func (e *Env) AcquireSlotLock(i int) (*os.File, error) { return e.acquireSlotLock(i) }

func (e *Env) AcquireRespondLock() (*os.File, error) { return e.acquireRespondLock() }

func templateBytes(name string) ([]byte, error) {
	return unitTemplates.ReadFile(filepath.Join("templates", name))
}

// UnitTemplateBytes renders a shipped unit template for the moved
// install code.
func UnitTemplateBytes(name string) ([]byte, error) {
	return templateBytes(name)
}

func instanceServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.service", e.Slug)
}

func instanceTimerName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.timer", e.Slug)
}

func instanceRespondServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue-respond@%s.service", e.Slug)
}

func instanceRollupServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue-rollup@%s.service", e.Slug)
}

func instanceEnvName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.env", e.Slug)
}

// Instance*Name wrappers expose the per-slug unit names to the moved
// install code; staying helpers keep calling the unexported forms.
func InstanceServiceName(e *Env) string        { return instanceServiceName(e) }
func InstanceTimerName(e *Env) string          { return instanceTimerName(e) }
func InstanceRespondServiceName(e *Env) string { return instanceRespondServiceName(e) }
func InstanceRollupServiceName(e *Env) string  { return instanceRollupServiceName(e) }
func InstanceEnvName(e *Env) string            { return instanceEnvName(e) }

// envBinStampKey carries the identity of the binary that rendered the
// env file (#726): after an upgrade the installed units keep executing
// the file their ExecStart names while the env file still encodes the
// old binary's assumptions. Status compares this stamp against the
// file on disk and warns — it never repairs; the heal is the
// re-install command the warning names.
const envBinStampKey = "FACTORY_BIN_STAMP"

// EnvBinStampKey is the exported form of envBinStampKey for the moved
// install code.
const EnvBinStampKey = envBinStampKey

// formatBinaryStamp renders the stamp as `path inode size mtime-sec
// mtime-nsec`: the four numbers trail the path so a path containing
// spaces survives the env-file round trip — the reader cuts the
// numbers from the right and keeps the rest.
func formatBinaryStamp(s binaryStamp) string {
	sec, nsec := s.mtimeParts()
	return fmt.Sprintf("%s %d %d %d %d", s.path, s.inode, s.size, sec, nsec)
}

// FormatBinaryStamp is the exported form of formatBinaryStamp for the
// moved install code.
func FormatBinaryStamp(s binaryStamp) string { return formatBinaryStamp(s) }

// selfBinary resolves the factory binary performing the install — the
// unit's ExecStart runs it. A symlinked on-PATH install resolves to
// its real file so systemd never chases a link a later cleanup could
// leave dangling.
func selfBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot resolve the running binary path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// SelfBinary is the exported form of selfBinary for the moved install
// code and the spawn path.
func SelfBinary() (string, error) { return selfBinary() }

// stateQueueBase is the parent of the per-repo state roots — the one
// dir holding every slug's queue.lock and slot locks. Both the watch
// loop and the restart guards derive lock paths from it, so a unit
// name alone identifies a queue's locks.
func stateQueueBase() string {
	return filepath.Join(Home(), ".local", "share", "factory", "queue")
}

// StateQueueBase is the exported form of stateQueueBase for the moved
// install code.
func StateQueueBase() string { return stateQueueBase() }

//go:embed templates/agent-task.md
var agentTaskTemplate []byte

// AgentTaskTemplate exposes the embedded agent-task issue template —
// a []byte var, the value the pre-move setup.go wrote — to the moved
// setup code.
var AgentTaskTemplate = agentTaskTemplate

// appConfPath is queue's copy of the token helper's conf resolution
// (triage's appConf has the same shape, but its reader is unexported):
// GITHUB_APP_CONF wins, then the user config path. newEnv's bot-user
// fallback reads it; the setup stage reaches it through AppConfPath.
func appConfPath() string {
	if v := os.Getenv("GITHUB_APP_CONF"); v != "" {
		return v
	}
	return filepath.Join(Home(), ".config", "openhands", "github-app.conf")
}

// AppConfPath exposes appConfPath to the moved setup code.
func AppConfPath() string { return appConfPath() }

// appConfBotUser reads the QUEUE_BOT_USER line out of the conf file,
// quotes trimmed — the bot user a setup pass recorded when the
// conversion response carried the App's slug. Purely a fallback: an
// explicit QUEUE_BOT_USER in the environment wins (appConfID is the
// same reader idiom).
func appConfBotUser(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "QUEUE_BOT_USER="); ok {
			return strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return ""
}

// AppConfBotUser exposes appConfBotUser to the moved setup code.
func AppConfBotUser(path string) string { return appConfBotUser(path) }

// providerModelDefault is the model value the prompt suggests for a
// provider with no model configured yet — a suggestion in interactive
// runs only, never an implicit write in the non-interactive path.
func providerModelDefault(provider string) string {
	switch provider {
	case "anthropic":
		return "claude-sonnet-4-5"
	case "ollama":
		return "ollama/glm-5.3-flash:cloud"
	case "openai":
		return "gpt-5.1"
	}
	return ""
}

// ProviderModelDefault exposes providerModelDefault to the moved setup code.
func ProviderModelDefault(provider string) string { return providerModelDefault(provider) }

// Wrappers below expose the remaining staying helpers the moved setup
// package (internal/queue/setup, issue #1184) calls back into. Only
// symbols with at least one moved call site are exported.

// GhMintError aliases ghMintError so moved setup code can target it in
// errors.As checks.
type GhMintError = ghMintError

// LookPath exposes lookPath.
func LookPath(name string) bool { return lookPath(name) }

// RunOut exposes runOut.
func RunOut(name string, args ...string) (string, error) { return runOut(name, args...) }

// RunOutEnv exposes runOutEnv.
func RunOutEnv(env []string, name string, args ...string) (string, error) {
	return runOutEnv(env, name, args...)
}

// Query exposes query.
func Query(name string, args ...string) string { return query(name, args...) }

// WithStderr exposes withStderr.
func WithStderr(err error) error { return withStderr(err) }

// Executable exposes executable.
func Executable(path string) bool { return executable(path) }

// DockerRun exposes dockerRun.
func DockerRun(ctx context.Context, args ...string) (string, string, error) {
	return dockerRun(ctx, args...)
}

// ExecNotFound exposes execNotFound.
func ExecNotFound(err error) bool { return execNotFound(err) }

// SandboxRunscFix exposes sandboxRunscFix.
func SandboxRunscFix(pin string) string { return sandboxRunscFix(pin) }

// ResolveSandboxKnobs exposes resolveSandboxKnobs.
func ResolveSandboxKnobs(e *Env) sandboxKnobs { return resolveSandboxKnobs(e) }

// Sandbox exposes the resolved QUEUE_SANDBOX knob to the moved setup
// code, which reads fields only through accessors.
func (k sandboxKnobs) Sandbox() string { return k.sandbox }

// SandboxCheckCore exposes sandboxCheck's live/pullMissing core;
// SandboxCheck keeps its two-arg shape for the CLI and drain callers.
func SandboxCheckCore(e *Env, live, pullMissing bool) (string, error) {
	return sandboxCheck(e, live, pullMissing)
}

// CheckPrereqs exposes checkPrereqs.
func CheckPrereqs(e *Env) error { return checkPrereqs(e) }

// GhAppCombined exposes ghAppCombined.
func GhAppCombined(e *Env, args ...string) (string, error) { return ghAppCombined(e, args...) }

// GhVersion exposes ghVersion.
func GhVersion() string { return ghVersion() }

// VersionBefore exposes versionBefore.
func VersionBefore(a, b string) bool { return versionBefore(a, b) }

// ProviderKeyPath exposes providerKeyPath.
func ProviderKeyPath(provider string) (string, error) { return providerKeyPath(provider) }

// ValidateProviderKeyShape exposes validateProviderKeyShape.
func ValidateProviderKeyShape(provider, key string) error {
	return validateProviderKeyShape(provider, key)
}

// StoreProviderKey exposes storeProviderKey.
func StoreProviderKey(provider, key string) (string, error) { return storeProviderKey(provider, key) }

// ProviderEnvKeys exposes the providerEnvKeys map (read-only use).
func ProviderEnvKeys() map[string]string { return providerEnvKeys }

// ProviderNames exposes the providerNames list (read-only use).
func ProviderNames() []string { return providerNames }

// ParseRepoConfig exposes parseRepoConfig; callers read values through
// RepoConfigValue because the struct fields stay unexported.
func ParseRepoConfig(path string) (*repoConfig, error) { return parseRepoConfig(path) }

// RepoConfigValue exposes one value key of a parsed repo config.
func RepoConfigValue(cfg *repoConfig, key string) string {
	if cfg == nil {
		return ""
	}
	return cfg.values[key]
}

// ApplyRepoConfigKnobs exposes applyRepoConfigKnobs.
func ApplyRepoConfigKnobs(root, provider, model string) (bool, error) {
	return applyRepoConfigKnobs(root, provider, model)
}

// SeedRepoConfig exposes seedRepoConfig.
func SeedRepoConfig(root string) (string, error) { return seedRepoConfig(root) }

// SeedRepoConfigCheck exposes seedRepoConfigCheck.
func SeedRepoConfigCheck(root string) (string, error) { return seedRepoConfigCheck(root) }

// SlicesContains exposes slicesContains.
func SlicesContains(list []string, want string) bool { return slicesContains(list, want) }

// LegacyStateRoot exposes legacyStateRoot.
func LegacyStateRoot() string { return legacyStateRoot() }

// StampFile exposes stampFile.
func StampFile(path string) (binaryStamp, error) { return stampFile(path) }

// CadencePhrase exposes cadencePhrase.
func CadencePhrase(n int) string { return cadencePhrase(n) }

// PassUnitPrefix exposes passUnitPrefix.
func PassUnitPrefix(slug string) string { return passUnitPrefix(slug) }

// SandboxValidate exposes sandboxValidate.
func SandboxValidate(v string) error { return sandboxValidate(v) }

// AcquireDrainLock exposes acquireDrainLock.
func AcquireDrainLock(e *Env) (*os.File, error) { return acquireDrainLock(e) }

// LoadRepoConfig exposes the staying Env repo-config loader for the moved
// install tests (issue #1184).
func (e *Env) LoadRepoConfig() { e.loadRepoConfig() }

// RespondNotInstalledLine and RespondRunningLine are the exported forms of
// the env.go respond status strings for the moved install tests (issue
// #1184).
const (
	RespondNotInstalledLine = respondNotInstalledLine
	RespondRunningLine      = respondRunningLine
)

// RepoConfigScaffold exposes the staying factory.toml scaffold const for
// the moved provider tests (issue #1184).
const RepoConfigScaffold = repoConfigScaffold

// ProviderKeysDir exposes the staying provider keys-dir resolver for the
// moved provider tests (issue #1184).
func ProviderKeysDir() (string, error) { return providerKeysDir() }
