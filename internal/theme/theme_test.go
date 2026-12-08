package theme

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"testing"
)

func TestCodesMirrorBannerSh(t *testing.T) {
	cases := []struct {
		name string
		got  int
		want int
	}{
		{"or", Or, 220},
		{"accent", Accent, 214},
		{"laiton", Laiton, 178},
		{"cuivre", Cuivre, 173},
		{"bronze", Bronze, 137},
		{"brique", Brique, 124},
		{"fer", Fer, 240},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s: want %d, got %d (banner.sh:62)", tc.name, tc.want, tc.got)
		}
	}
}

func TestFullPaletteSequences(t *testing.T) {
	if full.Reset != "\033[0m" {
		t.Errorf("Reset: want %q, got %q", "\033[0m", full.Reset)
	}
	cases := []struct {
		role string
		seq  string
		code int
	}{
		{"or", full.Or, Or},
		{"accent", full.Accent, Accent},
		{"laiton", full.Laiton, Laiton},
		{"cuivre", full.Cuivre, Cuivre},
		{"bronze", full.Bronze, Bronze},
		{"brique", full.Brique, Brique},
		{"fer", full.Fer, Fer},
	}
	for _, tc := range cases {
		want := "\033[38;5;" + strconv.Itoa(tc.code) + "m"
		if tc.seq != want {
			t.Errorf("%s: want %q, got %q", tc.role, want, tc.seq)
		}
	}
	wantWave := [7]string{
		"\033[38;5;220m", "\033[38;5;214m", "\033[38;5;178m", "\033[38;5;173m",
		"\033[38;5;137m", "\033[38;5;124m", "\033[38;5;240m",
	}
	if full.Wave != wantWave {
		t.Errorf("Wave: want %q, got %q", wantWave, full.Wave)
	}
}

func TestForGate(t *testing.T) {
	orig := Probe
	defer func() { Probe = orig }()
	cases := []struct {
		name      string
		tty       bool
		noColor   string
		wantPlain bool
	}{
		{"tty colors", true, "", false},
		{"tty under NO_COLOR=1 is plain", true, "1", true},
		{"tty under NO_COLOR=0 is plain", true, "0", true},
		{"pipe is plain", false, "", true},
		{"pipe under NO_COLOR is plain", false, "1", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			Probe = func(io.Writer) bool { return tc.tty }
			p := For(&bytes.Buffer{})
			if got := p.Reset == ""; got != tc.wantPlain {
				t.Fatalf("plain bytes: want %t, got %t", tc.wantPlain, got)
			}
		})
	}
}

func TestForRealWriters(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	if p := For(&bytes.Buffer{}); p != (Palette{}) {
		t.Errorf("a bytes.Buffer is no terminal: want zero palette, got %+v", p)
	}
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skipf("cannot open /dev/null: %v", err)
	}
	defer devnull.Close()
	if p := For(devnull); p != (Palette{}) {
		t.Errorf("/dev/null is no terminal: want zero palette, got %+v", p)
	}
}
