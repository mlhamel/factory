package setup

import (
	"bytes"
	"github.com/mlhamel/factory/internal/queue"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The gvisor setup stage tests: consent gates, the privileged install
// pipeline over stub sudo/docker, the daemon.json merge, --check's
// read-only report, and the no-drift rule that keeps the runsc pins
// single-sourced in versions.env. Every leg calls gvisorSetupStage the
// way setup's pass does and asserts step rows, not just text.

const (
	gvisorTestVersion  = "20261205.1"
	gvisorTestVersion2 = "935.1"
)

// gvisorFixtureDigest is the sha512 of the checked-in gvisor tarball
// fixture, computed at run time — the literal lives in the file, not
// here.
func gvisorFixtureDigest(t *testing.T) string {
	t.Helper()
	sum, err := gvisorSHA512(filepath.Join("..", "testdata", "gvisor.tar.bz2"))
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

// gvisorStageScript lays out the pins fixture: an executable
// session-run script under <RepoDir>/docker/ with the versions.env
// beside it — the same relative layout production resolves, and the one
// queue.SandboxRunscPins reads. Parameterized so each leg pins its own pair.
func gvisorStageScript(t *testing.T, e *queue.Env, version, sha string) string {
	t.Helper()
	script := filepath.Join(e.RepoDir, "docker", "session-run.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	versions := `OPENCODE_VERSION="${OPENCODE_VERSION:-9.9.9}"
RUNSC_VERSION="${RUNSC_VERSION:-` + version + `}"
RUNSC_SHA512="${RUNSC_SHA512:-` + sha + `}"
`
	if err := os.WriteFile(filepath.Join(e.RepoDir, "versions.env"), []byte(versions), 0o644); err != nil {
		t.Fatal(err)
	}
	return script
}

// gvisorStageEnv is sandboxEnv with the gvisor knobs on top: the sandbox
// mode, fresh GVISOR_BIN_DIR / GVISOR_DAEMON_JSON redirects, and every
// pin/force env the legs pin themselves. The daemon config's parent
// exists only in the legs that pre-write it — the create branch must
// build it.
func gvisorStageEnv(t *testing.T) (*queue.Env, string, string) {
	t.Helper()
	e := sandboxEnv(t)
	t.Setenv("QUEUE_SANDBOX", "gvisor")
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "")
	t.Setenv("FORCE_GVISOR_RESTART", "")
	t.Setenv("RUNSC_VERSION", "")
	t.Setenv("RUNSC_SHA512", "")
	t.Setenv("STUB_SANDBOX_INFO", "")
	t.Setenv("STUB_SANDBOX_PS", "")
	binDir := filepath.Join(t.TempDir(), "bin")
	daemonJSON := filepath.Join(t.TempDir(), "config", "daemon.json")
	t.Setenv("GVISOR_BIN_DIR", binDir)
	t.Setenv("GVISOR_DAEMON_JSON", daemonJSON)
	return e, binDir, daemonJSON
}

// gvisorPathDir is the stub directory first on the PATH sandboxEnv
// builds — where the legs overwrite the docker stub and install sudo.
func gvisorPathDir(t *testing.T) string {
	t.Helper()
	path := os.Getenv("PATH")
	dir, _, ok := strings.Cut(path, string(os.PathListSeparator))
	if !ok || dir == "" {
		t.Fatalf("no stub dir on PATH: %q", path)
	}
	return dir
}

// gvisorSudoStubBody is the escalation the fixture PATH carries: a real
// sudo against the pass's own user-writable target paths, with argv
// logged and the docker restart marked in the sentinel (systemctl is
// intercepted — no init system exists in the fixture).
const gvisorSudoStubBody = `
if [ -n "${STUB_GVISOR_LOG:-}" ]; then printf '%s\n' "$*" >> "$STUB_GVISOR_LOG"; fi
case "$1 $2" in
"systemctl restart")
	if [ -n "${STUB_GVISOR_SENTINEL:-}" ]; then touch "$STUB_GVISOR_SENTINEL"; fi
	exit 0
	;;
esac
exec "$@"
`

// gvisorStubSudo installs sudo on the fixture PATH and wires its log and
// restart-sentinel paths; it returns (logPath, sentinelPath).
func gvisorStubSudo(t *testing.T, dir string) (string, string) {
	t.Helper()
	logPath := filepath.Join(dir, "sudo-call.log")
	sentinel := filepath.Join(dir, "restart-sentinel")
	t.Setenv("STUB_GVISOR_LOG", logPath)
	t.Setenv("STUB_GVISOR_SENTINEL", sentinel)
	stubBin(t, gvisorPathDir(t), "sudo", gvisorSudoStubBody)
	return logPath, sentinel
}

// gvisorDockerStubBody is the sentinel-aware docker stub: info lists
// runsc only once the restart sentinel exists (each side's default is
// overridable), ps -q prints the running-container ids, anything else is
// a loud refusal so a stage change cannot silently skip calls.
const gvisorDockerStubBody = `case "$1" in
info)
	if [ -f "${STUB_GVISOR_SENTINEL:-/nonexistent}" ]; then
		printf '%s\n' "${STUB_SANDBOX_INFO:-version=29.10.1 runtimes=io.containerd.runc.v2 runc runsc}"
	else
		printf '%s\n' "${STUB_SANDBOX_INFO:-version=29.10.1 runtimes=io.containerd.runc.v2 runc}"
	fi
	;;
ps)
	if [ -n "${STUB_SANDBOX_PS:-}" ]; then printf '%s\n' "$STUB_SANDBOX_PS"; else exit 0; fi
	;;
*)
	echo "gvisor docker stub: unexpected argv: $*" >&2
	exit 1
	;;
esac
`

// pinRunscProbe paces the post-restart probe down to a single immediate
// try and restores the production pacing at cleanup.
func pinRunscProbe(t *testing.T) {
	t.Helper()
	tries, interval := runscProbeTries, runscProbeInterval
	runscProbeTries, runscProbeInterval = 1, 0
	t.Cleanup(func() { runscProbeTries, runscProbeInterval = tries, interval })
}

// pinRunscRelease repoints the release URL template at the given base
// (an httptest server) and restores it at cleanup.
func pinRunscRelease(t *testing.T, base string) {
	t.Helper()
	tmpl := queue.RunscReleaseURLTemplate
	queue.RunscReleaseURLTemplate = base + "/release-%s/gvisor.tar.bz2"
	t.Cleanup(func() { queue.RunscReleaseURLTemplate = tmpl })
}

// gvisorReleaseServer serves the checked-in fixture bytes as the
// release tarball.
func gvisorReleaseServer(t *testing.T) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "gvisor.tar.bz2"))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

// wantStep asserts one setup step's verdict: the gvisor name, the state
// and — the actionable half — the exact fix text.
func wantStep(t *testing.T, step setupStep, state setupState, fix string) {
	t.Helper()
	if step.name != "gvisor" {
		t.Errorf("step name = %q, want gvisor", step.name)
	}
	if step.state != state {
		t.Errorf("step state = %q, want %q (fix %q)", step.state, state, step.fix)
	}
	if step.fix != fix {
		t.Errorf("step fix = %q, want %q", step.fix, fix)
	}
}

const gvisorActionFix = "run the manual recipe printed above, or grant the sudo consent and re-run: factory setup"

// assertNothingWritten fails when any of the install targets exists —
// the refused/non-consenting passes must leave the host untouched.
func assertNothingWritten(t *testing.T, binDir, daemonJSON string) {
	t.Helper()
	paths := []string{binDir, runscBinPath(binDir), runscMarkerPath(binDir), daemonJSON}
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("%s must not exist after a pass without consent", path)
		} else if !os.IsNotExist(err) {
			t.Errorf("stat %s: %v", path, err)
		}
	}
}

// wantRecipe asserts every manual-recipe line the stage prints on a
// non-granted failing pass — built from the same pins resolution the
// leg exercises, so the literals live only in the stage.
func wantRecipe(t *testing.T, report string, pins queue.RunscPins, binDir, daemonJSON string) {
	t.Helper()
	for _, line := range gvisorManualRecipe(pins, binDir, daemonJSON) {
		if !strings.Contains(report, line) {
			t.Errorf("report missing recipe line %q:\n%s", line, report)
		}
	}
}

// assertQuiet fails when a --check report carries consent or recipe
// traffic — the read-only pass reports, it never prompts. The consent
// needle is the decision-line prefix, not the bare word: the unaligned
// state line legitimately says "with explicit sudo consent".
func assertQuiet(t *testing.T, report string) {
	t.Helper()
	for _, s := range []string{"gvisor: sudo consent", "manual recipe:"} {
		if strings.Contains(report, s) {
			t.Errorf("check report must stay quiet, found %q:\n%s", s, report)
		}
	}
}

// gvisorTestPins is the pin pair the gvisorStageScript fixture
// resolves to when the RUNSC_* env vars stay empty: file-sourced, the
// production path.
func gvisorTestPins(t *testing.T) queue.RunscPins {
	t.Helper()
	return queue.RunscPins{Version: gvisorTestVersion, Sha512: gvisorFixtureDigest(t)}
}

// TestGvisorSetupStageSkipsNonGvisor: the stage only speaks when the
// queue's sandbox mode actually is gvisor — every other mode is a
// plain skipped row, in both modes of the pass.
func TestGvisorSetupStageSkipsNonGvisor(t *testing.T) {
	e, _, _ := gvisorStageEnv(t)
	t.Setenv("QUEUE_SANDBOX", "docker")

	for _, check := range []bool{false, true} {
		lines, step := gvisorSetupStage(e, check)
		wantStep(t, step, setupSkipped, "")
		sandboxWant(t, strings.Join(lines, "\n"), "gvisor: skipped (sandbox mode is not gvisor)")
	}
}

// TestGvisorSetupCheckReportsUnaligned: --check reads and reports the
// three state findings plus the would-be artifact — no prompt, no
// recipe, no write.
func TestGvisorSetupCheckReportsUnaligned(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))

	lines, step := gvisorSetupStage(e, true)
	wantStep(t, step, setupAbsent,
		"run: factory setup (consent to the sudo install) — or the manual recipe in the setup output")
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: no runsc binary at "+binDir,
		"gvisor: no install marker at "+runscMarkerPath(binDir),
		"gvisor: docker daemon does not list runsc",
		"gvisor: missing runsc "+gvisorTestVersion+" — factory setup would fetch, install and register it with explicit sudo consent",
	)
	assertQuiet(t, report)
	assertNothingWritten(t, binDir, daemonJSON)
}

// TestGvisorSetupPinsUnresolvable: with no session-run script beside
// the checkout the pins cannot resolve — the action-required row
// carries the resolver's own loud message and the restore fix.
func TestGvisorSetupPinsUnresolvable(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	// no docker/session-run.sh under RepoDir and no QUEUE_DOCKER_SCRIPT

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired,
		"restore versions.env (RUNSC_VERSION / RUNSC_SHA512) beside the session-run script's checkout")
	sandboxWant(t, strings.Join(lines, "\n"),
		"gvisor: runsc pins unresolvable: QUEUE_SANDBOX=gvisor requires an executable ",
		" (override with QUEUE_DOCKER_SCRIPT)",
	)
	assertNothingWritten(t, binDir, daemonJSON)
}

// TestGvisorSetupNonTTYStaysSilent: without a terminal the consent
// gate stays closed on both of its disjuncts — no TTY, and the
// FACTORY_SETUP_NO_PROMPTS knob — each a loud, empty-handed stop.
func TestGvisorSetupNonTTYStaysSilent(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	pin := gvisorTestPins(t)
	silent := "gvisor: sudo consent non-interactive — no TTY (or " + noPromptsEnv + " set); nothing written"

	pinSetupIsTTY(t, false)
	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired, gvisorActionFix)
	report := strings.Join(lines, "\n")
	sandboxWant(t, report, silent)
	wantRecipe(t, report, pin, binDir, daemonJSON)
	assertNothingWritten(t, binDir, daemonJSON)

	// the second disjunct: a TTY is there, but the knob is set
	pinSetupHooks(t, nil, nil, true)
	t.Setenv(noPromptsEnv, "1")
	lines, step = gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired, gvisorActionFix)
	report = strings.Join(lines, "\n")
	sandboxWant(t, report, silent)
	assertNothingWritten(t, binDir, daemonJSON)
}

// TestGvisorSetupRefusedConsentWritesNothing: the prompt goes out with
// the pin and the target paths, a "no" stops clean with the manual
// recipe — zero writes, whatever the answer's casing or padding.
func TestGvisorSetupRefusedConsentWritesNothing(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	pin := gvisorTestPins(t)

	for _, answer := range []string{"n\n", "  No \n"} {
		var prompt bytes.Buffer
		answers := promptAnswersFile(t, answer)
		pinSetupHooks(t, answers, &prompt, true)

		lines, step := gvisorSetupStage(e, false)
		wantStep(t, step, setupActionRequired, gvisorActionFix)
		report := strings.Join(lines, "\n")
		sandboxWant(t, report,
			"gvisor: sudo consent asked (install runsc "+gvisorTestVersion+")",
			"gvisor: sudo consent refused — nothing written",
		)
		if got := prompt.String(); got != "install runsc "+gvisorTestVersion+" into "+binDir+" and "+daemonJSON+" via sudo? (y/N): " {
			t.Errorf("prompt = %q", got)
		}
		wantRecipe(t, report, pin, binDir, daemonJSON)
		assertNothingWritten(t, binDir, daemonJSON)
	}
}

// TestGvisorSetupSudoUnavailableStopsClean: consent without an
// escalation is a loud, empty-handed stop before anything is
// downloaded.
func TestGvisorSetupSudoUnavailableStopsClean(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root sees the sudo preflight as always-passing")
	}
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	pin := gvisorTestPins(t)
	wasSudoOnPath := gvisorSudoOnPath
	gvisorSudoOnPath = func() bool { return false }
	t.Cleanup(func() { gvisorSudoOnPath = wasSudoOnPath })
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired, gvisorActionFix)
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: sudo consent asked (install runsc "+gvisorTestVersion+")",
		"gvisor: sudo consent granted — proceeding with the install",
		"gvisor: sudo consent granted, but the escalation is sudo-unavailable — sudo is not on PATH; nothing elevated, nothing written",
	)
	wantRecipe(t, report, pin, binDir, daemonJSON)
	assertNothingWritten(t, binDir, daemonJSON)
}

// TestGvisorSetupShaMismatchStopsClean: a tarball that does not hash
// to the resolved pin never gets installed — loud mismatch, recipe,
// action-required row, zero writes.
func TestGvisorSetupShaMismatchStopsClean(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	gvisorStubSudo(t, gvisorPathDir(t)) // the escalation exists; the digest must fail first
	bad := strings.Repeat("a", 128)
	t.Setenv("RUNSC_SHA512", bad)
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)
	url := srv.URL + "/release-" + gvisorTestVersion + "/gvisor.tar.bz2"

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired, gvisorActionFix)
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: sudo consent granted — proceeding with the install",
		"gvisor: sha512 mismatch for "+url+"; expected "+bad+", got "+gvisorFixtureDigest(t),
	)
	wantRecipe(t, report, queue.RunscPins{Version: gvisorTestVersion, Sha512: bad}, binDir, daemonJSON)
	if strings.Contains(report, "installed runsc") {
		t.Errorf("a mismatched tarball must not be installed:\n%s", report)
	}
	assertNothingWritten(t, binDir, daemonJSON)
}

// TestGvisorSetupGrantedInstallsPinnedRunsc: the full pipeline over a
// real sudo (its `install`/`mkdir` run for user-writable targets, its
// restart is marked in a sentinel the docker stub reads) — consent,
// checksum-verified fetch, privileged installs, companions, the
// created daemon.json, the marker, the restart, the probe, and a fresh
// alignment assessment that says verified.
func TestGvisorSetupGrantedInstallsPinnedRunsc(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	pinRunscProbe(t)
	logPath, _ := gvisorStubSudo(t, gvisorPathDir(t))
	stubBin(t, gvisorPathDir(t), "docker", gvisorDockerStubBody)
	t.Setenv("RUNSC_VERSION", gvisorTestVersion)
	t.Setenv("RUNSC_SHA512", gvisorFixtureDigest(t))
	url := srv.URL + "/release-" + gvisorTestVersion + "/gvisor.tar.bz2"
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupVerified, "")
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: sudo consent asked (install runsc "+gvisorTestVersion+")",
		"gvisor: sudo consent granted — proceeding with the install",
		"gvisor: fetched "+url+" and verified its sha512 against versions.env",
		"gvisor: installed runsc + containerd-shim-runsc-v1 (release-"+gvisorTestVersion+") to "+binDir,
		"gvisor: installed gvisor-bin/ companions to "+binDir+"/gvisor-bin",
		"gvisor: creating "+daemonJSON+" with the runsc runtime",
		"gvisor: restarted docker to activate the runsc runtime",
		"gvisor: docker daemon now offers runsc",
		"gvisor: aligned — runsc release-"+gvisorTestVersion+" installed and registered",
	)
	if data, err := os.ReadFile(runscMarkerPath(binDir)); err != nil || string(data) != "release-"+gvisorTestVersion+"\n" {
		t.Errorf("install marker = %q (%v), want release-%s\\n", data, err, gvisorTestVersion)
	}
	if data, err := os.ReadFile(daemonJSON); err == nil {
		if !strings.Contains(string(data), `"path": "`+binDir+`/runsc"`) {
			t.Errorf("daemon.json missing the runsc path:\n%s", data)
		}
		if !strings.Contains(report, "gvisor: runsc runtime already registered in ") {
			// the create branch's own merge line — only "creating" above
			if !strings.Contains(report, "creating "+daemonJSON) {
				t.Errorf("daemon.json create line missing:\n%s", report)
			}
		}
	} else {
		t.Errorf("daemon.json must exist: %v", err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "gvisor-bin", "gvisor_sentry")); err != nil {
		t.Errorf("gvisor-bin companion: %v", err)
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("sudo log: %v", err)
	}
	for _, call := range []string{"mkdir -p " + binDir, "install -m 0755 ", "install -m 0644 ", "systemctl restart docker"} {
		if !strings.Contains(string(log), call) {
			t.Errorf("sudo log missing %q:\n%s", call, log)
		}
	}
}

// TestGvisorSetupMergePreservesDaemonKeys: an existing daemon.json
// comes out of the merge with the keys not runsc's untouched.
func TestGvisorSetupMergePreservesDaemonKeys(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	pinRunscProbe(t)
	gvisorStubSudo(t, gvisorPathDir(t))
	stubBin(t, gvisorPathDir(t), "docker", gvisorDockerStubBody)
	t.Setenv("RUNSC_VERSION", gvisorTestVersion)
	t.Setenv("RUNSC_SHA512", gvisorFixtureDigest(t))
	if err := os.MkdirAll(filepath.Dir(daemonJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonJSON, []byte(`{"log-level":"warn","runtimes":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupVerified, "")
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: registered runsc runtime in "+daemonJSON,
		"gvisor: restarted docker to activate the runsc runtime",
	)
	if strings.Contains(report, "creating "+daemonJSON) {
		t.Errorf("an existing daemon.json must not be created:\n%s", report)
	}
	data, err := os.ReadFile(daemonJSON)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"log-level": "warn"`) || !strings.Contains(string(data), `"path": "`+binDir+`/runsc"`) {
		t.Errorf("merged daemon.json lost a side:\n%s", data)
	}
}

// TestGvisorSetupReinstallWithoutRestart: the host already registered
// the runtime and offers it — a missing marker is the only miss, so
// the pass reinstalls, stamps the marker and stops without touching
// the daemon.
func TestGvisorSetupReinstallWithoutRestart(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	logPath, _ := gvisorStubSudo(t, gvisorPathDir(t))
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
	if err := os.MkdirAll(filepath.Dir(daemonJSON), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(daemonJSON, []byte(`{"runtimes":{"runsc":{"path":"`+binDir+`/runsc"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// the two binaries, staged by hand — the marker is the missing anchor
	body := "#!/bin/sh\necho release-" + gvisorTestVersion + "\n"
	if err := os.WriteFile(runscBinPath(binDir), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "containerd-shim-runsc-v1"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RUNSC_VERSION", gvisorTestVersion)
	url := srv.URL + "/release-" + gvisorTestVersion + "/gvisor.tar.bz2"
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupVerified, "")
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: fetched "+url+" and verified its sha512 against versions.env",
		"gvisor: runsc runtime already registered in "+daemonJSON,
		"gvisor: docker daemon already offers runsc",
		"gvisor: aligned — runsc release-"+gvisorTestVersion+" installed and registered",
	)
	if strings.Contains(report, "restarted docker") || strings.Contains(report, "creating "+daemonJSON) {
		t.Errorf("an already-registered host must not be restarted or created:\n%s", report)
	}
	if log, err := os.ReadFile(logPath); err == nil && strings.Contains(string(log), "systemctl restart docker") {
		t.Errorf("the daemon restart must not run:\n%s", log)
	}
	if data, err := os.ReadFile(runscMarkerPath(binDir)); err != nil || string(data) != "release-"+gvisorTestVersion+"\n" {
		t.Errorf("install marker = %q (%v), want release-%s\\n", data, err, gvisorTestVersion)
	}
}

// TestGvisorSetupRunningContainersSkipRestart: a daemon carrying
// running containers is never restarted — the already-consented
// install completes, the skip is loud with the drain instruction, and
// the pass ends action-required because runsc is still not offered.
func TestGvisorSetupRunningContainersSkipRestart(t *testing.T) {
	e, binDir, daemonJSON := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	gvisorStubSudo(t, gvisorPathDir(t))
	stubBin(t, gvisorPathDir(t), "docker", gvisorDockerStubBody)
	t.Setenv("STUB_SANDBOX_PS", "c0ffee123 running")
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupActionRequired, gvisorActionFix)
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: docker daemon carries running containers; skipping the restart",
		"gvisor: drain them (or export FORCE_GVISOR_RESTART=1), then re-run to activate runsc",
		"gvisor: the install ran, but the state did not settle — check "+binDir+" and "+daemonJSON,
	)
	if strings.Contains(report, "restarted docker") {
		t.Errorf("a loaded daemon must not be restarted:\n%s", report)
	}
}

// TestGvisorSetupEnvPinsWinOverTheFile: a pre-set RUNSC_VERSION steers
// the whole install while the sha stays single-sourced from
// versions.env — the mixed resolution the sourced file itself honors.
func TestGvisorSetupEnvPinsWinOverTheFile(t *testing.T) {
	e, binDir, _ := gvisorStageEnv(t)
	gvisorStageScript(t, e, gvisorTestVersion, gvisorFixtureDigest(t))
	srv := gvisorReleaseServer(t)
	pinRunscRelease(t, srv.URL)
	pinRunscProbe(t)
	gvisorStubSudo(t, gvisorPathDir(t))
	stubBin(t, gvisorPathDir(t), "docker", gvisorDockerStubBody)
	url := srv.URL + "/release-" + gvisorTestVersion2 + "/gvisor.tar.bz2"
	t.Setenv("RUNSC_VERSION", gvisorTestVersion2)
	pinSetupHooks(t, promptAnswersFile(t, "y\n"), &bytes.Buffer{}, true)

	lines, step := gvisorSetupStage(e, false)
	wantStep(t, step, setupVerified, "")
	report := strings.Join(lines, "\n")
	sandboxWant(t, report,
		"gvisor: fetched "+url+" and verified its sha512 against versions.env",
		"gvisor: installed runsc + containerd-shim-runsc-v1 (release-"+gvisorTestVersion2+") to "+binDir,
		"gvisor: aligned — runsc release-"+gvisorTestVersion2+" installed and registered",
	)
	if data, err := os.ReadFile(runscMarkerPath(binDir)); err != nil || string(data) != "release-"+gvisorTestVersion2+"\n" {
		t.Errorf("install marker = %q (%v), want release-%s\\n", data, err, gvisorTestVersion2)
	}
}

// TestGvisorSetupPinsHaveNoDriftedLiterals: the real pins parse out of
// the tracked versions.env and may not appear as literals anywhere else
// in the tree's text — the single-source rule the setup stage and
// gvisor.sh both resolve through (the Go test files are exempt: they
// carry their own fixture pins).
func TestGvisorSetupPinsHaveNoDriftedLiterals(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "versions.env"))
	if err != nil {
		t.Fatal(err)
	}
	vm := queue.VersionsEnvRunscVersionRe.FindSubmatch(data)
	sm := queue.VersionsEnvRunscSha512Re.FindSubmatch(data)
	if vm == nil || sm == nil {
		t.Fatal("versions.env lost the ${RUNSC_*:-...} defaults")
	}
	version, sha512 := string(vm[1]), string(sm[1])

	// pruned dirs: git/host-session state, the built binary, the
	// node/npm trees, and the test trees (Go test files are skipped by
	// name below).
	skip := map[string]bool{
		".git": true, ".github": true, ".opencode": true, ".oc-xdg": true,
		"build": true, "node_modules": true, "test": true, "eval": true,
	}
	err = filepath.WalkDir(filepath.Join("..", "..", ".."), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), "_test.go") || d.Name() == "versions.env" {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if bytes.IndexByte(body, 0) >= 0 {
			return nil // binary data — fixtures, images
		}
		text := string(body)
		for _, literal := range []string{version, sha512} {
			if strings.Contains(text, literal) {
				t.Errorf("runsc pin literal %q drifted into %s (versions.env is the only source)", literal, path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
}
