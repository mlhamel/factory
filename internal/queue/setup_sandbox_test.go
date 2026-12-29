package queue

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The setup-machinery tests that live at the package root again
// (#1184 slice 2): the install writer and the guided Setup returned to
// internal/queue/setup, but these four — the #745/#646/#746 sandbox
// preflight over the shared Setup fixture — run their assertions
// against the queue package's own seam, where the root tests keep
// their originals. Their helpers ride along: several are verbatim
// package-local copies of the setup package's test fixtures that both
// sides reach for, the setup package cannot import this one, so the
// bodies stay in step by review.

const setupGhStubBody = `if [ "$1" = "--version" ]; then
  echo "gh version 2.106.0 (2025-11-13)"
  exit 0
fi
if [ "$1 $2" = "repo view" ]; then
  [ -n "$GH_STUB_FAIL" ] && exit 1
  printf '{"nameWithOwner":"%s"}\n' "$3"
  exit 0
fi
if [ "$1 $2" = "label list" ]; then
  cat "${GH_LABEL_LIST_FILE:?}"
  exit 0
fi
if [ "$1 $2" = "label create" ]; then
  if [ -n "$GH_LABEL_LOG" ]; then printf '%s\n' "$*" >> "$GH_LABEL_LOG"; fi
  exit 0
fi
if [ "$1" = "api" ]; then
  if [ -n "$GH_STUB_API_LOG" ]; then echo "$2" >> "$GH_STUB_API_LOG"; fi
  case "$2" in
  */installation)
    # #779 pin: GET /repos/{owner}/{repo}/installation requires App JWT
    # auth — a call authenticating with an installation token (what the
    # gh-app-token gh mode injects) must die here the way the real
    # endpoint does. The app preflight proves the installation by
    # minting a repo-scoped token instead, so any code path that lands
    # back on this endpoint fails loudly rather than faking success.
    echo "gh api: GET $2: 401 Could not use authentication: A JSON web token could not be decoded" >&2
    exit 1
    ;;
  repos/*/contents/*)
    printf '{"name":"stub"}\n'
    exit 0
    ;;
  repos/*)
    printf '{"default_branch":"main"}\n'
    exit 0
    ;;
  esac
fi
echo "gh stub: unexpected args: $*" >&2
exit 1
`

func setupEnv(t *testing.T, repo string) (*Env, string, string, string, string) {
	t.Helper()
	// #858: the provider stage prompts only with a terminal on stdin —
	// not under `go test`, whatever the invoking shell carries. The
	// copy can't pin the setup package's private probe hook, so it
	// takes the prod scripted-run escape that reads the same gate
	// (setupPromptsAllowed): silent either way, every Setup call in
	// the shared fixture.
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "1")
	// The restart guard a write-mode pass runs (alignRespondUnit →
	// guardRespondQueue) derives its lock paths from the process HOME —
	// stateQueueBase, not Env.LockFile. Pin the fixture home so those
	// locks and the state root land in the fixture instead of the real
	// home or, with an empty ambient HOME, the package dir (#746
	// review: the untracked internal/queue/.local leak).
	t.Setenv("HOME", t.TempDir())
	// #933: the opencode config-home stage acts on $XDG_CONFIG_HOME/opencode
	// when the override is set (env.go's xdg closure). Scrub it exactly like
	// the runner env intends (#248) or the stage acts on the invoking
	// shell's live config home instead of the fixture — under the temp
	// fixture home every Setup test resolves HOME/.config/opencode.
	t.Setenv("XDG_CONFIG_HOME", "")
	bin := stubPath(t)
	stubBin(t, bin, "gh", setupGhStubBody)
	stubBin(t, bin, "opencode", "exit 0")
	tokenPath := stubToken(t, bin)
	sysLog := stubSystemctl(t, bin)
	// #699: the queue install inside Setup adopts the gvisor default, so
	// the shared fixture runs a docker daemon with runsc registered.
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
	// #936: the git prereq is LookPath only and the shared fixture keeps
	// PATH the stub dir — a present git keeps every Setup test past the
	// new earliest stage.
	stubBin(t, bin, "git", "exit 0")
	// #935: the write pass runs the gvisor setup stage once the install
	// leg has rendered QUEUE_SANDBOX=gvisor into the unit env — keep the
	// shared fixture a gvisor host aligned to the pin so a plain install
	// stays clean: pins by env (the outer checkout's versions.env must
	// not leak in), the pinned stub runsc plus its exact-line install
	// marker under GVISOR_BIN_DIR, and the daemon config redirect away
	// from /etc/docker. The registration leg reads the docker stub's
	// info above.
	gvisorBin := t.TempDir()
	t.Setenv("GVISOR_BIN_DIR", gvisorBin)
	t.Setenv("GVISOR_DAEMON_JSON", filepath.Join(t.TempDir(), "daemon.json"))
	const fixtureRunscPin = "20260311.0"
	t.Setenv("RUNSC_VERSION", fixtureRunscPin)
	t.Setenv("RUNSC_SHA512", "b013e6a67a2ae0bfa4f65fdd6f0093d2c9ef1ecf0f3c2d0f6f5c46b4f449c8ca4052b3d2a5a0922af1e0d4de0e355f9e6dcf8c4b7ed8a2e6fd63cc5f4e9cf914")
	if err := os.WriteFile(runscMarkerPath(gvisorBin), []byte("release-"+fixtureRunscPin+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// #973: the runsc stub keeps the real binary's argv contract — only
	// the --version flag reports the release (the real binary appends a
	// spec line), every other argument — the positional `version`
	// included — is not a subcommand: usage on stderr, empty stdout,
	// exit 128. An argv-blind stub echoed the pin for either spelling
	// and masked the positional/flag divergence the real host showed.
	stubBin(t, gvisorBin, "runsc", `if [ "$1" = "--version" ]; then
		echo "runsc version release-${RUNSC_VERSION:-none}"
		echo "spec: 1.2.1"
		exit 0
fi
echo "usage: runsc [flags]" >&2
exit 128`)
	// #745: the sandbox preflight setup embeds checks python3 with a bare
	// LookPath — stub the boundary so the report is deterministic here.
	stubBin(t, bin, "python3", "exit 0")
	// #746: the key preflight finding is an action item, so the shared
	// fixture presents a real 0600 key — the tests that exercise key
	// findings point GITHUB_APP_KEY_FILE elsewhere themselves.
	// #890: the pair verifier mints in process now, so the fixture key
	// must parse as a real PEM and the ambient GITHUB_API must serve
	// the mint chain — the appMintStub stands in for it; tests that
	// need their own shapes re-pin the env vars (t.Setenv last-wins).
	key := filepath.Join(t.TempDir(), "app-key.pem")
	if err := os.WriteFile(key, appTestPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	appMintStub(t, `[{"id":301,"account":{"login":"mlhamel"}}]`)
	// #883: appCredentialsResolve reads the App id from the ambient env
	// before the conf fallback, and nothing here seeds the conf — pin
	// the id or the fixture only stays hermetic where the invoking
	// shell leaks one in: the mint probe passed but every report read
	// "the App id is not on record" on a clean CI runner.
	t.Setenv("GITHUB_APP_ID", "999999")
	listFile := filepath.Join(t.TempDir(), "labels.json")
	t.Setenv("GH_LABEL_LIST_FILE", listFile)
	logFile := filepath.Join(t.TempDir(), "labels-created.log")
	t.Setenv("GH_LABEL_LOG", logFile)
	e := &Env{
		Repo:     repo,
		RepoDir:  t.TempDir(),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		LogDir:   filepath.Join(t.TempDir(), "logs"),
		TokenBin: tokenPath,
	}
	return e, bin, listFile, logFile, sysLog
}

func writeLabelList(t *testing.T, listFile string, names ...string) {
	t.Helper()
	rows := make([]string, len(names))
	for i, n := range names {
		rows[i] = `{"name":"` + n + `"}`
	}
	if err := os.WriteFile(listFile, []byte("["+strings.Join(rows, ",")+"]"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func equalLines(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func stubSystemctl(t *testing.T, dir string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "systemctl.log")
	stubBin(t, dir, "systemctl", "if [ -n \"$SYSTEMCTL_STUB_LOG\" ]; then printf '%s\\n' \"$*\" >> \"$SYSTEMCTL_STUB_LOG\"; fi")
	t.Setenv("SYSTEMCTL_STUB_LOG", logPath)
	return logPath
}

// stubSandboxRunsc stubs the docker CLI with a daemon whose `docker
// info` reports runsc registered — the shape the #699 install default
// (QUEUE_SANDBOX=gvisor) preflight verifies. Every Install and
// RespondInstall fixture that reaches the env-file render must lay it
// down, or the install dies loudly with the runsc fix.
func stubSandboxRunsc(t *testing.T, bin string) {
	t.Helper()
	stubBin(t, bin, "docker", sandboxDockerStubBody)
	t.Setenv("STUB_SANDBOX_INFO", infoWithRunsc)
}

func systemdUnitEnv(t *testing.T, root, tokenPath string) (*Env, string, string) {
	t.Helper()
	units := filepath.Join(t.TempDir(), "units")
	logs := filepath.Join(t.TempDir(), "logs")
	e := &Env{Repo: "mlhamel/factory", RepoDir: root, UnitDir: units, LogDir: logs, TokenBin: tokenPath}
	return e, units, logs
}

// goldenUnit renders the unit template the install leg writes, sedbing
// the same placeholders the render fills — the golden comparison. The
// unit templates moved to setup with the install writer (#1184), so
// the path is the setup package's.
func goldenUnit(t *testing.T, root, stateRoot, name string, interval int) []byte {
	t.Helper()
	escaped := strings.ReplaceAll(root, "&", `\&`)
	escapedState := strings.ReplaceAll(stateRoot, "&", `\&`)
	self, err := selfBinary()
	if err != nil {
		t.Fatal(err)
	}
	escapedSelf := strings.ReplaceAll(self, "&", `\&`)
	out, err := exec.Command("sed",
		"-e", "s|@FACTORY_ROOT@|"+escaped+"|g",
		"-e", "s|@SELF_BIN@|"+escapedSelf+"|g",
		"-e", "s|@STATE_ROOT@|"+escapedState+"|g",
		"-e", "s|@INTERVAL_MIN@|"+strconv.Itoa(interval)+"|g",
		filepath.Join("setup", "templates", name)).Output()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

var (
	appPEMOnce  sync.Once
	appPEMBytes []byte
	appPEMError error
)

// appTestPEM generates one real RSA private key PEM for the whole test
// binary — generating is the slow step in these tests, so a 2048-bit
// key is minted once and shared (public data, no secrecy needed).
func appTestPEM(t *testing.T) []byte {
	t.Helper()
	appPEMOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			appPEMError = err
			return
		}
		appPEMBytes = pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		})
	})
	if appPEMError != nil {
		t.Fatalf("generating the test key failed: %v", appPEMError)
	}
	return appPEMBytes
}

// appMintStub is the compact api.github.com stand-in for the in-process
// mint leg: the installations list and the access_tokens POST. It
// mirrors internal/ghapp's stubAPI in ghapp_test.go — keep the two in
// step. JWT signing and parsing stay covered there; here only the
// wiring matters, and the ambient resolution is driven entirely by env
// — GITHUB_API points at the stub, GITHUB_APP_ID and GITHUB_APP_KEY_FILE
// come from setupEnv.
func appMintStub(t *testing.T, insts string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, insts)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			fmt.Fprintf(w, `{"token":"tok-%s"}`,
				strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/app/installations/"), "/access_tokens"))
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

const wsl2Osrelease = "5.15.167.4-microsoft-standard-WSL2"

// #745 sandbox preflight — setup embeds the exact #646 report in the
// same pass when a sandbox mode is configured (process env or the env
// file an earlier install rendered), prints the skip line when none is,
// and is report-only: failing items name their fix right under the
// failure, and none of them changes setup's outcome — the drain pass
// stays the gate that aborts claiming on this same check.

func TestSetupSandboxPreflightHealthyReported(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")

	out, _, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"sandbox preflight (QUEUE_SANDBOX=gvisor)",
		"ok:   docker daemon reachable (server 29.10.1)",
		"ok:   session-run script available (" + filepath.Join(e.RepoDir, "docker", "session-run.sh") + ")",
		"ok:   image pin resolvable (OPENCODE_VERSION=1.2.3)",
		"ok:   session image factory-queue-factory:1.2.3 present",
		"ok:   base image factory-queue-base:1.2.3 present",
		"ok:   QUEUE_SANDBOX knob value: gvisor",
		"ok:   runtime runsc registered (io.containerd.runc.v2, runc, runsc)",
		"ok:   python3 on the host (",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "FAIL:") {
		t.Fatalf("healthy fixture reported a failure:\n%s", out)
	}
}

// The knob reaches setup through the drainer env file systemd feeds the
// next pass — with --no-install the install never runs in this pass, so
// only the file a prior install rendered can configure the sandbox.
func TestSetupSandboxPreflightNoInstallReadsEnvFile(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	// Setup derives the slug mid-run; preset it so the env file written
	// here is the same path the gate reads back.
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sandboxStageScript(t, e, "1.2.3")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "units: skipped (--no-install)") {
		t.Fatalf("out missing no-install line:\n%s", out)
	}
	if !strings.Contains(out, "sandbox preflight (QUEUE_SANDBOX=gvisor)") {
		t.Fatalf("preflight not reported from env-file knob:\n%s", out)
	}
}

func TestSetupSandboxPreflightMissingImageReportsFixNonFatal(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:1.2.3")
	t.Setenv("STUB_SANDBOX_PULL_FAIL", "No such image on the registry")

	out, hint, err := Setup(e, SetupOptions{})
	// #746: the sandbox failure is an action item — the pass still
	// completes and reports, but setup exits 2, not 0.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("missing session image must come back action-required: %v\nout:\n%s", err, out)
	}
	if !strings.Contains(out, "FAIL: session image factory-queue-factory:1.2.3: absent locally; docker pull factory-queue-factory:1.2.3 failed: No such image on the registry") {
		t.Fatalf("out missing missing-image FAIL:\n%s", out)
	}
	if !strings.Contains(out, "fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry") {
		t.Fatalf("out missing make docker-build fix:\n%s", out)
	}
	// #746: with an action pending the trailing hint is dropped — the
	// remaining-manual-actions block is the exit-2 call to action, and
	// the linger note resurfaces on the next action-free pass.
	if hint != "" {
		t.Fatalf("action-required pass must not carry a trailing hint: %q", hint)
	}
}

// A down daemon names its fix under the failure and the pass completes:
// #646 keeps the preflight from aborting setup mid-way, and #746 turns
// the same check into an action item — setup exits 2, the drain pass
// alone aborts on the report. #936's prereq stage adds its own row for
// the same condition from the earliest stage — as an action item, still
// without stopping: only a missing binary stops.
func TestSetupSandboxPreflightDaemonDownReportsFixNonFatal(t *testing.T) {
	e, _, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sandboxStageScript(t, e, "1.2.3")
	t.Setenv("STUB_SANDBOX_INFO_FAIL", "1")

	out, _, err := Setup(e, SetupOptions{NoInstall: true})
	// #746: the down daemon is an action item — the pass still
	// completes and embeds the full sandbox report.
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("down daemon must come back action-required: %v\nout:\n%s", err, out)
	}
	for _, frag := range []string{
		// #936: the earliest stage's action-required row, from the
		// same down probe the preflight runs.
		"prereqs: git ok; docker: not reachable (Cannot connect to the Docker daemon at unix:///var/run/docker.sock) — start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		"docker: action required — start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		// #646/#746: the preflight still runs behind the prereq row —
		// an unreachable daemon never aborts the pass.
		"FAIL: docker daemon reachable: Cannot connect to the Docker daemon",
		"fix: start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST",
		"FAIL: base image factory-queue-base:1.2.3: docker daemon unreachable — cannot verify",
		"FAIL: runtime runsc registered: docker daemon unreachable — cannot verify",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("out missing %q:\n%s", frag, out)
		}
	}
}

// #746 review: --check owns the no-pull sandbox variant — the docker
// image store is state a verification pass must not write, so an
// absent image is reported as the pull a full setup would run host-side
// (#723), and the docker stub's argv log must prove no `docker pull`
// ever fired.
func TestSetupCheckSandboxMissingImagePullsNothing(t *testing.T) {
	e, bin, listFile, _, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	// The knob comes from the rendered drainer env file, as a real
	// checkout holds it after a write pass.
	e.Slug = "mlhamel--second-velocity"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte("QUEUE_SANDBOX=gvisor\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("STUB_SANDBOX_NO_IMAGE", "factory-queue-factory:1.2.3")
	// A pull that slipped through would fail loudly — and the argv log
	// proves it never fired at all.
	t.Setenv("STUB_SANDBOX_PULL_FAIL", "docker pull must not run during --check")
	dockerArgvLog := filepath.Join(t.TempDir(), "docker-argv.log")
	t.Setenv("STUB_SANDBOX_LOG", dockerArgvLog)
	before := repoTreeSnapshot(t, e.RepoDir)

	out, _, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("check-mode missing image must come back action-required: %v\nout:\n%s", err, out)
	}
	if !strings.Contains(out, "FAIL: session image factory-queue-factory:1.2.3: absent locally — setup --check pulls nothing; a full setup would docker pull factory-queue-factory:1.2.3 host-side (#723)") {
		t.Fatalf("out missing no-pull missing-image FAIL:\n%s", out)
	}
	if !strings.Contains(out, "fix: run make docker-build in "+e.RepoDir+" — the local layer tag is not in any registry") {
		t.Fatalf("out missing make docker-build fix:\n%s", out)
	}
	if strings.Contains(out, "present (pulled — was missing)") {
		t.Fatalf("--check must not report a pulled image:\n%s", out)
	}
	argv, readErr := os.ReadFile(dockerArgvLog)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, line := range strings.Split(string(argv), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "pull ") {
			t.Fatalf("--check ran docker pull (%q in %s)", line, dockerArgvLog)
		}
	}
	after := repoTreeSnapshot(t, e.RepoDir)
	if !equalLines(after, before) {
		t.Fatalf("--check wrote the checkout:\nbefore: %v\nafter:  %v", before, after)
	}
}

// #746 --check zero-write: the pass mirrors every seeder read-only, so
// a fresh checkout must come back untouched — only the report block and
// the action-required exit code announce what setup would do.

// repoTreeSnapshot inventories the checkout: every regular file's
// relative path, size, mode and mtime, with `.git` skipped, sorted.
// Creations, deletions, byte changes and in-place rewrites all move the
// snapshot, so byte-equality before and after is a zero-write proof.
func repoTreeSnapshot(t *testing.T, root string) []string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		lines = append(lines, fmt.Sprintf("%s %d %04o %d", rel, info.Size(), info.Mode().Perm(), info.ModTime().UnixNano()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return lines
}
