package queue

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func stubTokenBody(t *testing.T, dir, body string) string {
	t.Helper()
	tokenPath := filepath.Join(dir, "gh-app-token")
	stubBin(t, dir, "gh-app-token", body)
	return tokenPath
}

func TestGhAppSurfacesTheHelperStderrOnFailure(t *testing.T) {
	dir := t.TempDir()
	e := &Env{TokenBin: stubTokenBody(t, dir, "printf 'boom: not accessible' >&2\nexit 3")}

	out, err := GhApp(e, "issue", "close", "295", "--reason", "not planned")
	if err == nil {
		t.Fatal("the stub exits 3 — err must not be nil")
	}
	want := "exit status 3: boom: not accessible"
	if err.Error() != want {
		t.Fatalf("err = %q — want %q (the helper stderr must ride along)", err.Error(), want)
	}
	if out != "" {
		t.Fatalf("out = %q — the stub writes nothing to stdout", out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("errors.As must still reach the *exec.ExitError with code 3 — got %#v", err)
	}
}

func TestGhAppSilentFailureKeepsThePlainMessage(t *testing.T) {
	dir := t.TempDir()
	e := &Env{TokenBin: stubTokenBody(t, dir, "exit 1")}

	_, err := GhApp(e, "issue", "close", "295")
	if err == nil || err.Error() != "exit status 1" {
		t.Fatalf("err = %v — without a helper stderr the message stays plain", err)
	}
}

func TestGhAppSuccessUnchanged(t *testing.T) {
	dir := t.TempDir()
	bin := stubPath(t)
	stubBin(t, bin, "gh", "printf gh-ok")
	e := &Env{TokenBin: stubTokenBody(t, dir, "printf tok")}

	out, err := GhApp(e, "issue", "view", "295")
	if err != nil || out != "gh-ok" {
		t.Fatalf("out = %q, err = %v — want gh-ok, nil", out, err)
	}
}

// The env that reproduces #374: HOME unset, XDG_STATE_HOME
// set-but-empty — gh falls back to a CWD-relative .local/state/gh
// and a full-run spawn leaves device-id inside the package dir.
func TestGhVersionProbeLeavesNoGhStateInTestCwd(t *testing.T) {
	if !lookPath("gh") {
		t.Skip("gh not installed")
	}
	home, had := os.LookupEnv("HOME")
	if had {
		os.Unsetenv("HOME")
		// A deferred t.Setenv would unset HOME on cleanup: it
		// snapshots at call time, when HOME is already gone.
		t.Cleanup(func() { os.Setenv("HOME", home) })
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Chdir(t.TempDir())

	ghVersion()

	if _, err := os.Stat(".local"); !os.IsNotExist(err) {
		t.Fatalf("ghVersion left .local in the test CWD (stat: %v) — the probe must pin its own home (#374)", err)
	}
}
