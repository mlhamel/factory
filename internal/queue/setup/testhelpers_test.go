package setup

// Test helpers duplicated locally from the queue package's *_test.go files
// for the issue #1184 pure move: the staying tests never import setup, so
// the moved tests carry package-local copies. Where a copy touches staying
// package state it goes through the queue.* exports the move added.
// The two stub-body consts are verbatim copies of the staying originals.

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/testgh"
	"github.com/mlhamel/factory/internal/theme"
)

const systemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

// sandboxDockerStubBody steers the preflight's docker calls by
// subcommand: `docker info` output from STUB_SANDBOX_INFO, image inspect
// failing exactly for the tag in STUB_SANDBOX_NO_IMAGE, `docker pull`
// failing with the message in STUB_SANDBOX_PULL_FAIL (and sleeping for
// STUB_SANDBOX_PULL_SLEEP seconds, the #723 pull-timeout case), the
// fence network's gateway from STUB_SANDBOX_GW and the probe container's
// curl report from STUB_SANDBOX_RUN, the #805 WSL2 gvisor proof —
// `docker run --runtime=<rt> --rm hello-world` — failing with the
// message in STUB_SANDBOX_HELLO_FAIL, and the #1053 marker read-out
// (docker create / docker cp … - / docker rm): create echoes a container
// id and rm is a recorded no-op, while cp serves the staged marker file
// named by the probe path out of STUB_SANDBOX_MARKER_DIR through a real
// tar, a missing file dying with docker cp's own not-found line — the
// missing-marker case itself. Every argv lands in $STUB_SANDBOX_LOG.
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

func stubBin(t *testing.T, dir, name, body string) {
	testgh.StubBin(t, dir, name, body)
}

func stubGh(t *testing.T, dir string) {
	testgh.StubGh(t, dir)
}

func stubToken(t *testing.T, dir string) string {
	t.Helper()
	tokenPath := filepath.Join(dir, "gh-app-token")
	stubBin(t, dir, "gh-app-token", tokenStubBody)
	return tokenPath
}

func containsWholeLine(text, want string) bool {
	for _, line := range strings.Split(text, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

func containsFragment(text, want string) bool {
	return strings.Contains(text, want)
}

func envLog(t *testing.T, name string) (string, error) {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(name))
	return string(data), err
}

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

func stampedEnvFixture(t *testing.T, e *queue.Env, fakeBin string) {
	t.Helper()
	stamp, err := queue.StampFile(fakeBin)
	if err != nil {
		t.Fatal(err)
	}
	body := "# EnvironmentFile for systemd unit " + queue.InstanceEnvName(e) + "\n" +
		"QUEUE_REPO=mlhamel/factory\n" +
		queue.EnvBinStampKey + "=" + queue.FormatBinaryStamp(stamp) + "\n"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, queue.InstanceEnvName(e)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func formerBinary(t *testing.T) string {
	t.Helper()
	fakeBin := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(fakeBin, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakeBin
}

func sandboxEnv(t *testing.T) *queue.Env {
	t.Helper()
	pathDir := stubPath(t)
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+"/usr/bin")
	for _, key := range []string{"QUEUE_SANDBOX", "QUEUE_DOCKER_SCRIPT", "QUEUE_DOCKER_IMAGE", "QUEUE_DOCKER_RUNTIME"} {
		t.Setenv(key, "")
	}
	t.Setenv("OPENCODE_VERSION", "")
	t.Setenv("STUB_SANDBOX_LOG", "")
	stubBin(t, pathDir, "docker", sandboxDockerStubBody)
	base := filepath.Dir(pathDir)
	return &queue.Env{
		Repo:    "mlhamel/factory",
		Slug:    "mlhamel--factory",
		RepoDir: base,
		UnitDir: filepath.Join(base, "config", "systemd", "user"),
	}
}

func sandboxStageScript(t *testing.T, e *queue.Env, pin string) string {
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

func sandboxWant(t *testing.T, report string, want ...string) {
	t.Helper()
	for _, s := range want {
		if !strings.Contains(report, s) {
			t.Errorf("report missing %q:\n%s", s, report)
		}
	}
}

// infoWithRunsc is a staying-package copy of the sandbox_test var: docker
// info reporting the runsc runtime in the installed runtime list.
const infoWithRunsc = "version=29.10.1 runtimes=io.containerd.runc.v2 runc runsc"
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

func sandboxStageMarker(t *testing.T, e *queue.Env, pin string) string {
	t.Helper()
	return sandboxStageMarkerBody(t, e, pin,
		fmt.Sprintf("pin=%s sha=%s built=%s\n", pin, sandboxMarkerSHA, sandboxMarkerDate))
}

// sandboxStageMarkerBody, sandboxMarkerSHA and sandboxMarkerDate are
// staying-package copies of the sandbox_test fixture (moved with issue
// #1184; sandboxStageMarker above stamps through them).
func sandboxStageMarkerBody(t *testing.T, e *queue.Env, pin, body string) string {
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

// The provenance the staged marker carries — the tests read the same
// constants the fixture stamps, so an assertion can name the exact
// provenance line a matching build produces (#1053).
var (
	sandboxMarkerSHA  = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	sandboxMarkerDate = "2026-12-21"
)
