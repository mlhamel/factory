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
