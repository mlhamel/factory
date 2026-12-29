package setup

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
	"github.com/mlhamel/factory/internal/testgh"
	"github.com/mlhamel/factory/internal/theme"
)

// Test fixture helpers shared by the moved setup tests — package-local
// copies of the root queue package's fixture_test.go wrappers (#1184
// slice 2): the setup tests outlive the root file they used to share.

func stubGh(t *testing.T, dir string) {
	testgh.StubGh(t, dir)
}

func stubBin(t *testing.T, dir, name, body string) {
	testgh.StubBin(t, dir, name, body)
}

// -- verbatim package-local copies of the root queue package's test

// fixtures (fixture_test.go / sandbox_test.go / restart_test.go /

// status_hud_test.go) that the moved setup tests still reach for

// (#1184 slice 2): the setup package cannot import the root queue

// package, so the helpers ride along; the root tests keep their

// originals.

const tokenStubBody = `if [ "$1" = "token" ]; then
  if [ -n "$GH_STUB_TOKEN_LOG" ]; then echo "$*" >> "$GH_STUB_TOKEN_LOG"; fi
  rc="${GH_STUB_TOKEN_RC:-0}"
  if [ "$rc" != "0" ]; then
    echo "gh-app-token: ERROR: ${GH_STUB_TOKEN_ERR:-stub token failure}" >&2
    exit "$rc"
  fi
  printf 'v1.stub-installation-token\n'
  exit 0
fi
if [ "$1" != "gh" ]; then
  echo "stub: expected first arg gh or token, got: $*" >&2
  exit 9
fi
shift
exec gh "$@"`

const systemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

const systemctlRestartStubBody = `if [ -n "$SYSTEMCTL_STUB_LOG" ]; then printf '%s\n' "$*" >> "$SYSTEMCTL_STUB_LOG"; fi
if [ "$1 $2" = "--user is-active" ]; then
  echo "${SYSTEMCTL_ACTIVE:-inactive}"
  exit 0
fi
if [ "$1 $2" = "--user list-units" ]; then
  printf '%s\n' "${SYSTEMCTL_UNITS:-}"
  exit 0
fi
`

const sandboxDockerStubBody = `if [ -n "${STUB_SANDBOX_LOG:-}" ]; then
	echo "$*" >> "$STUB_SANDBOX_LOG"
fi
case $1 in
info)
	if [ -n "${STUB_SANDBOX_INFO_FAIL:-}" ]; then
		echo "Cannot connect to the Docker daemon at unix:///var/run/docker.sock" >&2
		exit 1
	fi
	echo "${STUB_SANDBOX_INFO:-version=29.10.1 runtimes=io.containerd.runc.v2 runc}"
	;;
image)
	case $3 in
	"${STUB_SANDBOX_NO_IMAGE:-none-such}")
		echo "Error: No such image: $3" >&2
		exit 1
		;;
	esac
	;;
pull)
	if [ -n "${STUB_SANDBOX_PULL_FAIL:-}" ]; then
		echo "${STUB_SANDBOX_PULL_FAIL}" >&2
		exit 1
	fi
	if [ -n "${STUB_SANDBOX_PULL_SLEEP:-}" ]; then
		sleep "${STUB_SANDBOX_PULL_SLEEP}"
	fi
	echo "sha256:stubbed"
	;;
network)
	case $2 in
	inspect) echo "${STUB_SANDBOX_GW:-127.0.0.1}" ;;
	esac
	;;
run)
	case $* in
	*" --rm hello-world")
		# the #805 gvisor proof; a fence-probe run never names
		# hello-world, so the canned report stays theirs
		if [ -n "${STUB_SANDBOX_HELLO_FAIL:-}" ]; then
			echo "runsc: runtime create failed: operation not permitted" >&2
			exit 1
		fi
		echo "Hello from Docker!"
		;;
	*)
		printf '%s\n' "${STUB_SANDBOX_RUN:-example=403
github=200
ollama=101 rc=0}"
		;;
	esac
	;;
create)
	# the #1053 marker probe: argv is create --name <probe> <tag>
	echo "stubbed-container-id"
	;;
cp)
	# 'docker cp <probe>:/etc/queue-image-build-<pin> -': serve the
	# staged marker for exactly the pin the probe asked for, through a
	# real tar; a missing file dies with docker cp's own not-found line,
	# the same failure the #1053 gate must act on. The :? guard makes any
	# present-path preflight that forgot to stage a marker dir die here,
	# loudly, instead of quietly passing with an empty stream.
	case $2 in
	*:*/etc/queue-image-build-*)
		marker="${2##*/}"
		if [ -f "${STUB_SANDBOX_MARKER_DIR:?}/$marker" ]; then
			tar -cf - -C "${STUB_SANDBOX_MARKER_DIR:?}" "$marker" ||
				{ echo "docker cp stub: tar of $marker failed" >&2; exit 1; }
			exit 0
		fi
		echo "Error: No such container:path: $2" >&2
		exit 1
		;;
	*)
		echo "Error: cp: unexpected probe path in the #1053 gate: $2" >&2
		exit 1
		;;
	esac
	;;
rm)
	# the marker probe's deferred cleanup; nothing to delete, argv is
	# the proof no container outlived the check
	;;
esac`

// infoWithRunsc — the docker info payload with runsc registered, the

// shape the #699 install default preflight verifies.

const infoWithRunsc = "version=29.10.1 runtimes=io.containerd.runc.v2 runc runsc"

// stubPath is the review-fixture harness entry point. The returned dir
// is the PATH that resolves every stub binary; its parent is the env's
// RepoDir/LogDir (drainEnv derives it with filepath.Dir). Two roles,
// two homes — the #413 split, adopted after the single-dir contract
// bit stubOcTokens once:
//
//   - <TempDir>/stubs (the returned dir) holds ONLY executables: the
//     stub files the stub* helpers write (stubGh/stubOpencode/stubBin/
//     stubPgrep/stubTail*, at the dir's root, never subdirectories)
//     and the host-tool passthrough symlinks below.
//   - <TempDir> holds everything else: via drainEnv the env's
//     RepoDir/LogDir/WorktreeDir/LockFile, plus fixture scratch —
//     join those against filepath.Dir(pathDir), never pathDir.
//
// So a stub-dir entry can only ever be an executable, and the old
// bite — mkdir pathDir/opencode/bin failing "not a directory" against
// the opencode stub file, exactly the <RepoDir>/opencode/bin subtree
// the product resolves for the oc-tokens script (review.go) — is
// structurally impossible. A fixture needing a real directory layout
// still builds a standalone t.TempDir() checkout and repoints the env
// (e.RepoDir), as stubOcTokens does.
func stubPath(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "stubs")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// #1053: the docker cp stub behind the build-marker gate serves the
	// marker through a real `tar -cf -` stream, so every PATH-pinned
	// fixture needs a tar alongside the other real binaries.
	for _, name := range []string{"sed", "cat", "jq", "sleep", "mkdir", "grep", "awk", "tar"} {
		src, err := filepath.EvalSymlinks("/usr/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func stubToken(t *testing.T, dir string) string {
	t.Helper()
	tokenPath := filepath.Join(dir, "gh-app-token")
	stubBin(t, dir, "gh-app-token", tokenStubBody)
	return tokenPath
}

func stubRestartSystemctl(t *testing.T, dir string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "systemctl.log")
	stubBin(t, dir, "systemctl", systemctlRestartStubBody)
	t.Setenv("SYSTEMCTL_STUB_LOG", logPath)
	return logPath
}

// containsWholeLine reports whether text contains want as an exact whole
// line — nothing attached on either side. It deliberately does not match
// substrings: when the line's tail varies between runs (a timestamped log
// path, a PID), no fixed want can equal it. Assert the stable prefix of
// such a line with containsFragment instead.
func containsWholeLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

// containsFragment reports whether want appears anywhere in text as a
// substring of a line. Use it when the asserted text is a stable prefix
// whose line tail varies between runs (a timestamped log path); for the
// exact whole-line contract use containsWholeLine. On failure the test's
// Fatalf must show the expected fragment and the actual text.
func containsFragment(text, want string) bool {
	return strings.Contains(text, want)
}

// sandboxEnv builds the preflight's Env over the stub layout: the docker
// stub first on PATH with /usr/bin behind it so the python3 check
// exercises the real interpreter. The QUEUE_* knobs start empty — this
// host is itself a drain host, so inherited QUEUE_* must never leak into
// a fixture; each test pins the knob set it means to exercise.
func sandboxEnv(t *testing.T) *Env {
	t.Helper()
	pathDir := stubPath(t)
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+"/usr/bin")
	for _, key := range SandboxKnobFileKeys {
		t.Setenv(key, "")
	}
	t.Setenv("OPENCODE_VERSION", "")
	t.Setenv("STUB_SANDBOX_LOG", "")
	stubBin(t, pathDir, "docker", sandboxDockerStubBody)
	base := filepath.Dir(pathDir)
	return &Env{
		Repo:    "mlhamel/factory",
		Slug:    "mlhamel--factory",
		RepoDir: base,
		UnitDir: filepath.Join(base, "config", "systemd", "user"),
	}
}

// The provenance the staged marker carries — the tests read the same
// constants the fixture stamps, so an assertion can name the exact
// provenance line a matching build produces (#1053).
var (
	sandboxMarkerSHA  = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	sandboxMarkerDate = "2026-12-21"
)

// sandboxStageMarkerBody writes the marker file the stubbed docker cp
// serves for pin builds (#1053): sandboxStageMarker stamps the recipe
// line the image recipes bake, failure cases stamp a mismatched pin or
// garbage instead. The stub serves the whole docker/ dir by entry name,
// so markers for every staged pin coexist beside the script — and an
// entry the probe asks for that nobody staged dies with docker cp's own
// not-found error, exactly the missing-marker failure the gate acts on.
// The marker's path — <RepoDir>/docker/queue-image-build-<pin>, named
// like the in-image recipe — comes back so assertions can point at it.
func sandboxStageMarkerBody(t *testing.T, e *Env, pin, body string) string {
	t.Helper()
	dir := filepath.Join(e.RepoDir, "docker")
	path := filepath.Join(dir, "queue-image-build-"+pin)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_SANDBOX_MARKER_DIR", dir)
	return path
}

// sandboxStageMarker stamps the parsable recipe line the image recipes
// bake in — pin=<pin> sha=<sha> built=<YYYY-MM-DD> — and points the
// stub's cp at it, so every present-path preflight sees a matching
// marker for the pin it stages.
func sandboxStageMarker(t *testing.T, e *Env, pin string) string {
	t.Helper()
	return sandboxStageMarkerBody(t, e, pin,
		fmt.Sprintf("pin=%s sha=%s built=%s\n", pin, sandboxMarkerSHA, sandboxMarkerDate))
}

// sandboxStageScript lays out the mirror-production fixture: an
// executable session-run script under <RepoDir>/docker/ with the
// versions.env pin right above it — the same relative layout
// sandboxImagePin and the real script consume. The build marker for the
// same pin moves in beside it: a present-path preflight funnels its
// docker cp into the staged file, so a test that never meant to exercise
// the #1053 gate keeps passing with matching provenance on both tags.
func sandboxStageScript(t *testing.T, e *Env, pin string) string {
	t.Helper()
	script := filepath.Join(e.RepoDir, "docker", "session-run.sh")
	if err := os.MkdirAll(filepath.Dir(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	sandboxStageMarker(t, e, pin)
	versions := `OPENCODE_VERSION="${OPENCODE_VERSION:-` + pin + `}"
RUNSC_VERSION="${RUNSC_VERSION:-20261207.3}"
RUNSC_SHA512="${RUNSC_SHA512:-6cad8708a0adcbf4e197749c8e32247f0ece8f9c9871182a96a09f32688aded71b5511fae22e7091d99153d478de6037518b4fffac47f4bd28fa35388914f6b9}"
`
	if err := os.WriteFile(filepath.Join(e.RepoDir, "versions.env"), []byte(versions), 0o644); err != nil {
		t.Fatal(err)
	}
	return script
}

// sandboxWant fails when any of the want strings is missing from the
// report — the tests assert the exact ok/FAIL/fix line prefixes.
func sandboxWant(t *testing.T, report string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(report, s) {
			t.Errorf("report missing %q:\n%s", s, report)
		}
	}
}

// fullHUD stubs the theme probe so a queue test can obtain the full
// steampunk palette without a terminal, restoring it on cleanup.
func fullHUD(t *testing.T) theme.Palette {
	t.Helper()
	orig := theme.Probe
	t.Cleanup(func() { theme.Probe = orig })
	theme.Probe = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	p := theme.For(&bytes.Buffer{})
	if p.Reset == "" {
		t.Fatal("stubbed terminal probe must yield the full palette")
	}
	return p
}

// TestMain wires the queue-facing seams (#1184) to in-package test
// doubles: queue's init assigns the real dispatchers only in the root
// package, so the in-package tests cannot rely on them — a nil seam
// would panic at the first gh probe inside Setup. The bodies below are
// verbatim copies of the root package's gh dispatcher (gh.go) and a
// canned, FAIL-free sandbox report; the real wiring and the
// docker-stub-driven exact sandbox rows stay the root package's tests.
func TestMain(m *testing.M) {
	GhAppFn = testGhApp
	GhAppCombinedFn = testGhAppCombined
	SandboxCheckFn = testSandboxCheck
	os.Exit(m.Run())
}

// testGhApp is queue's GhApp verbatim (gh.go): the plain gh stream with
// gh's stderr folded into the error (the GhApp contract) and the call
// riding e.TraceGhLog.
func testGhApp(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := testGhRun(e, false, args...)
	e.TraceGhLog(args, started, err)
	return out, err
}

// testGhAppCombined is queue's ghAppCombined verbatim (gh.go): the
// combined gh spawn the labels step needs for stderr surfaced verbatim.
func testGhAppCombined(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := testGhRun(e, true, args...)
	e.TraceGhLog(args, started, err)
	return out, err
}

// testGhRun is queue's ghRun verbatim (gh.go): every spawn rides the
// Env's minted installation token — a call never runs on ambient or
// empty credentials — and a 401-class rejection voids the cached token
// for one re-mint retry.
func testGhRun(e *Env, combined bool, args ...string) (string, error) {
	token, err := e.GhAccessToken()
	if err != nil {
		return "", err
	}
	out, err := testGhSpawn(combined, token, args...)
	if err != nil && testGhAuthFailure(combined, out, err) {
		token, err = e.GhRefreshToken()
		if err != nil {
			return "", err
		}
		out, err = testGhSpawn(combined, token, args...)
	}
	return out, err
}

// testGhSpawn is queue's ghSpawn verbatim (gh.go): the plain stream
// attaches gh's stderr to the error, the combined stream already
// carries it in out.
func testGhSpawn(combined bool, token string, args ...string) (string, error) {
	env := testGhChildEnv(token)
	if combined {
		return testRunCombinedEnv(env, "gh", args...)
	}
	out, err := RunOutEnv(env, "gh", args...)
	if err != nil {
		err = config.WithStderr(err)
	}
	return out, err
}

// testGhChildEnv is queue's ghChildEnv verbatim (gh.go): the ambient
// env minus its own token variables (an inherited GH_TOKEN would answer
// gh's credential lookup first) plus GH_TOKEN pointing at the minted
// token.
func testGhChildEnv(token string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch name {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GH_TOKEN="+token)
}

// testRunCombinedEnv is the combined-stream helper the setup package
// has no production use for (exec.go carries the plain stream only):
// one CombinedOutput with a replaced env, trimmed like RunOutEnv.
func testRunCombinedEnv(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

// testGhAuthFailure is queue's ghAuthFailure verbatim (gh.go): only
// the 401 class re-mints — missing permissions and rate limits answer
// 403 and stay unretried.
func testGhAuthFailure(combined bool, out string, err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if combined {
		msg += "\n" + out
	}
	return strings.Contains(msg, "Bad credentials") || strings.Contains(msg, "HTTP 401")
}

// testSandboxCheck stands in for queue's real preflight: a canned,
// FAIL-free report in the exact line shapes the real check renders, so
// sandboxSetupPreflight maps the merged row verified. No staying test
// asserts the report's rows — those assertions (the docker-stub-driven
// ok/fix/FAIL lines) are the root package's tests, wired to the real
// check there.
func testSandboxCheck(e *Env, live, pullMissing bool) (string, error) {
	k := ResolveSandboxKnobs(e)
	var lines []string
	head := "sandbox preflight (QUEUE_SANDBOX=" + k.Sandbox
	if live {
		head += ", --live"
	}
	lines = append(lines, head+")")
	if k.Sandbox == "" {
		lines = append(lines, "ok:   session-run script not needed (host mode: no docker sessions, so no script, images or egress fence to check)")
		lines = append(lines, "ok:   QUEUE_SANDBOX knob value (empty — sessions run on the host)")
	} else {
		lines = append(lines, "ok:   session-run script available")
		lines = append(lines, "ok:   QUEUE_SANDBOX knob value: "+k.Sandbox)
	}
	if p, err := exec.LookPath("python3"); err == nil {
		lines = append(lines, "ok:   python3 on the host ("+p+")")
	}
	return strings.Join(lines, "\n") + "\n", nil
}
