package setup

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
)

//go:embed templates/opencode-queue@.service templates/opencode-queue@.timer templates/opencode-queue-respond@.service templates/opencode-queue-rollup@.service templates/opencode-queue-rollup@.timer templates/opencode-tokens@.service templates/opencode-tokens@.timer
var unitTemplates embed.FS

// Unit template names — the systemd templated-unit names install
// renders and status resolves. Moved verbatim from the root package's
// config.go const block (#1184 slice 2).
const (
	ServiceTemplateName = "opencode-queue@.service"
	TimerTemplateName   = "opencode-queue@.timer"
	RespondServiceTempl = "opencode-queue-respond@.service"
	RollupServiceTempl  = "opencode-queue-rollup@.service"
	RollupTimerTempl    = "opencode-queue-rollup@.timer"
	TokensServiceTempl  = "opencode-tokens@.service"
	TokensTimerTempl    = "opencode-tokens@.timer"
)

// Pre-rename unit names (issue #135): only the legacy-removal and
// legacy-status code may spell them — install/uninstall/status use
// them to clear or report the single-repo era layout so users land on
// the per-repo units.
const (
	LegacyServiceName = "opencode-queue-drain.service"
	LegacyTimerName   = "opencode-queue-drain.timer"
)

func templateBytes(name string) ([]byte, error) {
	return unitTemplates.ReadFile(filepath.Join("templates", name))
}

func InstanceServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.service", e.Slug)
}

func InstanceTimerName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.timer", e.Slug)
}

func InstanceRespondServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue-respond@%s.service", e.Slug)
}

func InstanceRollupServiceName(e *Env) string {
	return fmt.Sprintf("opencode-queue-rollup@%s.service", e.Slug)
}

func instanceRollupTimerName(e *Env) string {
	return fmt.Sprintf("opencode-queue-rollup@%s.timer", e.Slug)
}

func InstanceTokensServiceName(e *Env) string {
	return fmt.Sprintf("opencode-tokens@%s.service", e.Slug)
}

func InstanceTokensTimerName(e *Env) string {
	return fmt.Sprintf("opencode-tokens@%s.timer", e.Slug)
}

func InstanceEnvName(e *Env) string {
	return fmt.Sprintf("opencode-queue@%s.env", e.Slug)
}

var envFileKnobs = []string{
	"QUEUE_DEFAULT_BRANCH",
	"QUEUE_LABEL_READY",
	"QUEUE_LABEL_WORKING",
	"QUEUE_LABEL_DONE",
	"QUEUE_LABEL_NEEDS_HUMAN",
	"QUEUE_LABEL_BLOCKED",
	"QUEUE_WATCH_SECONDS",
	"QUEUE_CONFLICT_MAX_ATTEMPTS",
	"QUEUE_CI_MAX_ATTEMPTS",
	"QUEUE_STALL_SECONDS",
	"QUEUE_STALL_MAX_ATTEMPTS",
	"QUEUE_SIGNALS",
	"QUEUE_LABEL_TRIAGE",
	"QUEUE_SANDBOX",
	"QUEUE_DOCKER_SCRIPT",
	"QUEUE_DOCKER_CPUS",
	"QUEUE_DOCKER_MEMORY",
	"QUEUE_DOCKER_PIDS",
	"QUEUE_DOCKER_IMAGE",
	"QUEUE_DOCKER_NETWORK",
	"QUEUE_DOCKER_RUNTIME",
	"QUEUE_EGRESS_ALLOW_HOSTS",
	"QUEUE_TIMER_INTERVAL",
}

// sandboxInstallPreflight verifies — before the env file renders a
// gvisor mode — that the docker daemon can actually run one (#699).
// The same `docker info` query SandboxCheck runs feeds the same
// runtime-registry check `docker run --runtime` consults, and a
// missing runsc dies the install loudly with the manual fix — never a
// silent downgrade to a drainer whose first sandboxed session dies.
// docker mode and the empty host mode install without a daemon check;
// an unknown value dies through SandboxValidate, whatever the daemon.
func sandboxInstallPreflight(sandbox string) error {
	if err := SandboxValidate(sandbox); err != nil {
		return err
	}
	if sandbox != "gvisor" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, stderr, err := DockerRun(ctx, "info", "--format",
		"version={{.ServerVersion}} runtimes={{range $name, $_ := .Runtimes}}{{$name}} {{end}}")
	switch {
	case err != nil && ExecNotFound(err):
		return fmt.Errorf("queue: the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs docker:\n" +
			"queue:   docker not on PATH\n" +
			"queue: install docker (docs/queue-docker.md), then re-run: factory install\n" +
			"queue: to install without gvisor: export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker, then re-run: factory install\n")
	case err != nil:
		return fmt.Errorf("queue: the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs the docker daemon:\n"+
			"queue:   %s\n"+
			"queue: start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST, then re-run: factory install\n"+
			"queue: to install without gvisor: export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker, then re-run: factory install\n", stderr)
	}
	_, runtimesLine, _ := strings.Cut(strings.TrimSpace(out), " runtimes=")
	runtimes := strings.Fields(runtimesLine)
	effective := strings.TrimSpace(os.Getenv("QUEUE_DOCKER_RUNTIME"))
	if effective == "" {
		effective = "runsc"
	}
	if slices.Contains(runtimes, effective) {
		return nil
	}
	if effective == "runsc" {
		return fmt.Errorf(
			"queue: the gvisor mode (the install default, or explicit QUEUE_SANDBOX=gvisor) needs the runsc runtime registered in the docker daemon (found: %s):\nqueue: %s\nqueue: \nqueue: re-run: factory install once the daemon runs runsc — or export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker, then re-run: factory install\n",
			strings.Join(runtimes, ", "), sandboxRunscFix(runscPinMissing))
	}
	return fmt.Errorf(
		"queue: QUEUE_SANDBOX=gvisor with QUEUE_DOCKER_RUNTIME=%s needs that runtime registered in the docker daemon (found: %s):\nqueue: install and register it in /etc/docker/daemon.json, then systemctl restart docker (drain first: production containers run on this daemon)\nqueue: \nqueue: re-run: factory install once it is registered — or export QUEUE_SANDBOX= (host, no sandbox) or QUEUE_SANDBOX=docker, then re-run: factory install\n",
		effective, strings.Join(runtimes, ", "))
}

// EnvBinStampKey carries the identity of the binary that rendered the
// env file (#726): after an upgrade the installed units keep executing
// the file their ExecStart names while the env file still encodes the
// old binary's assumptions. Status compares this stamp against the
// file on disk and warns — it never repairs; the heal is the
// re-install command the warning names.
const EnvBinStampKey = "FACTORY_BIN_STAMP"

// FormatBinaryStamp renders the stamp as `path inode size mtime-sec
// mtime-nsec`: the four numbers trail the path so a path containing
// spaces survives the env-file round trip — the reader cuts the
// numbers from the right and keeps the rest.
func FormatBinaryStamp(s BinaryStamp) string {
	sec, nsec := s.MtimeParts()
	return fmt.Sprintf("%s %d %d %d %d", s.Path, s.Inode, s.Size, sec, nsec)
}

func previousEnvFileKnobs(path string) map[string]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	allowed := make(map[string]bool, len(envFileKnobs))
	for _, key := range envFileKnobs {
		allowed[key] = true
	}
	out := make(map[string]string)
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
		value = strings.TrimSpace(value)
		if key == "" || value == "" || !allowed[key] {
			continue
		}
		out[key] = value
	}
	return out
}

func writeEnvFile(e *Env, path, repo, repoDir, self string) (keptLines []string, err error) {
	preserved := previousEnvFileKnobs(path)
	env, set := os.LookupEnv("QUEUE_SANDBOX")
	env = strings.TrimSpace(env)
	// #699: an unset QUEUE_SANDBOX adopts gvisor as the install-time
	// sandbox default; a set-but-empty value keeps dropping from the
	// file — the explicit host opt-out — and any other value renders
	// as-is. The preflight runs on the very value that is about to be
	// written, at this single choke point both Install and
	// RespondInstall regeneration funnel through, so a re-install can
	// neither arm nor re-arm a gvisor env file the daemon cannot run.
	render := env
	if !set {
		render = preserved["QUEUE_SANDBOX"]
		if render == "" {
			render = "gvisor"
		}
	}
	if err := sandboxInstallPreflight(render); err != nil {
		return nil, err
	}
	lines := []string{
		"# EnvironmentFile for systemd unit opencode-queue@" + e.Slug,
		"# Regenerated by every run of: factory install",
		"QUEUE_REPO=" + repo,
		"QUEUE_REPO_DIR=" + repoDir,
	}
	for _, key := range envFileKnobs {
		if key == "QUEUE_SANDBOX" {
			if render != "" {
				if !set && preserved["QUEUE_SANDBOX"] != "" {
					keptLines = append(keptLines, key+"="+render)
				}
				lines = append(lines, key+"="+render)
			}
			continue
		}
		value, knobSet := os.LookupEnv(key)
		value = strings.TrimSpace(value)
		if knobSet && value != "" {
			lines = append(lines, key+"="+value)
			continue
		}
		if knobSet {
			continue
		}
		if value, ok := preserved[key]; ok {
			keptLines = append(keptLines, key+"="+value)
			lines = append(lines, key+"="+value)
		}
	}
	// #726: stamp the rendering binary, best-effort — a failed stat
	// still renders the env file, just unstamped, and the status-side
	// drift check stays quiet on a file without a stamp.
	if self != "" {
		if stamp, err := StampFile(self); err == nil {
			lines = append(lines, EnvBinStampKey+"="+FormatBinaryStamp(stamp))
		}
	}
	return keptLines, os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func keptKnobsNote(kept []string) string {
	if len(kept) == 0 {
		return ""
	}
	sort.Strings(kept)
	return "queue: kept from the previous env file: " + strings.Join(kept, ", ") + "\n"
}

func renderUnit(src []byte, root, self, stateRoot, dst string) error {
	rendered := bytes.ReplaceAll(src, []byte("@FACTORY_ROOT@"), []byte(root))
	rendered = bytes.ReplaceAll(rendered, []byte("@SELF_BIN@"), []byte(self))
	rendered = bytes.ReplaceAll(rendered, []byte("@STATE_ROOT@"), []byte(stateRoot))
	return os.WriteFile(dst, rendered, 0o644)
}

// SelfBinary resolves the factory binary performing the install — the
// unit's ExecStart runs it. A symlinked on-PATH install resolves to
// its real file so systemd never chases a link a later cleanup could
// leave dangling.
func SelfBinary() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("cannot resolve the running binary path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

func currentUser() string {
	if user := os.Getenv("USER"); user != "" {
		return user
	}
	return config.Query("id", "-un")
}

func absRepoRoot(e *Env) string {
	root := e.RepoDir
	if !filepath.IsAbs(root) {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	return root
}

func Install(e *Env) (string, string, error) {
	if err := CheckPrereqs(e); err != nil {
		return "", "", err
	}
	if !LookPath("systemctl") {
		return "", "", fmt.Errorf("systemctl not found — the per-repo units cannot be installed; the unit templates ship in the factory checkout (internal/queue/templates)")
	}
	repo, ok := config.RepoSlug(e)
	if !ok {
		return "", "", fmt.Errorf("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}
	sp := spinner.Start("installing queue units")
	defer sp.Stop()
	self, err := SelfBinary()
	if err != nil {
		return "", "", err
	}
	if e.Slug == "" {
		e.Slug = config.StateSlug(repo)
	}
	if e.Root == "" {
		e.Root = filepath.Join(config.StateQueueBase(), e.Slug)
	}
	root := absRepoRoot(e)
	for _, dir := range []string{e.UnitDir, e.LogDir, filepath.Dir(e.LockFile), e.Root} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
	}
	// Issue #135: stop the pre-rename timer before anything else so no
	// old-layout pass races the state move, then fold the old state
	// root into the new one, then swap the units. A rename pass in
	// flight during the install is not supported; say so in the output.
	stopLegacyUnits(e)
	migrated := oldLayoutStateExists(e)
	config.MigrateLegacy(e)
	removeLegacyUnitFiles(e)
	for _, unit := range []struct{ template, installed string }{
		{ServiceTemplateName, InstanceServiceName(e)},
		{TimerTemplateName, InstanceTimerName(e)},
		{RollupServiceTempl, InstanceRollupServiceName(e)},
		{RollupTimerTempl, instanceRollupTimerName(e)},
		// Issue #1201: the weekly token-efficiency audit renders here
		// too — one plain install pass keeps every per-repo unit
		// (drainer, respond, rollup, tokens) in step with its template.
		{TokensServiceTempl, InstanceTokensServiceName(e)},
		{TokensTimerTempl, InstanceTokensTimerName(e)},
		// Issue #727: the respond instance renders here too — one
		// plain install pass re-renders it so a drifted ExecStart (a
		// CLI the binary no longer spells, the #718-style crash loop)
		// heals without a `factory respond install` detour. The unit
		// is not enabled from here; a previously-running loop is
		// aligned below.
		{RespondServiceTempl, InstanceRespondServiceName(e)},
	} {
		data, err := templateBytes(unit.template)
		if err != nil {
			return "", "", err
		}
		// Only the timer template carries @INTERVAL_MIN@ (#679); the
		// other four render unchanged. Unset, the effective cadence is
		// the built-in 1.
		data = bytes.ReplaceAll(data, []byte("@INTERVAL_MIN@"), []byte(strconv.Itoa(e.GetTimerIntervalMinutes())))
		if err := renderUnit(data, root, self, e.Root, filepath.Join(e.UnitDir, unit.installed)); err != nil {
			return "", "", err
		}
	}
	kept, err := writeEnvFile(e, filepath.Join(e.UnitDir, InstanceEnvName(e)), repo, root, self)
	if err != nil {
		return "", "", err
	}
	timer := InstanceTimerName(e)
	if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
		return "", "", err
	}
	// Issue #727: a respond loop that was already running keeps the
	// old rendered unit until a restart, so record its running state
	// now and align it after the queue units settle. The check is
	// inert when respond was never installed — is-active answers
	// anything but "active" and nothing restarts — and a loop busy in
	// a response session is skipped with a note by the align helper
	// instead of being killed mid-flight.
	respond := InstanceRespondServiceName(e)
	wasActive := systemctlUnitActive(respond)
	if err := exec.Command("systemctl", "--user", "enable", "--now", timer).Run(); err != nil {
		return "", "", err
	}
	if err := exec.Command("systemctl", "--user", "enable", "--now", instanceRollupTimerName(e)).Run(); err != nil {
		return "", "", err
	}
	if err := exec.Command("systemctl", "--user", "enable", "--now", InstanceTokensTimerName(e)).Run(); err != nil {
		return "", "", err
	}
	out := ""
	if migrated {
		out += fmt.Sprintf(
			"queue: migrated state from %s into %s — locks, worktrees and patches stay at the old location\n"+
				"queue: a rename pass in flight during this migration is not supported; if one was running, re-run: factory install once it exits\n",
			config.LegacyStateRoot(), e.Root)
	}
	out += fmt.Sprintf(
		"queue: installed — the timer dispatches %s, each pass its own systemd-run unit\n"+
			"queue: repo %s, checkout %s, instance %s\n"+
			"queue: watch it: journalctl --user -u '%s' -f\n"+
			"queue: run one pass now: factory run\n"+
			"queue: weekly rollup: %s appends the spend report to %s\n", CadencePhrase(e.GetTimerIntervalMinutes()), repo, root, e.Slug, PassUnitPrefix(e.Slug)+"*.service", instanceRollupTimerName(e), filepath.Join(e.Root, "rollup.log"))
	out += fmt.Sprintf(
		"queue: weekly tokens audit: %s runs one oc-tokens pass over recent sessions, journal-logged\n", InstanceTokensTimerName(e))
	out += keptKnobsNote(kept)
	if wasActive {
		out += alignRespondUnit(e, respond)
	}
	if config.Query("loginctl", "show-user", currentUser(), "-p", "Linger") != "Linger=yes" {
		hint := fmt.Sprintf("queue: note — enable linger so the timer survives logout on this always-on PC:\n"+
			"queue:   sudo loginctl enable-linger \"%s\"\n", currentUser())
		return out, hint, nil
	}
	return out, "", nil
}

// Pre-rename instance names (issue #135): the
// opencode-queue-drain@<instance> templates with their env files and
// the opencode-queue-drain-respond@<instance> services. Only the
// legacy-removal code may spell the old names.
func legacyInstanceFiles(e *Env) []string {
	var out []string
	for _, pattern := range []string{
		"opencode-queue-drain@*.timer",
		"opencode-queue-drain@*.service",
		"opencode-queue-drain@*.env",
		"opencode-queue-drain-respond@*.service",
	} {
		matches, err := filepath.Glob(filepath.Join(e.UnitDir, pattern))
		if err != nil {
			continue
		}
		out = append(out, matches...)
	}
	return out
}

func legacyRespondFiles(e *Env) []string {
	matches, err := filepath.Glob(filepath.Join(e.UnitDir, "opencode-queue-drain-respond@*.service"))
	if err != nil {
		return nil
	}
	return matches
}

// stopLegacyUnits disables the pre-rename units before any state
// move: the non-template single-repo pair and every old per-repo
// instance timer, service and respond service (issue #135).
func stopLegacyUnits(e *Env) {
	if !LookPath("systemctl") {
		return
	}
	_ = exec.Command("systemctl", "--user", "disable", "--now", LegacyTimerName, LegacyServiceName).Run()
	for _, path := range legacyInstanceFiles(e) {
		name := filepath.Base(path)
		if strings.HasSuffix(name, ".timer") || strings.HasSuffix(name, ".service") {
			_ = exec.Command("systemctl", "--user", "disable", "--now", name).Run()
		}
	}
}

// stopPassUnits stops this repo's lingering pass transients (issue
// #636): systemctl accepts a glob, so every dispatched pass dies with
// the units that spawned it.
func stopPassUnits(e *Env) {
	if !LookPath("systemctl") {
		return
	}
	_ = exec.Command("systemctl", "--user", "stop", PassUnitPrefix(e.Slug)+"*.service").Run()
}

func removeLegacyUnitFiles(e *Env) {
	for _, name := range []string{LegacyServiceName, LegacyTimerName} {
		_ = os.Remove(filepath.Join(e.UnitDir, name))
	}
	_ = os.RemoveAll(filepath.Join(e.UnitDir, LegacyServiceName+".d"))
	for _, path := range legacyInstanceFiles(e) {
		_ = os.Remove(path)
	}
}

// removeLegacyRespondUnits disables and deletes the pre-rename
// respond instances only — the drainer's own old units are left for
// `queue install` to migrate (issue #135).
func removeLegacyRespondUnits(e *Env) {
	if LookPath("systemctl") {
		for _, path := range legacyRespondFiles(e) {
			_ = exec.Command("systemctl", "--user", "disable", "--now", filepath.Base(path)).Run()
		}
	}
	for _, path := range legacyRespondFiles(e) {
		_ = os.Remove(path)
	}
}

// oldLayoutStateExists reports whether pre-rename state (issue #135)
// still sits under the old state base — flat in the single-repo era
// or in this repo's old per-repo directory in the template era.
func oldLayoutStateExists(e *Env) bool {
	legacy := config.LegacyStateRoot()
	if legacy == "" || e.Root == "" || e.Slug == "" {
		return false
	}
	for _, path := range []string{
		filepath.Join(legacy, "review-state.json"),
		filepath.Join(legacy, e.Slug, "review-state.json"),
	} {
		if _, err := os.Lstat(path); err == nil {
			return true
		}
	}
	return false
}

func Uninstall(e *Env) (string, error) {
	timer := InstanceTimerName(e)
	removed := []string{LegacyServiceName, LegacyTimerName, InstanceServiceName(e), timer,
		InstanceRollupServiceName(e), instanceRollupTimerName(e),
		InstanceTokensServiceName(e), InstanceTokensTimerName(e)}
	stopLegacyUnits(e)
	stopPassUnits(e)
	for _, name := range removed {
		_ = os.Remove(filepath.Join(e.UnitDir, name))
	}
	// Issue #135: clear the pre-rename @<instance> unit files (with
	// their env files), the non-template drop-in directory and the
	// old respond instances.
	_ = os.RemoveAll(filepath.Join(e.UnitDir, LegacyServiceName+".d"))
	for _, path := range legacyInstanceFiles(e) {
		_ = os.Remove(path)
	}
	removeLegacyRespondUnits(e)
	if LookPath("systemctl") {
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	}
	_ = os.Remove(filepath.Join(e.UnitDir, InstanceEnvName(e)))
	return fmt.Sprintf("queue: removed (logs kept: %s)\n", e.LogDir), nil
}

// RespondInstall installs the respond service: a Type=simple
// queue respond --watch loop for this repo, sharing the
// drainer's env file and lock, logs and state files. Opt-in on top of
// `queue install` — installing it never touches the timer.
func RespondInstall(e *Env) (string, string, error) {
	if err := CheckPrereqs(e); err != nil {
		return "", "", err
	}
	if !LookPath("systemctl") {
		return "", "", fmt.Errorf("systemctl not found — the respond unit cannot be installed; the unit templates ship in the factory checkout (internal/queue/templates)")
	}
	repo, ok := config.RepoSlug(e)
	if !ok {
		return "", "", fmt.Errorf("cannot determine the repo — set QUEUE_REPO=owner/repo")
	}
	self, err := SelfBinary()
	if err != nil {
		return "", "", err
	}
	if e.Slug == "" {
		e.Slug = config.StateSlug(repo)
	}
	root := absRepoRoot(e)
	for _, dir := range []string{e.UnitDir, e.LogDir, filepath.Dir(e.LockFile)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", "", err
		}
	}
	// Issue #135: clear the pre-rename respond units first so no old
	// watch loop holds the old-state locks, then fold the pre-rename
	// state in — this unit shares the drainer's state root.
	removeLegacyRespondUnits(e)
	config.MigrateLegacy(e)
	data, err := templateBytes(RespondServiceTempl)
	if err != nil {
		return "", "", err
	}
	if err := renderUnit(data, root, self, e.Root, filepath.Join(e.UnitDir, InstanceRespondServiceName(e))); err != nil {
		return "", "", err
	}
	kept, err := writeEnvFile(e, filepath.Join(e.UnitDir, InstanceEnvName(e)), repo, root, self)
	if err != nil {
		return "", "", err
	}
	if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
		return "", "", err
	}
	respond := InstanceRespondServiceName(e)
	wasActive := systemctlUnitActive(respond)
	if err := exec.Command("systemctl", "--user", "enable", "--now", respond).Run(); err != nil {
		return "", "", err
	}
	out := fmt.Sprintf(
		"queue respond: installed — one listen pass every %d seconds\n"+
			"queue respond: repo %s, checkout %s, instance %s\n"+
			"queue respond: watch it: journalctl --user -u %s -f\n", e.GetWatchSeconds(), repo, root, e.Slug, respond)
	out += keptKnobsNote(kept)
	if wasActive {
		out += alignRespondUnit(e, respond)
	}
	if config.Query("loginctl", "show-user", currentUser(), "-p", "Linger") != "Linger=yes" {
		hint := fmt.Sprintf("queue respond: note — enable linger so the service survives logout on this always-on PC:\n"+
			"queue respond:   sudo loginctl enable-linger \"%s\"\n", currentUser())
		return out, hint, nil
	}
	return out, "", nil
}

var errQueueBusy = errors.New("queue is busy — a response session may be in flight")

// systemctlUnitActive reports whether a user unit is active, false
// whenever systemd cannot answer — the restart paths below only fire
// on affirmative "active" answers.
func systemctlUnitActive(unit string) bool {
	out, err := exec.Command("systemctl", "--user", "is-active", unit).Output()
	return err == nil && strings.TrimSpace(string(out)) == "active"
}

// unitFileNames lists the eight per-repo artifacts Install renders into
// UnitDir: the seven instance units plus the env file feeding them —
// the file set both the setup report row (#746) and the --check line
// verify.
func unitFileNames(e *Env) []string {
	return []string{
		InstanceServiceName(e),
		InstanceTimerName(e),
		InstanceRespondServiceName(e),
		InstanceRollupServiceName(e),
		instanceRollupTimerName(e),
		InstanceTokensServiceName(e),
		InstanceTokensTimerName(e),
		InstanceEnvName(e),
	}
}

// missingUnitFiles returns the unit artifacts absent from UnitDir,
// statting only — Install never runs so the decision travels with the
// setup report even in write mode.
func missingUnitFiles(e *Env) []string {
	var missing []string
	for _, name := range unitFileNames(e) {
		if _, err := os.Stat(filepath.Join(e.UnitDir, name)); os.IsNotExist(err) {
			missing = append(missing, name)
		}
	}
	return missing
}

// checkUnits is the setup --check units step (#746): report the absent
// artifacts and the not-running timer a full factory install would fix,
// never running Install itself.
func checkUnits(e *Env) (string, setupStep) {
	if missing := missingUnitFiles(e); len(missing) > 0 {
		return "units: absent (" + strings.Join(missing, ", ") + ")" +
				" — factory install would render them (--check)",
			setupStep{"units", setupAbsent, "run: factory install"}
	}
	timer := InstanceTimerName(e)
	if !systemctlUnitActive(timer) {
		return "units: timer " + timer + " not active — factory install would enable the drainer (--check)",
			setupStep{"units", setupActionRequired, "run: factory install"}
	}
	// Issue #1201: the --check line reports the tokens timer read-only
	// alongside the drain timer, so a missed audit pass is visible
	// without running Install.
	tokens := InstanceTokensTimerName(e)
	if !systemctlUnitActive(tokens) {
		return "units: tokens timer " + tokens + " not active — factory install would enable the audit (--check)",
			setupStep{"units", setupActionRequired, "run: factory install"}
	}
	return fmt.Sprintf("units: all %d present", len(unitFileNames(e))), setupStep{"units", setupVerified, ""}
}

// RespondRestart restarts every running opencode-queue-respond@<slug>
// service so a freshly installed factory binary takes effect without a
// manual systemctl restart (issue #511). A unit is restarted only when
// its queue is provably idle — the drain lock, every slot lock and the
// respond lock are free — so a response session in flight is never
// killed; a busy queue is skipped with a note and the watch loop swaps
// itself to the new binary between ticks. The command never fails:
// systemd absent or nothing running only prints a note and exits 0, so
// `make install` can call it unconditionally.
func RespondRestart(e *Env) (string, string, error) {
	if !LookPath("systemctl") {
		return "queue respond: systemctl not found — no systemd, nothing to restart\n", "", nil
	}
	units, err := activeRespondUnits()
	if err != nil {
		return fmt.Sprintf("queue respond: WARNING — cannot list the respond units (%v), nothing restarted\n", err), "", nil
	}
	if len(units) == 0 {
		return "queue respond: the respond service is not running — nothing to restart\n", "", nil
	}
	var b strings.Builder
	for _, unit := range units {
		b.WriteString(alignRespondUnit(e, unit))
	}
	return b.String(), "", nil
}

// activeRespondUnits lists the running respond instances via
// systemctl's glob pattern; every line's first word is a unit name.
func activeRespondUnits() ([]string, error) {
	out, err := exec.Command("systemctl", "--user", "list-units", "--type=service", "--no-legend", "--plain", "opencode-queue-respond@*.service").Output()
	if err != nil {
		return nil, err
	}
	var units []string
	for _, line := range strings.Split(string(out), "\n") {
		name := strings.TrimSpace(line)
		if i := strings.IndexAny(name, " \t"); i >= 0 {
			name = name[:i]
		}
		if name == "" || !strings.HasPrefix(name, "opencode-queue-respond@") || !strings.HasSuffix(name, ".service") {
			continue
		}
		units = append(units, name)
	}
	return units, nil
}

// RespondUnitSlug extracts the state slug from an instance unit name:
// opencode-queue-respond@owner--repo.service becomes owner--repo, the
// dir under ~/.local/share/factory/queue holding that queue's locks.
func RespondUnitSlug(unit string) string {
	const prefix = "opencode-queue-respond@"
	if !strings.HasPrefix(unit, prefix) {
		return ""
	}
	s := strings.TrimSuffix(strings.TrimPrefix(unit, prefix), ".service")
	if s == "" || strings.ContainsAny(s, "/\\") || strings.Contains(s, "..") {
		return ""
	}
	return s
}

// guardRespondQueue takes the slug's drain lock, every slot lock and
// the respond lock without ever blocking. Holding all of them spans
// the restart: a tick claims only under the drain lock, sessions run
// one per slot lock, a response session one under the respond lock, so
// with the locks held the loop can neither start nor drift into
// starting a session while the service restarts underneath it.
func guardRespondQueue(e *Env) ([]*os.File, error) {
	var held []*os.File
	closeHeld := func() {
		for _, lock := range held {
			lock.Close()
		}
	}
	lock, err := AcquireDrainLock(e)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, errQueueBusy
	}
	held = append(held, lock)
	for i := 0; i < e.GetEffectiveMaxParallel(); i++ {
		lock, err := e.AcquireSlotLock(i)
		if err != nil {
			closeHeld()
			return nil, err
		}
		if lock == nil {
			closeHeld()
			return nil, errQueueBusy
		}
		held = append(held, lock)
	}
	lock, err = e.AcquireRespondLock()
	if err != nil {
		closeHeld()
		return nil, err
	}
	if lock == nil {
		closeHeld()
		return nil, errQueueBusy
	}
	held = append(held, lock)
	return held, nil
}

// alignRespondUnit restarts one respond instance. The locks stay held
// across the restart; the freshly started loop merely finds them busy
// for a moment and skips that first tick.
func alignRespondUnit(e *Env, unit string) string {
	slug := RespondUnitSlug(unit)
	if slug == "" {
		return fmt.Sprintf("queue respond: aligning %s skipped — cannot derive the queue state dir from the unit name\n", unit)
	}
	lockEnv := &Env{
		LockFile:    filepath.Join(config.StateQueueBase(), slug, "queue.lock"),
		MaxParallel: os.Getenv("QUEUE_MAX_PARALLEL"),
	}
	locks, err := guardRespondQueue(lockEnv)
	if err != nil {
		if errors.Is(err, errQueueBusy) {
			return fmt.Sprintf("queue respond: aligning %s skipped — a response session is in flight; the watch loop swaps itself to the new binary between ticks\n", unit)
		}
		return fmt.Sprintf("queue respond: WARNING — %s not restarted (%v)\n", unit, err)
	}
	defer func() {
		for _, lock := range locks {
			lock.Close()
		}
	}()
	if err := exec.Command("systemctl", "--user", "restart", unit).Run(); err != nil {
		return fmt.Sprintf("queue respond: WARNING — %s did not restart (%v)\n", unit, err)
	}
	return fmt.Sprintf("queue respond: aligning %s — the queue is idle, restarting the service on the new binary (issue #511)\n", unit)
}

// RespondUninstall removes the respond service only — the drainer's
// units and env file stay as they are.
func RespondUninstall(e *Env) (string, error) {
	respond := InstanceRespondServiceName(e)
	// Issue #135: the pre-rename respond instances go too.
	removeLegacyRespondUnits(e)
	if LookPath("systemctl") {
		_ = exec.Command("systemctl", "--user", "disable", "--now", respond).Run()
		_ = os.Remove(filepath.Join(e.UnitDir, respond))
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	} else {
		_ = os.Remove(filepath.Join(e.UnitDir, respond))
	}
	return "queue respond: removed (the drainer's units and env file are kept)\n", nil
}
