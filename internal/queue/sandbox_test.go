package queue

// Sandbox preflight tests (#646): the preflight runs against a
// subcommand-keyed docker stub (the STUB_DOCKER_* stub used by the
// session-run tests only records argv, while the preflight reads docker
// info and image inspect output) plus a staged versions.env pin. --live
// cases stub the docker side of the fence entirely — the probe container
// is the stub's canned curl report — but run the real egress-proxy.py
// (staged beside the fixture RepoDir) so the proxy contract the fence
// depends on stays real.

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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

const (
	infoWithRunsc = "version=29.10.1 runtimes=io.containerd.runc.v2 runc runsc"
	runLeak       = "example=200\ngithub=000\nollama=000 rc=28"
)

// sandboxEnv builds the preflight's Env over the stub layout: the docker
// stub first on PATH with /usr/bin behind it so the python3 check
// exercises the real interpreter. The QUEUE_* knobs start empty — this
// host is itself a drain host, so inherited QUEUE_* must never leak into
// a fixture; each test pins the knob set it means to exercise.
func sandboxEnv(t *testing.T) *Env {
	t.Helper()
	pathDir := stubPath(t)
	t.Setenv("PATH", pathDir+string(os.PathListSeparator)+"/usr/bin")
	for _, key := range sandboxKnobFileKeys {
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

// The provenance the staged marker carries — the tests read the same
// constants the fixture stamps, so an assertion can name the exact
// provenance line a matching build produces (#1053).
var (
	sandboxMarkerSHA  = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	sandboxMarkerDate = "2026-12-21"
)

// sandboxMarkerOK is the provenance line a matching marker renders:
// one per image, straight out of the marker, prefixed with the ok row.
func sandboxMarkerOK(tag, pin string) string {
	return fmt.Sprintf("ok:   build marker %s: pin=%s sha=%s built=%s", tag, pin, sandboxMarkerSHA, sandboxMarkerDate)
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

func sandboxStubLog(t *testing.T) string {
	t.Helper()
	return os.Getenv("STUB_SANDBOX_LOG")
}

func TestSandboxCheckAllHealthy(t *testing.T) {
	e := sandboxEnv(t)
	script := sandboxStageScript(t, e, "9.9.9")
	t.Setenv("OPENCODE_VERSION", "8.8.8") // a pre-set pin wins over the file
	// The resolved pin re-tags both images, so the marker preflight
	// reads 8.8.8's marker out of each, not the staged 9.9.9 (#1053).
	sandboxStageMarker(t, e, "8.8.8")
	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_SCRIPT", script)

	report, err := SandboxCheck(e, false)
	if err != nil {
		t.Fatalf("healthy sandbox must pass, got: %v\n%s", err, report)
	}
	sandboxWant(t, report,
		"sandbox preflight (QUEUE_SANDBOX=docker)\n",
		"ok:   docker daemon reachable (server 29.10.1)",
		"ok:   session-run script available ("+script+")",
		"ok:   image pin resolvable (OPENCODE_VERSION=8.8.8)",
		"ok:   session image factory-queue-factory:8.8.8 present",
		sandboxMarkerOK("factory-queue-factory:8.8.8", "8.8.8"),
		"ok:   base image factory-queue-base:8.8.8 present",
		sandboxMarkerOK("factory-queue-base:8.8.8", "8.8.8"),
		"ok:   QUEUE_SANDBOX knob value: docker",
		"ok:   python3 on the host (/usr/bin/python3)",
	)
	if strings.Contains(report, "runtime ") {
		t.Errorf("docker mode with no QUEUE_DOCKER_RUNTIME runs the daemon default — no runtime check expected:\n%s", report)
	}
	if strings.Contains(report, "fence live probe") {
		t.Errorf("live=false must not probe:\n%s", report)
	}
}

func TestSandboxCheckDaemonDown(t *testing.T) {
	e := sandboxEnv(t)
	script := sandboxStageScript(t, e, "9.9.9")
	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_SCRIPT", script)
	t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")

	report, err := SandboxCheck(e, false)
	if err == nil {
		t.Fatalf("a down daemon must fail the check:\n%s", report)
	}
	sandboxWant(t, report,
		"FAIL: docker daemon reachable: Cannot connect to the Docker daemon",
		"      fix: start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		"FAIL: session image factory-queue-factory:9.9.9: docker daemon unreachable — cannot verify",
		"FAIL: base image factory-queue-base:9.9.9: docker daemon unreachable — cannot verify",
	)
	sandboxWant(t, report,
		"ok:   session-run script available ("+script+")",
		"ok:   image pin resolvable (OPENCODE_VERSION=9.9.9)",
		"ok:   QUEUE_SANDBOX knob value: docker",
		"ok:   python3 on the host (/usr/bin/python3)",
	)
	if want := "sandbox preflight failed: 3 of 7 checks failed"; !strings.Contains(err.Error(), want) {
		t.Errorf("want summary %q, got: %v\n%s", want, err, report)
	}
}

// TestSandboxCheckImagePull covers the #723 pull step: a missing image
// is pulled on the host before the claim, a local layer tag that no
// registry carries keeps the make docker-build fix, a configured
// registry ref that stays unpullable fails fast with the #646
// refuse-to-claim fix, an image already on the daemon never triggers a
// pull, and a pull past the deadline reports the timeout.
func TestSandboxCheckImagePull(t *testing.T) {
	t.Run("pull rescues a missing image", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:9.9.9")
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a pullable missing image must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   session image factory-queue-factory:9.9.9 present (pulled — was missing)",
			"ok:   base image factory-queue-base:9.9.9 present",
		)
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have served the inspect and pull: %v", err)
		}
		log := string(stubbed)
		if !strings.Contains(log, "image inspect factory-queue-factory:9.9.9\npull factory-queue-factory:9.9.9\n") {
			t.Errorf("the pull must follow the failed inspect of the same tag:\n%s", log)
		}
		if strings.Contains(log, "pull factory-queue-base") {
			t.Errorf("a present image must never be pulled:\n%s", log)
		}
	})
	t.Run("unpullable local layer tag keeps the make docker-build fix", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:9.9.9")
		t.Setenv("STUB_SANDBOX_PULL_FAIL", "Error response from daemon: pull access denied for factory-queue-factory")

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an unpullable missing session image must fail:\n%s", report)
		}
		var die DieError
		if !errors.As(err, &die) {
			t.Fatalf("the preflight must die, got: %T (%v)", err, err)
		}
		sandboxWant(t, report,
			"FAIL: session image factory-queue-factory:9.9.9: absent locally; docker pull factory-queue-factory:9.9.9 failed: Error response from daemon: pull access denied for factory-queue-factory",
			"      fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry",
			"ok:   base image factory-queue-base:9.9.9 present",
		)
	})
	t.Run("unpullable configured ref fails fast with the refuse-to-claim fix", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.DockerImage = "ghcr.io/mlhamel/second-velocity-session:1.0.0"
		t.Setenv("STUB_SANDBOX_NO_IMAGE", e.DockerImage)
		t.Setenv("STUB_SANDBOX_PULL_FAIL", "Error response from daemon: manifest for ghcr.io/mlhamel/second-velocity-session:1.0.0 not found")

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an unpullable configured image must fail before claiming:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: session image ghcr.io/mlhamel/second-velocity-session:1.0.0: absent locally; docker pull ghcr.io/mlhamel/second-velocity-session:1.0.0 failed: Error response from daemon: manifest for ghcr.io/mlhamel/second-velocity-session:1.0.0 not found",
			"      fix: publish the image or fix the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) — the #646 preflight refuses to claim while the session image is missing",
		)
	})
	t.Run("a configured ref drops the local base check", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.DockerImage = "ghcr.io/mlhamel/second-velocity-session:1.0.0"
		// The configured ref is present, so the marker preflight reads
		// its own pin's marker out of it (#1053); the auto-staged 9.9.9
		// file is for the script pin, not this tag.
		sandboxStageMarker(t, e, "1.0.0")
		// rig the stub for the base tag's absence: had the check still
		// run, this pin-absent base image would be inspected, pulled and
		// added to the report — proving the drop-out with a negative
		t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-base:9.9.9")
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a configured ref must not gate on the local base tag, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   session image ghcr.io/mlhamel/second-velocity-session:1.0.0 present",
		)
		if strings.Contains(report, "base image") {
			t.Errorf("the local base tag must drop out of the checks entirely:\n%s", report)
		}
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have served the inspect: %v", err)
		}
		log := string(stubbed)
		if strings.Contains(log, "factory-queue-base:9.9.9") {
			t.Errorf("the base tag must never be inspected or pulled for a configured ref:\n%s", log)
		}
	})
	t.Run("present images never trigger a pull", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		if _, err := SandboxCheck(e, false); err != nil {
			t.Fatalf("healthy sandbox must pass: %v", err)
		}
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have served the daemon check: %v", err)
		}
		if strings.Contains(string(stubbed), "\npull ") {
			t.Errorf("a healthy preflight must not pull:\n%s", stubbed)
		}
	})
	t.Run("a pull past the deadline names the timeout", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:9.9.9")
		t.Setenv("STUB_SANDBOX_PULL_SLEEP", "2")
		old := sandboxPullTimeout
		sandboxPullTimeout = 150 * time.Millisecond
		t.Cleanup(func() { sandboxPullTimeout = old })

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a timed-out pull must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: session image factory-queue-factory:9.9.9: absent locally; docker pull factory-queue-factory:9.9.9 did not finish in 150ms — pre-pull the image host-side, then rerun",
		)
	})
}

func TestSandboxCheckGvisorRunsc(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("gvisor without runsc must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: runtime runsc registered: docker daemon runtimes: io.containerd.runc.v2, runc (no runsc)",
			"      fix: needs root on the docker host:",
			"https://storage.googleapis.com/gvisor/releases/release/20261207.3/x86_64/gvisor.tar.bz2",
			"/etc/docker/daemon.json",
			"see docs/queue-docker.md, \"Prereq: the daemon must know the runtime\"",
		)
	})
	t.Run("registered", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("gvisor with runsc must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   runtime runsc registered (io.containerd.runc.v2, runc, runsc)",
		)
	})
	t.Run("explicit docker runtime knob", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		t.Setenv("QUEUE_DOCKER_RUNTIME", "runsc")

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an explicit QUEUE_DOCKER_RUNTIME must be checked even under docker:\n%s", report)
		}
		sandboxWant(t, report, "FAIL: runtime runsc registered:")
	})
}

func TestSandboxCheckBadKnob(t *testing.T) {
	e := sandboxEnv(t)
	t.Setenv("QUEUE_SANDBOX", "podman")

	report, err := SandboxCheck(e, false)
	if err == nil {
		t.Fatalf("an unsupported knob must fail:\n%s", report)
	}
	sandboxWant(t, report,
		`FAIL: QUEUE_SANDBOX knob value: QUEUE_SANDBOX="podman" is not supported (want empty, "docker" or "gvisor")`,
		"      fix: set QUEUE_SANDBOX to empty, docker or gvisor in the environment or "+instanceEnvName(e),
	)
}

func TestSandboxCheckScriptMissing(t *testing.T) {
	e := sandboxEnv(t)
	missing := filepath.Join(e.RepoDir, "nowhere", "session-run.sh")
	t.Setenv("QUEUE_SANDBOX", "docker")
	t.Setenv("QUEUE_DOCKER_SCRIPT", missing)

	report, err := SandboxCheck(e, false)
	if err == nil {
		t.Fatalf("a missing script must fail:\n%s", report)
	}
	sandboxWant(t, report,
		`FAIL: session-run script available: QUEUE_DOCKER_SCRIPT="`+missing+`" is missing or not executable`,
		"      fix: restore docker/session-run.sh in the queue checkout or point QUEUE_DOCKER_SCRIPT at an executable copy",
	)
	if strings.Contains(report, "image pin") {
		t.Errorf("the image checks wait on the script — nothing to pin from:\n%s", report)
	}
}

// #720: the empty knob is host mode (#699) — the drain pass skips its
// whole preflight for it, so `sandbox check` must stop demanding the
// docker-session script host sessions never fork and report host mode
// explicitly, exit 0.
func TestSandboxCheckHostMode(t *testing.T) {
	const hostScriptLine = "ok:   session-run script not needed (host mode: no docker sessions, so no script, images or egress fence to check)"

	t.Run("no script, no docker demands", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "")
		t.Setenv("QUEUE_DOCKER_SCRIPT", filepath.Join(e.RepoDir, "nowhere", "session-run.sh"))

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("host mode must pass with no script to run, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			hostScriptLine,
			"ok:   QUEUE_SANDBOX knob value (empty — sessions run on the host; set docker or gvisor to sandbox them)",
		)
		// The script check's two failure lines for a preset-but-missing
		// QUEUE_DOCKER_SCRIPT or a missing default path must stay out —
		// the negative here is the actual regression pin.
		for _, s := range []string{"is missing or not executable", "requires an executable"} {
			if strings.Contains(report, s) {
				t.Errorf("host mode must skip the script check: report says %q:\n%s", s, report)
			}
		}
		if strings.Contains(report, "image pin") {
			t.Errorf("host mode must skip the image checks:\n%s", report)
		}
	})

	t.Run("a resolvable script is not demanded either", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("host mode runs no docker sessions even when the script resolves, got: %v\n%s", err, report)
		}
		sandboxWant(t, report, hostScriptLine)
	})

	t.Run("--live skips the fence probe", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "")
		t.Setenv("QUEUE_DOCKER_SCRIPT", filepath.Join(e.RepoDir, "nowhere", "session-run.sh"))
		// The stub logs every argv it serves — if the probe ran, a
		// network/docker-call argv would land in the log next to the
		// daemon's info call.
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, true)
		if err != nil {
			t.Fatalf("host mode --live must pass with no fence to probe, got: %v\n%s", err, report)
		}
		sandboxWant(t, report, hostScriptLine,
			"ok:   fence live probe not needed (host mode: no egress fence without docker sessions)")

		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have served the daemon check: %v", err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(stubbed)), "\n") {
			if args := strings.TrimSpace(line); !strings.HasPrefix(args, "info") {
				t.Errorf("host mode --live must only run the daemon check, the stub got: %s", args)
			}
		}
	})
}

func TestSandboxCheckEnvFileBackfill(t *testing.T) {
	t.Run("file fills empty process env", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
		envFile := filepath.Join(e.UnitDir, instanceEnvName(e))
		if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "# installed by factory respond install\n" +
			"QUEUE_SANDBOX=gvisor\n" +
			"QUEUE_DOCKER_SCRIPT=" + script + "\n" +
			"QUEUE_DOCKER_RUNTIME=runsc\n"
		if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("the env-file knobs must resolve the whole preflight, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"sandbox preflight (QUEUE_SANDBOX=gvisor)\n",
			"ok:   session-run script available ("+script+")",
			"ok:   QUEUE_SANDBOX knob value: gvisor",
			"ok:   runtime runsc registered",
		)
	})
	t.Run("process env wins", func(t *testing.T) {
		e := sandboxEnv(t)
		sandboxStageScript(t, e, "9.9.9")
		envFile := filepath.Join(e.UnitDir, instanceEnvName(e))
		if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(envFile, []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QUEUE_SANDBOX", "docker")

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("the process env must win over the file, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"sandbox preflight (QUEUE_SANDBOX=docker)\n",
			"ok:   QUEUE_SANDBOX knob value: docker",
		)
	})
}

// TestEnvFileKnobValues pins the env-file knob parse itself, beyond the
// integration subtests above: lines and keys are endpoint-trimmed, the
// first value per key wins, and value internals survive untouched — the
// quotes stay raw, so a quoted "dock er" remains an invalid knob instead
// of sanitizing to docker (the failure the board's old all-over tr -d
// invited). status.sh's board adds one endpoint quote-pair strip on top,
// mirroring the EnvironmentFile parse systemd feeds the drain pass; the
// check keeps the raw form and fails loudly on it.
func TestEnvFileKnobValues(t *testing.T) {
	e := sandboxEnv(t)
	envFile := filepath.Join(e.UnitDir, instanceEnvName(e))
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# installed by factory respond install\n" +
		"\n" +
		"  QUEUE_SANDBOX = \"dock er\"  \n" +
		"QUEUE_DOCKER_RUNTIME=runsc\n" +
		"QUEUE_SANDBOX=docker\n" +
		"OTHER=ignored\n"
	if err := os.WriteFile(envFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	vals := envFileKnobValues(envFile, sandboxKnobFileKeys)
	if got, want := vals["QUEUE_SANDBOX"], "\"dock er\""; got != want {
		t.Fatalf("the first QUEUE_SANDBOX line wins endpoint-trimmed with quotes kept, got %q want %q", got, want)
	}
	if got, want := vals["QUEUE_DOCKER_RUNTIME"], "runsc"; got != want {
		t.Fatalf("a later knob line resolves endpoint-trimmed, got %q want %q", got, want)
	}
	if _, ok := vals["OTHER"]; ok {
		t.Fatalf("keys outside sandboxKnobFileKeys must be dropped")
	}
}

// TestSandboxCheckImageKnobFold proves the preflight follows the
// factory.toml image key (#722): FromEnv folds the file into
// e.DockerImage, so a file-pinned image must steer the session-image
// check when neither the process env nor the drainer env file names one,
// and the process env outranks the file layer like the run walks it.
func TestSandboxCheckImageKnobFold(t *testing.T) {
	t.Run("factory.toml image fills empty env", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.DockerImage = "registry.example/file-pinned:7.7"
		// The file pin is present, so its marker is read and parsed too (#1053).
		sandboxStageMarker(t, e, "7.7")

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a factory.toml-pinned image must pass the preflight, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   session image registry.example/file-pinned:7.7 present",
			sandboxMarkerOK("registry.example/file-pinned:7.7", "7.7"),
		)
		// a configured ref is self-contained — its parent was baked in
		// at publish time — so the local base tag drops out of the
		// checks entirely (see "a configured ref drops the local base
		// check" in TestSandboxCheckImagePull)
		if strings.Contains(report, "base image") {
			t.Errorf("the configured ref must drop the local base check:\n%s", report)
		}
	})
	t.Run("process env ranks above the file pin", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("QUEUE_DOCKER_IMAGE", "registry.example/env-pin:8.8")
		e.DockerImage = "registry.example/file-pinned:7.7"
		sandboxStageMarker(t, e, "8.8") // the winning env pin's marker

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("the env pin must outrank the factory.toml pin, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   session image registry.example/env-pin:8.8 present",
		)
		if strings.Contains(report, "file-pinned") {
			t.Errorf("the factory.toml pin must hide behind the env pin:\n%s", report)
		}
	})
}

// TestSandboxCheckImageMarker covers the #1053 tag gate per image: a
// matching marker prints its provenance once per image and the probe
// leaves nothing behind (create/cp/rm in the argv log, never a pull),
// a missing marker fails the claim at the marker path, a foreign pin
// fails naming both values, an unparsable marker quotes the raw
// content, a configured ref reads its own pin's marker, and a digest
// ref fails before any probe — there is no pin to name the file by.
func TestSandboxCheckImageMarker(t *testing.T) {
	t.Run("matching markers print the provenance and leave no probe", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("markers matching the tag pins must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			sandboxMarkerOK("factory-queue-factory:9.9.9", "9.9.9"),
			sandboxMarkerOK("factory-queue-base:9.9.9", "9.9.9"),
		)
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have logged the marker probes: %v", err)
		}
		log := string(stubbed)
		// One create → cp → rm round per image, both naming their pin's
		// marker file; nothing starts, nothing stays, nothing is pulled
		// out of band (#1053's no-mutation rule).
		for _, probe := range []struct {
			stage string
			want  int
		}{
			{"create --name queue-preflight-marker-", 2},
			{"cp queue-preflight-marker-", 2},
			{"rm queue-preflight-marker-", 2},
		} {
			if got := strings.Count(log, probe.stage); got != probe.want {
				t.Errorf("want exactly %d %q — one per image, got %d:\n%s", probe.want, probe.stage, got, log)
			}
		}
		if strings.Contains(log, "\npull ") {
			t.Errorf("a marker check must never reach for the registry:\n%s", log)
		}
	})
	t.Run("a missing marker fails the claim at its path", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)

		// The recipe is gone from the image: simulate with the marker
		// file removed — docker cp dies with its own not-found line.
		if err := os.Remove(sandboxStageMarker(t, e, "9.9.9")); err != nil {
			t.Fatal(err)
		}

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an image without its build marker must fail the claim:\n%s", report)
		}
		// The probe container's name (pid + nanotime) rides the stderr
		// verbatim, so the assert pins the stable prefix and suffix.
		sandboxWant(t, report,
			"FAIL: build marker factory-queue-factory:9.9.9: /etc/queue-image-build-9.9.9 unreadable or unparsable in factory-queue-factory:9.9.9: docker cp: Error: No such container:path: ",
			":/etc/queue-image-build-9.9.9 — the marker is absent",
			"FAIL: build marker factory-queue-base:9.9.9: /etc/queue-image-build-9.9.9 unreadable or unparsable in factory-queue-base:9.9.9: docker cp: Error: No such container:path: ",
			// The staged repo dir carries versions.env but no
			// docker/build.sh — half a kitchen, the recipe-less half
			// of #1098: the rebuild hint names no recipe, the tag-key
			// lead and the host-slot hint take over.
			"      fix: bump the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) to a tag built at its pin",
			"or refresh the host slot (factory clean --apply, then setup) to re-pull the rebuilt image",
		)
		if strings.Contains(report, "run make docker-build in ") {
			t.Errorf("a repo dir without the build recipe must not get the make docker-build hint:\n%s", report)
		}
		if want := "sandbox preflight failed: 2 of 9 checks failed"; !strings.Contains(err.Error(), want) {
			t.Errorf("want summary %q, got: %v\n%s", want, err, report)
		}
	})
	t.Run("a missing marker at a repo dir with the factory recipe keeps the rebuild fix", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)

		// The recipe is gone from the image: simulate with the marker
		// file removed — docker cp dies with its own not-found line.
		if err := os.Remove(sandboxStageMarker(t, e, "9.9.9")); err != nil {
			t.Fatal(err)
		}
		// The factory's own recipe shape (#1098): the versions.env
		// sandboxStageScript already lays down plus docker/build.sh
		// beside it — with both files the dir implements the
		// make docker-build recipe, so its rebuild lead must survive
		// the re-print byte-for-byte.
		if err := os.WriteFile(filepath.Join(e.RepoDir, "docker", "build.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an image without its build marker must fail the claim:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: build marker factory-queue-factory:9.9.9: /etc/queue-image-build-9.9.9 unreadable or unparsable in factory-queue-factory:9.9.9: docker cp: Error: No such container:path: ",
			":/etc/queue-image-build-9.9.9 — the marker is absent",
			"      fix: run make docker-build in "+e.RepoDir+" to rebuild the image at the expected pin",
			"or bump the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) to a tag built at its pin",
			"or refresh the host slot (factory clean --apply, then setup) to re-pull the rebuilt image",
		)
		if want := "sandbox preflight failed: 2 of 9 checks failed"; !strings.Contains(err.Error(), want) {
			t.Errorf("want summary %q, got: %v\n%s", want, err, report)
		}
	})
	t.Run("a foreign pin fails naming both values", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)

		// The image was rebuilt at 7.7.7 while the slot still points the
		// script at 9.9.9: the tag's own marker file answers, but the
		// recipe it carries pins some other build.
		sandboxStageMarkerBody(t, e, "9.9.9", "pin=7.7.7 sha=cafebabecafebabecafebabecafebabecafebabe built=2026-12-01\n")

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a mismatched marker pin must fail the claim:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: build marker factory-queue-factory:9.9.9: /etc/queue-image-build-9.9.9: marker pin=7.7.7 but the tag pins 9.9.9",
			"FAIL: build marker factory-queue-base:9.9.9: /etc/queue-image-build-9.9.9: marker pin=7.7.7 but the tag pins 9.9.9",
		)
		if want := "sandbox preflight failed: 2 of 9 checks failed"; !strings.Contains(err.Error(), want) {
			t.Errorf("want summary %q, got: %v\n%s", want, err, report)
		}
	})
	t.Run("an unparsable marker quotes the raw content", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)

		sandboxStageMarkerBody(t, e, "9.9.9", "built by a previous age, no recipe\n")

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an unparsable marker must fail the claim:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: build marker factory-queue-factory:9.9.9: /etc/queue-image-build-9.9.9 unreadable or unparsable in factory-queue-factory:9.9.9: no parsable pin= sha= built= line in \"built by a previous age, no recipe\"",
		)
	})
	t.Run("a configured ref reads its own pin's marker", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9") // script pin ≠ image pin
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))
		e.DockerImage = "ghcr.io/mlhamel/second-velocity-session:1.0.0"
		sandboxStageMarker(t, e, "1.0.0")

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a configured ref matching its own marker must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   session image ghcr.io/mlhamel/second-velocity-session:1.0.0 present",
			sandboxMarkerOK("ghcr.io/mlhamel/second-velocity-session:1.0.0", "1.0.0"),
		)
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have logged the marker probe: %v", err)
		}
		if strings.Contains(string(stubbed), "/etc/queue-image-build-9.9.9") {
			t.Errorf("the configured tag must probe its own pin's marker, never the script pin's:\n%s", stubbed)
		}
	})
	t.Run("a digest ref fails before any probe", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))
		e.DockerImage = "ghcr.io/mlhamel/second-velocity-session@sha256:abc123"

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a digest ref has no pin to gate on and must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: build marker ghcr.io/mlhamel/second-velocity-session@sha256:abc123: ghcr.io/mlhamel/second-velocity-session@sha256:abc123 is a digest or no-tag ref — no pin derivable, /etc/queue-image-build-<pin> cannot even be named",
			// Recipe-less repo dir again (#1098): the digest FAIL
			// leads with the tag-key hint — make docker-build names
			// no recipe here either.
			"      fix: bump the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) to a tag built at its pin",
		)
		if strings.Contains(report, "run make docker-build in ") {
			t.Errorf("a repo dir without the build recipe must not get the make docker-build hint:\n%s", report)
		}
		if want := "sandbox preflight failed: 1 of 7 checks failed"; !strings.Contains(err.Error(), want) {
			t.Errorf("want summary %q, got: %v\n%s", want, err, report)
		}
		stubbed, err := os.ReadFile(filepath.Join(e.RepoDir, "sandbox-docker.log"))
		if err != nil {
			t.Fatalf("the docker stub must have logged the inspect: %v", err)
		}
		if strings.Contains(string(stubbed), "queue-preflight-marker-") {
			t.Errorf("a digest ref must fail before any create/cp/rm probe fires:\n%s", stubbed)
		}
	})
}

// TestImageRefPin proves the pin-derivation rule: the tag is the text
// after the last colon — but only when that colon sits behind the last
// slash, so a registry port (localhost:5000/img:tag) does not count as
// the tag separator, and digest or no-tag refs derive no pin at all
// (the marker path cannot even be named, #1053).
func TestImageRefPin(t *testing.T) {
	for _, tt := range []struct {
		ref, pin string
	}{
		{"factory-queue-factory:9.9.9", "9.9.9"},
		{"factory-queue-base:1.2.3", "1.2.3"},
		{"ghcr.io/mlhamel/second-velocity-session:1.0.0", "1.0.0"},
		{"localhost:5000/factory-queue-factory:9.9.9", "9.9.9"},
		{"localhost:5000/factory-queue-factory", ""}, // port, not a tag
		{"ghcr.io/mlhamel/second-velocity-session", ""},
		{"ghcr.io/mlhamel/second-velocity-session@sha256:abc123", ""},
		{"localhost:5000/img@sha256:abc123", ""}, // digest wins over any colon
	} {
		if got := sandboxImageRefPin(tt.ref); got != tt.pin {
			t.Errorf("sandboxImageRefPin(%q) = %q, want %q", tt.ref, got, tt.pin)
		}
	}
}

// sandboxStageProxy copies the repo's egress-proxy.py beside the fixture
// RepoDir — the live probe launches <RepoDir>/docker/egress-proxy.py.
func sandboxStageProxy(t *testing.T, e *Env) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join(wd, "..", "..", "docker", "egress-proxy.py"))
	if err != nil {
		t.Skipf("repo docker/egress-proxy.py is not reachable from the test tree: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(e.RepoDir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.RepoDir, "docker", "egress-proxy.py"), src, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxCheckLiveFenceProbe(t *testing.T) {
	t.Run("fence holds", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		sandboxStageProxy(t, e)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, true)
		if err != nil {
			t.Fatalf("the stubbed fence must hold, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   fence live probe — example.com blocked (403), api.github.com tunneled (200), model gateway direct (code 101, rc 0)",
		)
		data, err := os.ReadFile(sandboxStubLog(t))
		if err != nil {
			t.Fatal(err)
		}
		log := string(data)
		sandboxWant(t, log,
			"network create --internal factory-preflight-",
			"run --rm --network factory-preflight-",
			"--add-host host.docker.internal:127.0.0.1",
			"-e https_proxy=http://host.docker.internal:",
			"-e no_proxy=host.docker.internal,localhost,127.0.0.1",
		)
		if strings.Contains(log, "--runtime") {
			t.Errorf("docker mode with no runtime knob must use the daemon default:\n%s", log)
		}
	})
	t.Run("fence leaks", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		sandboxStageProxy(t, e)
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
		t.Setenv("STUB_SANDBOX_RUN", runLeak)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))

		report, err := SandboxCheck(e, true)
		if err == nil {
			t.Fatalf("a leaking fence must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: fence live probe: example.com answered 200 through the fence — egress is NOT default-deny",
			"api.github.com did not answer through the proxy (curl 000)",
			"model gateway host.docker.internal:11434 not reachable directly (curl rc 28, code 000)",
			"      fix: compare the fence setup against docker/session-run.sh (fence network, gateway alias, HTTPS_PROXY/NO_PROXY env)",
		)
		data, err := os.ReadFile(sandboxStubLog(t))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "--runtime runsc") {
			t.Errorf("the gvisor probe must run under runsc:\n%s", data)
		}
	})
	t.Run("proxy missing", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))

		report, err := SandboxCheck(e, true)
		if err == nil {
			t.Fatalf("a live probe without the proxy script must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: fence live probe: egress proxy exited before listening:",
		)
	})
	t.Run("daemon down", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")

		report, err := SandboxCheck(e, true)
		if err == nil {
			t.Fatalf("a live probe without a daemon must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: fence live probe: docker daemon unreachable — cannot probe",
		)
	})
}

// sandboxStageWSL2 aims the posture's WSL2 detection at fixture meta for
// the whole test: this box's kernel reads native (it is itself a gVisor
// sandbox), so the #805 posture is only reachable through the seam.
func sandboxStageWSL2(t *testing.T) {
	t.Helper()
	old := wsl2SandboxMetaRead
	wsl2SandboxMetaRead = func() (string, string) {
		return wsl2Osrelease, "Linux version 5.15 (gcc)"
	}
	t.Cleanup(func() { wsl2SandboxMetaRead = old })
}

func TestSandboxCheckWSL2Posture(t *testing.T) {
	t.Run("native host gains nothing", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		// Keep this native box native under the seam, wherever it runs.
		old := wsl2SandboxMetaRead
		wsl2SandboxMetaRead = func() (string, string) { return "5.15.0-generic", "Linux version 5.15 (gcc)" }
		t.Cleanup(func() { wsl2SandboxMetaRead = old })

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("the healthy native pass must stay healthy, got: %v\n%s", err, report)
		}
		// The precise row prefix: a bare "WSL2" contains-check would hit
		// this very subtest's name inside the e.RepoDir temp path.
		if strings.Contains(report, "sandbox posture on WSL2") {
			t.Errorf("a native host must gain no posture rows:\n%s", report)
		}
	})

	t.Run("invalid knob stays on the knob row", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "bogus")
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an invalid knob must still fail:\n%s", report)
		}
		sandboxWant(t, report, "FAIL: QUEUE_SANDBOX knob value")
		if strings.Contains(report, "sandbox posture") {
			t.Errorf("the invalid-knob row already names the fix; the posture must stay out:\n%s", report)
		}
	})

	t.Run("daemon down stays on the daemon row", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a dead daemon must still fail:\n%s", report)
		}
		sandboxWant(t, report, "FAIL: docker daemon reachable")
		if strings.Contains(report, "sandbox posture") {
			t.Errorf("the daemon row is the posture blocker; the posture must stay out:\n%s", report)
		}
	})

	t.Run("host mode warns loudly", func(t *testing.T) {
		e := sandboxEnv(t)
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a posture warn must not gate the pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"warn: sandbox posture on WSL2: host mode — no container isolation",
			"sessions run straight on the WSL2 VM; set QUEUE_SANDBOX=docker — docs/queue-docker.md#wsl2",
		)
	})

	t.Run("docker route states the supported posture", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("the supported route must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   sandbox posture on WSL2: docker sandbox (supported route: docker-ce inside the distro",
			"Docker Desktop's engine cannot host a custom OCI runtime",
		)
	})

	t.Run("gvisor unproven on a non-live pass", func(t *testing.T) {
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", sandboxStageScript(t, e, "9.9.9"))
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("an unproven posture must not gate the drain pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"warn: sandbox posture on WSL2: docker sandbox (QUEUE_SANDBOX=gvisor is unproven on this WSL2 kernel",
			"state gvisor only after the proof lands: docker run --runtime=runsc --rm hello-world",
			"prove it with sandbox check --live; docs/queue-docker.md#wsl2",
		)
		if strings.Contains(report, "proven —") {
			t.Errorf("gvisor without the proof must never be stated as a posture:\n%s", report)
		}
	})

	t.Run("gvisor live proof passes", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		sandboxStageProxy(t, e)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
		t.Setenv("STUB_SANDBOX_LOG", filepath.Join(e.RepoDir, "sandbox-docker.log"))
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, true)
		if err != nil {
			t.Fatalf("the stubbed proof and fence must both pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   sandbox posture on WSL2: gvisor (proven — the runsc container hello-world ran and exited on this WSL2 kernel)",
		)
		data, err := os.ReadFile(sandboxStubLog(t))
		if err != nil {
			t.Fatal(err)
		}
		log := string(data)
		if !strings.Contains(log, "run --runtime=runsc --rm hello-world") {
			t.Errorf("the live check must run the issue's exact proof command:\n%s", log)
		}
	})

	t.Run("gvisor live proof failure fails loudly", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		sandboxStageProxy(t, e)
		t.Setenv("QUEUE_SANDBOX", "gvisor")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
		t.Setenv("STUB_SANDBOX_HELLO_FAIL", "1")
		sandboxStageWSL2(t)

		report, err := SandboxCheck(e, true)
		if err == nil {
			t.Fatalf("a registered runtime that cannot start a container must fail:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: sandbox posture on WSL2: gvisor proof: runsc: runtime create failed: operation not permitted",
			"      fix: prove it by hand: docker run --runtime=runsc --rm hello-world (install steps: docs/windows-hyperv.md, section 6, or docker/gvisor.sh)",
			"      fix: until the proof passes, run sessions under docker: QUEUE_SANDBOX=docker (docs/queue-docker.md#wsl2)",
		)
	})
}

func TestClaimDrainTasksPreflightAbortsClaiming(t *testing.T) {
	pathDir, _ := drainSetup(t)
	stubBin(t, pathDir, "docker", sandboxDockerStubBody)
	e := drainEnv(t, pathDir)
	e.UnitDir = t.TempDir()
	e.Sandbox = "docker"
	for _, key := range sandboxKnobFileKeys {
		t.Setenv(key, "")
	}
	t.Setenv("OPENCODE_VERSION", "")
	// A production drain env carries e.Sandbox from QUEUE_SANDBOX; the
	// preflight must see the same value from the process env.
	t.Setenv("QUEUE_SANDBOX", "docker")

	var say bytes.Buffer
	tasks, err := claimDrainTasks(e, e.Repo, sayCapture(&say))
	if err == nil || len(tasks) != 0 {
		t.Fatalf("a broken sandbox must abort the pass before claiming, got (%d tasks, %v)", len(tasks), err)
	}
	var de DieError
	if !errors.As(err, &de) || !strings.Contains(err.Error(), "sandbox preflight failed: ") {
		t.Fatalf("want the preflight die, got: %v", err)
	}
	out := say.String()
	if !strings.Contains(out, "FAIL: session-run script available") {
		t.Errorf("the pass log must carry the preflight report, got:\n%s", out)
	}
	if strings.Contains(out, "fence live probe") {
		t.Errorf("the drain pass preflights without --live, got:\n%s", out)
	}
}

// TestSandboxCheckProviderRows pins the #860 provider rows: a selected
// provider renders exactly one carve row — the resolved key layer
// (env var vs key store) and the fence host (or ollama's NoProxy
// exemption); a missing or shaped-out key fails closed before the
// launch would; an unset provider keeps the pre-#860 report row-free.
func TestSandboxCheckProviderRows(t *testing.T) {
	t.Run("anthropic env key reports the env layer and the fence host", func(t *testing.T) {
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		e.Provider = "anthropic"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a resolvable provider key must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   provider fence carve: api.anthropic.com rides the fence allow-list; the ANTHROPIC_API_KEY env var carries the key",
		)
		if strings.Contains(report, "sk-ant-sbx") {
			t.Errorf("the report must never echo the key value:\n%s", report)
		}
	})

	t.Run("openai stored key reports the key-store layer", func(t *testing.T) {
		pinKeyEnv(t)
		path := mustStoreKey(t, "openai", "sk-oai-sbx-store")
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.Provider = "openai"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a stored provider key must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   provider fence carve: api.openai.com rides the fence allow-list; the key store at "+path+" holds the key",
		)
		if strings.Contains(report, "sk-oai-sbx-store") {
			t.Errorf("the report must never echo the stored key value:\n%s", report)
		}
	})

	t.Run("missing anthropic key fails closed", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.Provider = "anthropic"

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a missing provider key must fail the check:\n%s", report)
		}
		// The two marker rows join the tally (one per image, both ok),
		// so the provider failure is 1 of 10 now, not 1 of 8 (#1053).
		if err.Error() != "sandbox preflight failed: 1 of 10 checks failed" {
			t.Errorf("want the provider row counted in the summary, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"FAIL: provider fence carve (anthropic): ",
			"      fix: set QUEUE_PROVIDER to anthropic, ollama, openai;",
		)
	})

	t.Run("ollama local model needs no key and no fence host", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.Provider = "ollama"
		e.Model = "ollama/glm-5.3-flash:local"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a keyless local ollama model must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   provider fence carve: no extra fence host (ollama's API is the local gateway — direct via NO_PROXY, never through the allow-list); no key to carve (ollama local model — the session needs none)",
		)
	})

	t.Run("ollama :cloud model without a key fails closed", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.Provider = "ollama"
		e.Model = "ollama/glm-5.3-flash:cloud"

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a :cloud ollama model without OLLAMA_API_KEY must fail the check:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: provider fence carve (ollama): ",
			"OLLAMA_API_KEY",
		)
	})

	t.Run("host mode carves nothing", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "")
		t.Setenv("QUEUE_DOCKER_SCRIPT", filepath.Join(e.RepoDir, "nowhere", "session-run.sh"))
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		e.Provider = "anthropic"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("host mode with a provider key must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   provider fence carve not needed (host mode: anthropic sessions inherit the host env — no -e carve or fence host applies)",
		)
	})

	t.Run("unset provider renders no row (pre-#860 report)", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("healthy sandbox without a provider must pass, got: %v\n%s", err, report)
		}
		if strings.Contains(report, "provider fence carve") {
			t.Errorf("an unset provider must keep the pre-#860 report row-free:\n%s", report)
		}
	})
}

// TestSandboxCheckAdvisorRows pins the #1239 advisor row of the
// preflight: a configured advisor is credential-checked exactly as
// the dispatch gate runs it (missing or shaped-out key fails closed),
// its fence host renders only when it differs from the worker's carve
// (same host is already allow-listed, ollama's local gateway is
// exempt via NO_PROXY), host mode carves nothing, and an unset
// advisor keeps the pre-#1239 report row-free. The advisor value
// never gets echoed — the rows name providers and hosts only.
func TestSandboxCheckAdvisorRows(t *testing.T) {
	t.Run("advisor host distinct from the worker's rides the fence on top", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		t.Setenv("OPENAI_API_KEY", "sk-oai-sbx-advisor")
		e.Provider = "anthropic"
		e.Advisor = "openai"
		e.AdvisorModel = "oai/gpt-5"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("keyed worker and advisor must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   provider fence carve: api.anthropic.com rides the fence allow-list",
			"ok:   advisor fence carve: api.openai.com rides the fence allow-list on top of the worker carve",
		)
		if strings.Contains(report, "sk-oai-sbx-advisor") {
			t.Errorf("the report must never echo key values:\n%s", report)
		}
	})

	t.Run("advisor host equal to the worker's adds no entry", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		e.Provider = "anthropic"
		e.Advisor = "anthropic"
		e.AdvisorModel = "anthropic/claude-advisor"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("same-host advisor must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   advisor fence carve: no extra fence host (anthropic shares the worker's host api.anthropic.com — already allow-listed)",
		)
		if n := strings.Count(report, "api.anthropic.com"); n != 2 {
			t.Errorf("the worker carve must not be duplicated for a same-host advisor, api.anthropic.com appears %d times:\n%s", n, report)
		}
	})

	t.Run("ollama advisor rides the local gateway exemption", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("OPENAI_API_KEY", "sk-oai-sbx")
		e.Provider = "openai"
		e.Advisor = "ollama"
		e.AdvisorModel = "ollama/glm-5.3-flash:local"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("a keyless local ollama advisor must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   advisor fence carve: no extra fence host (ollama's API is the local gateway — direct via NO_PROXY, never through the allow-list)",
		)
	})

	t.Run("missing advisor key fails closed and totals the row", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		e.Provider = "anthropic"
		e.Advisor = "openai"

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("an advisor without any key must fail the check:\n%s", report)
		}
		if err.Error() != "sandbox preflight failed: 1 of 11 checks failed" {
			t.Errorf("want the advisor row counted in the summary, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"FAIL: advisor credential check (openai): no openai key found — set OPENAI_API_KEY",
			"      fix: set QUEUE_ADVISOR to anthropic, ollama, openai; supply the advisor key via its env var or the factory key store (factory setup)",
			"ok:   provider fence carve: api.anthropic.com rides the fence allow-list",
		)
	})

	t.Run("ollama :cloud advisor without a key fails closed", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		e.Provider = "ollama"
		e.Model = "ollama/glm-5.3-flash:local"
		e.Advisor = "ollama"
		e.AdvisorModel = "ollama/glm-5.3-flash:cloud"

		report, err := SandboxCheck(e, false)
		if err == nil {
			t.Fatalf("a :cloud ollama advisor without OLLAMA_API_KEY must fail the check:\n%s", report)
		}
		sandboxWant(t, report,
			"FAIL: advisor credential check (ollama): ",
			"OLLAMA_API_KEY",
		)
	})

	t.Run("host mode carves nothing for the advisor either", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		t.Setenv("QUEUE_SANDBOX", "")
		t.Setenv("QUEUE_DOCKER_SCRIPT", filepath.Join(e.RepoDir, "nowhere", "session-run.sh"))
		t.Setenv("OPENAI_API_KEY", "sk-oai-sbx")
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-sbx")
		e.Provider = "openai"
		e.Advisor = "anthropic"

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("host mode with keyed worker and advisor must pass, got: %v\n%s", err, report)
		}
		sandboxWant(t, report,
			"ok:   advisor fence carve not needed (host mode: the advisor rides the host env — no carve or fence host applies)",
		)
	})

	t.Run("unset advisor renders no row (pre-#1239 report)", func(t *testing.T) {
		pinKeyEnv(t)
		e := sandboxEnv(t)
		script := sandboxStageScript(t, e, "9.9.9")
		t.Setenv("QUEUE_SANDBOX", "docker")
		t.Setenv("QUEUE_DOCKER_SCRIPT", script)
		// sandboxKnobFileKeys scrubs the sandbox/dock knobs only —
		// the advisor knobs are not env-file backfill knobs, so a
		// hostile ambient QUEUE_ADVISOR must be pinned off here.
		t.Setenv("QUEUE_ADVISOR", "")
		t.Setenv("QUEUE_ADVISOR_MODEL", "")

		report, err := SandboxCheck(e, false)
		if err != nil {
			t.Fatalf("healthy sandbox without an advisor must pass, got: %v\n%s", err, report)
		}
		if strings.Contains(report, "advisor fence carve") || strings.Contains(report, "advisor credential check") {
			t.Errorf("an unset advisor must keep the pre-#1239 report row-free:\n%s", report)
		}
	})
}
