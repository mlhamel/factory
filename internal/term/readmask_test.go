package term

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// The pipe path is the only cross-platform ReadMasked path a test can
// exercise in-process: no TTY, no echo to suppress — the plain line
// read. Each case gets its own pipe so the writer side controls the
// terminator exactly; the no-newline case closes the writer first, the
// only way a pipe read reaches EOF.
func TestReadMaskedPipe(t *testing.T) {
	cases := []struct {
		name   string
		raw    string
		closed bool
		want   string
	}{
		{"terminated line", "sk-ant-01\n", false, "sk-ant-01"},
		{"no trailing newline", "sk-ant-02", true, "sk-ant-02"},
		{"terminator only", "\n", false, ""},
		{"crlf pair", "sk-ant-03\r\n", false, "sk-ant-03"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, werr := w.WriteString(tc.raw); werr != nil {
				t.Fatal(werr)
			}
			if tc.closed {
				if werr := w.Close(); werr != nil {
					t.Fatal(werr)
				}
			} else {
				defer w.Close()
			}
			got, err := ReadMasked(r)
			if err != nil {
				t.Fatalf("pipe read must not error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("ReadMasked = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadMaskedUnsupportedPlatform(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("the stub only applies to non-linux builds")
	}
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, err = ReadMasked(f)
	if err == nil {
		t.Fatal("non-linux platforms must refuse rather than risk an echo")
	}
	if !strings.Contains(err.Error(), runtime.GOOS) {
		t.Fatalf("error must name the platform: %v", err)
	}
}
