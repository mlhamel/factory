package term

import (
	"bytes"
	"os"
	"runtime"
	"testing"
)

func TestIsTerminal(t *testing.T) {
	var buf bytes.Buffer
	if IsTerminal(&buf) {
		t.Fatalf("buffer must not count as a terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if IsTerminal(w) {
		t.Fatalf("pipe must not count as a terminal")
	}
	if runtime.GOOS == "linux" {
		devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer devnull.Close()
		if IsTerminal(devnull) {
			t.Fatalf("/dev/null must not count as a terminal")
		}
	}
}

func TestHeight(t *testing.T) {
	var buf bytes.Buffer
	if got := Height(&buf); got != 0 {
		t.Fatalf("a buffer must have no screen height, got %d", got)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if got := Height(w); got != 0 {
		t.Fatalf("a pipe must have no screen height, got %d", got)
	}
	if runtime.GOOS == "linux" {
		devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer devnull.Close()
		// TIOCGWINSZ fails on the null device: the answer is "unknown",
		// not a plausible row count.
		if got := Height(devnull); got != 0 {
			t.Fatalf("/dev/null must report no screen height, got %d", got)
		}
	}
}

func TestWidth(t *testing.T) {
	var buf bytes.Buffer
	if got := Width(&buf); got != 0 {
		t.Fatalf("a buffer must have no screen width, got %d", got)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if got := Width(w); got != 0 {
		t.Fatalf("a pipe must have no screen width, got %d", got)
	}
	if runtime.GOOS == "linux" {
		devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer devnull.Close()
		if got := Width(devnull); got != 0 {
			t.Fatalf("/dev/null must report no screen width, got %d", got)
		}
	}
}
