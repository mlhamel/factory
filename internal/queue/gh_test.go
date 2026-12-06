package queue

import (
	"errors"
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
	e := &Env{TokenBin: stubTokenBody(t, dir, "printf gh-ok")}

	out, err := GhApp(e, "issue", "view", "295")
	if err != nil || out != "gh-ok" {
		t.Fatalf("out = %q, err = %v — want gh-ok, nil", out, err)
	}
}
