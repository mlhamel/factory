package queue

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBinaryStampChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(path, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, err := stampFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if stamp.path != path {
		t.Fatalf("stamp records the file path, got %q", stamp.path)
	}
	if stamp.changed() {
		t.Fatal("an untouched file must not report a change")
	}
	if err := os.WriteFile(path, []byte("a much newer binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !stamp.changed() {
		t.Fatal("a rewritten binary must report a change")
	}
	future := time.Now().Add(5 * time.Minute)
	if err := os.Chtimes(path, future, future); err != nil {
		t.Fatal(err)
	}
	if !stamp.changed() {
		t.Fatal("a same-size binary with a new mtime must report a change")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if stamp.changed() {
		t.Fatal("a missing file is not a change — the loop keeps watching until an install restores it")
	}
}

func TestBinaryWatchAction(t *testing.T) {
	path := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(path, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	stamp, err := stampFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("INVOCATION_ID", "unit-run")
	w := binaryWatch{stamp: stamp}
	if act := w.check(); act != "" {
		t.Fatalf("before any change the check stays quiet, got %q", act)
	}
	if err := os.WriteFile(path, []byte("v2 the install"), 0o755); err != nil {
		t.Fatal(err)
	}
	if act := w.check(); act != "exit" {
		t.Fatalf("under systemd a replaced binary ends the loop, got %q", act)
	}
	if act := w.check(); act != "" {
		t.Fatalf("the pickup fires once, got %q on the next boundary", act)
	}
	// A manually started loop only notes: no exit without systemd.
	t.Setenv("INVOCATION_ID", "")
	w2 := binaryWatch{stamp: stamp, off: true}
	if act := w2.check(); act != "" {
		t.Fatalf("a disarmed watch stays quiet, got %q", act)
	}
	w2.off = false
	if act := w2.check(); act != "note" {
		t.Fatalf("without systemd the loop notes the manual restart, got %q", act)
	}
	if w2.check() != "" {
		t.Fatal("the note fires once, not on every boundary")
	}
}

func TestNewBinaryWatchStampsSelf(t *testing.T) {
	w := newBinaryWatch()
	if w.off {
		t.Fatal("the running test binary always stamps")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if w.stamp.path != self {
		t.Fatalf("the watch stamps the running executable, got %q want %q", w.stamp.path, self)
	}
	if w.check() != "" {
		t.Fatal("an unchanged binary never trips the check")
	}
}

func TestBinaryWatchForStamps(t *testing.T) {
	t.Setenv("INVOCATION_ID", "")
	if w := binaryWatchFor(binaryStamp{}); !w.off || w.check() != "" {
		t.Fatal("a stamp without a path leaves nothing to watch and stays disarmed")
	}
	path := filepath.Join(t.TempDir(), "factory")
	w := binaryWatchFor(binaryStamp{path: path})
	if w.off {
		t.Fatal("a path-only stamp stays armed")
	}
	if act := w.check(); act != "" {
		t.Fatalf("a missing file never trips the check, got %q", act)
	}
	if err := os.WriteFile(path, []byte("installed"), 0o755); err != nil {
		t.Fatal(err)
	}
	if act := w.check(); act != "note" {
		t.Fatalf("a file appearing at the path is the install pickup, got %q", act)
	}
	if w.check() != "" {
		t.Fatal("the path-only stamp pickup fires once too")
	}
}
