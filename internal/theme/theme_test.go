package theme

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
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

func TestRoleHelpersEmitCodes(t *testing.T) {
	cases := []struct {
		name string
		got  string
		code int
	}{
		{"Heading", Heading(full, "x"), Or},
		{"Working", Working(full, "x"), Accent},
		{"Done", Done(full, "x"), Laiton},
		{"Blocked", Blocked(full, "x"), Cuivre},
		{"Alarm", Alarm(full, "x"), Brique},
		{"Stamp", Stamp(full, "x"), Bronze},
		{"Dim", Dim(full, "x"), Fer},
	}
	for _, tc := range cases {
		want := "\033[38;5;" + strconv.Itoa(tc.code) + "mx\033[0m"
		if tc.got != want {
			t.Errorf("%s: want %q, got %q", tc.name, want, tc.got)
		}
	}
}

func TestRoleHelpersZeroPalette(t *testing.T) {
	p := Palette{}
	for _, s := range []string{"plain", "", "a\tb"} {
		for name, got := range map[string]string{
			"Heading": Heading(p, s),
			"Working": Working(p, s),
			"Done":    Done(p, s),
			"Blocked": Blocked(p, s),
			"Alarm":   Alarm(p, s),
			"Stamp":   Stamp(p, s),
			"Dim":     Dim(p, s),
		} {
			if got != s {
				t.Errorf("%s(zero palette): want plain %q through, got %q", name, s, got)
			}
		}
	}
}

func TestRuleMatchesWaveRule(t *testing.T) {
	cases := []int{0, 3, 6, 8}
	for _, phase := range cases {
		want := waveRuleShape(full, phase)
		if got := Rule(full, phase); got != want {
			t.Errorf("Rule(phase %d): want %q, got %q", phase, want, got)
		}
	}
	if got := Rule(Palette{}, 4); got != "" {
		t.Errorf("Rule(zero palette): want empty, got %q", got)
	}
}

// waveRuleShape rebuilds the reference separator the status HUD draws
// (waveRule): the wave swept across 21 rule runes, reset at the end.
func waveRuleShape(p Palette, phase int) string {
	var b strings.Builder
	for i := 0; i < 21; i++ {
		b.WriteString(p.Wave[(i+phase)%len(p.Wave)])
		b.WriteString("─")
	}
	b.WriteString(p.Reset)
	return b.String() + "\n"
}
