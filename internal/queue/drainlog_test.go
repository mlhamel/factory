package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTeeDrainLogAppends(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drain.log")
	teeDrainLog(&Env{DrainFile: path}, "queue: hello")
	teeDrainLog(&Env{DrainFile: path}, "queue: world\n")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "queue: hello\nqueue: world\n"; got != want {
		t.Fatalf("drain log:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestTeeDrainLogDisabledWithoutPath(t *testing.T) {
	teeDrainLog(nil, "queue: silent")
	teeDrainLog(&Env{Root: t.TempDir()}, "queue: silent")
}

func TestTeeDrainLogRotatesAtOneMiB(t *testing.T) {
	path := filepath.Join(t.TempDir(), "drain.log")
	big := strings.Repeat("x", drainRotateBytes)
	if err := os.WriteFile(path, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	teeDrainLog(&Env{DrainFile: path}, "after-rotate")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "after-rotate\n" {
		t.Fatalf("rotated drain log: want %q, got %q", "after-rotate\n", string(data))
	}
	old, err := os.ReadFile(path + ".1")
	if err != nil {
		t.Fatal(err)
	}
	if len(old) != len(big) {
		t.Fatalf("drain.log.1: want %d bytes, got %d", len(big), len(old))
	}
}

func TestDrainFileDefaultAndOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_BOT_USER", "")

	e := WithTarget("a/b", "")
	if want := filepath.Join(e.Root, "drain.log"); e.DrainFile != want {
		t.Errorf("DrainFile = %q, want %q (state root, next to the cost log)", e.DrainFile, want)
	}

	custom := filepath.Join(home, "custom-drain.log")
	t.Setenv("QUEUE_RUN_LOG", custom)
	e = WithTarget("a/b", "")
	if e.DrainFile != custom {
		t.Errorf("DrainFile = %q, want the QUEUE_RUN_LOG override to survive --repo", e.DrainFile)
	}
}
