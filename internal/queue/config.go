package queue

import (
	"os"

	"github.com/mlhamel/factory/internal/queue/config"
)

// Shims for the moved configuration surface (#1183): the definitions
// live in internal/queue/config now; queue keeps its call-site names
// through type aliases, tiny wrappers and re-declared consts. No
// behavior lives here.

type Env = config.Env

type Labels = config.Labels

type DieError = config.DieError

type GhMintError = config.GhMintError

// limiterHoldNote is the pass-side limiter hold (#1218): the state and
// gate live in config now; the drain loop's call-site name unchanged.
func limiterHoldNote(e *Env) (bool, string) { return config.LimiterHoldNote(e) }

// appRateLimited classifies a die as the installation's rate-limit
// window (the fold-side name of config.AppRateLimited).
func appRateLimited(msg string) (string, bool) { return config.AppRateLimited(msg) }

const FactoryTomlName = config.FactoryTomlName

const RepoConfigScaffold = config.RepoConfigScaffold

func QueueConfig(e *Env) (string, error) {
	return config.QueueConfig(e)
}

func StateSlug(repo string) string {
	return config.StateSlug(repo)
}

func FromEnv() *Env {
	return config.FromEnv()
}

func WithTarget(repo, dir string) *Env {
	return config.WithTarget(repo, dir)
}

func MigrateLegacy(e *Env) {
	config.MigrateLegacy(e)
}

func Home() string {
	return config.Home()
}

// Exec trio (#1183): the process helpers moved to config; queue call
// sites keep the bare call forms.

func runOut(name string, args ...string) (string, error) {
	return config.RunOut(name, args...)
}

func withStderr(err error) error {
	return config.WithStderr(err)
}

func executable(path string) bool {
	return config.Executable(path)
}

func query(name string, args ...string) string {
	return config.Query(name, args...)
}

func RepoSlug(e *Env) (string, bool) {
	return config.RepoSlug(e)
}

func flockExclusiveNB(f *os.File) error {
	return config.FlockExclusiveNB(f)
}

func sandboxDockerScript(e *Env, sandbox, script string) (string, error) {
	return config.SandboxDockerScript(e, sandbox, script)
}

func sandboxImagePin(scriptPath string) (string, error) {
	return config.SandboxImagePin(scriptPath)
}

// Log-name helpers (#1183) — queue call sites keep the unprefixed
// names.

func logStamp(path string) string {
	return config.LogStamp(path)
}

func pickNewestLog(paths []string) string {
	return config.PickNewestLog(paths)
}

func newestLogInDir(e *Env, n string) string {
	return config.NewestLogInDir(e, n)
}

func logIssueNumber(name string) (int, bool) {
	return config.LogIssueNumber(name)
}

var passLogName = config.PassLogName

// Install/status surface consts — carved back verbatim: only
// queue-side install and status render them (#1183).

const (
	serviceTemplateName = "opencode-queue@.service"
	timerTemplateName   = "opencode-queue@.timer"
	respondServiceTempl = "opencode-queue-respond@.service"
	rollupServiceTempl  = "opencode-queue-rollup@.service"
	rollupTimerTempl    = "opencode-queue-rollup@.timer"
)

const (
	notInstalledLine = "queue: not installed — re-run: factory install"
	notRunningLine   = "queue: not running — re-run: factory install"
	runningLine      = "queue: running (a pass every 1 minute)"

	legacyRunningLine    = "queue: running (legacy single-repo layout) — re-run: factory install to migrate to per-repo units"
	legacyNotRunningLine = "queue: not running (legacy single-repo layout) — re-run: factory install to migrate to per-repo units"

	respondNotInstalledLine = "queue respond: not installed — re-run: factory respond install"
	respondNotRunningLine   = "queue respond: not running — re-run: factory respond install"
	respondRunningLine      = "queue respond: running (a listen pass ~every 60 seconds)"
)

// Lock-path and stall consts (#1183).

const (
	slotDirPrefix      = config.SlotDirPrefix
	respondWorktreeDir = config.RespondWorktreeDir

	stallSecondsDefault = config.StallSecondsDefault
)
