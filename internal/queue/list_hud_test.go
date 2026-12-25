package queue

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/theme"
)

// hudPalette is a sentinel palette: each role prints its own marker so
// a wrong field in a wrap fails loudly instead of blending in.
var hudPalette = theme.Palette{
	Or:     "<or>",
	Accent: "<acc>",
	Laiton: "<lai>",
	Cuivre: "<cui>",
	Bronze: "<b>",
	Brique: "<bri>",
	Fer:    "<f>",
	Reset:  "<r>",
	Wave:   [7]string{"<w0>", "<w1>", "<w2>", "<w3>", "<w4>", "<w5>", "<w6>"},
}

func TestRoleColor(t *testing.T) {
	cases := map[string]string{
		"working": "<acc>",
		"ready":   "<or>",
		"done":    "<lai>",
		"human":   "<bri>",
		"other":   "",
		"":        "",
	}
	for role, want := range cases {
		if got := roleColor(hudPalette, role); got != want {
			t.Errorf("roleColor(%q): got %q want %q", role, got, want)
		}
	}
	if got := roleColor(theme.Palette{}, "working"); got != "" {
		t.Errorf("zero palette: got %q want \"\"", got)
	}
}

func TestContextLineHUD(t *testing.T) {
	e := &Env{Repo: "mlhamel/factory", HUD: hudPalette}
	got, want := e.ContextLine(), "queue: repo <or>mlhamel/factory<r> · dir <f>.<r>"
	if got != want {
		t.Fatalf("HUD context line:\n got %q\nwant %q", got, want)
	}
	plain := &Env{Repo: "mlhamel/factory"}
	got, want = plain.ContextLine(), "queue: repo mlhamel/factory · dir ."
	if got != want {
		t.Fatalf("plain context line:\n got %q\nwant %q", got, want)
	}
}

func TestListRowHUD(t *testing.T) {
	issue := ghIssue{Number: 70, Title: "Do the thing"}
	timelines := labeledSinceIndex{}
	e := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), HUD: hudPalette}
	got, want := listRow(e, "working", "🔄", issue, timelines, nil, nil, nil, nil),
		"  <b>#70<r> Do the thing\n    🔄 since <b>unknown<r> · <f>n/a<r> · log <f>-<r>\n"
	if got != want {
		t.Fatalf("working row:\n got %q\nwant %q", got, want)
	}
	got, want = listRow(e, "ready", "🟢", issue, timelines, nil, nil, nil, nil),
		"  <b>#70<r> Do the thing\n    🟢 armed <b>unknown<r> · <f>n/a<r> · log <f>-<r>\n"
	if got != want {
		t.Fatalf("ready row:\n got %q\nwant %q", got, want)
	}
	zero := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir()}
	got, want = listRow(zero, "working", "🔄", issue, timelines, nil, nil, nil, nil),
		"  #70 Do the thing\n    🔄 since unknown · n/a · log -\n"
	if got != want {
		t.Fatalf("plain row:\n got %q\nwant %q", got, want)
	}
}

// TestListWaveRuleHUD pins the animated wave under the list header:
// the shared waveRule lands right after the title, shifted by the
// watch tick the CLI parks in Env.WavePhase.
func TestListWaveRuleHUD(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:      "mlhamel/factory",
		LogDir:    t.TempDir(),
		TokenBin:  filepath.Join(bin, "gh-app-token"),
		UnitDir:   t.TempDir(),
		HUD:       hudPalette,
		WavePhase: 2,
	}
	out, err := List(e)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	want := "factory list (<or>mlhamel/factory<r>)\n" + hudWave(hudPalette, 2) + "\n"
	if !strings.HasPrefix(out, want) {
		t.Fatalf("list wave rule:\n got %q\nwant prefix %q", out, want)
	}
}

// TestListWaveRulePlainBytes pins the rule's own vanish: at a nonzero
// watch phase the zero palette still contributes zero bytes — no rule,
// no dashes, no blank line.
func TestListWaveRulePlainBytes(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:      "mlhamel/factory",
		LogDir:    t.TempDir(),
		TokenBin:  filepath.Join(bin, "gh-app-token"),
		UnitDir:   t.TempDir(),
		WavePhase: 3,
	}
	out, err := List(e)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if strings.ContainsAny(out, "\033─") {
		t.Fatalf("zero palette must drop the rule entirely, got %q", out)
	}
}

func TestListHUDPlainBytes(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, err := List(e)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if strings.Contains(out, "\033") {
		t.Fatalf("zero palette leaked escape bytes: %q", out)
	}
}
