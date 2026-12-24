package queue

import (
	"bytes"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

// fullHUD stubs the theme probe so a queue test can obtain the full
// steampunk palette without a terminal, restoring it on cleanup.
func fullHUD(t *testing.T) theme.Palette {
	t.Helper()
	orig := theme.Probe
	t.Cleanup(func() { theme.Probe = orig })
	theme.Probe = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "")
	p := theme.For(&bytes.Buffer{})
	if p.Reset == "" {
		t.Fatal("stubbed terminal probe must yield the full palette")
	}
	return p
}

// hudWave renders waveRule's expected body for a full palette.
func hudWave(p theme.Palette, phase int) string {
	var b strings.Builder
	for i := 0; i < 21; i++ {
		b.WriteString(p.Wave[(i+phase)%len(p.Wave)])
		b.WriteString("─")
	}
	b.WriteString(p.Reset)
	return b.String()
}

func TestWaveRule(t *testing.T) {
	if got := waveRule(theme.Palette{}, 7); got != "" {
		t.Fatalf("off palette: want nothing, got %q", got)
	}
	p := fullHUD(t)
	if got := waveRule(p, 0); got != hudWave(p, 0)+"\n" {
		t.Fatalf("wave rule:\n got %q\nwant %q", got, hudWave(p, 0)+"\n")
	}
	if got := waveRule(p, 3); got != hudWave(p, 3)+"\n" {
		t.Fatalf("shifted wave rule:\n got %q\nwant %q", got, hudWave(p, 3)+"\n")
	}
}

// TestStatusHUDPlainBytes pins the guardrail on the status surface: an
// Env carrying the zero palette — every test Env, piped runs, CI —
// must produce byte-plain output.
func TestStatusHUDPlainBytes(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, _ := Status(e)
	if strings.Contains(out, "\033") {
		t.Fatalf("zero HUD must stay byte-plain, got %q", out)
	}
}

// TestStatusHUDColored re-runs the TestStatusFull fixture against a
// full palette: counters wear or/accent/cuivre, the working session
// line dims to fer, the wave rule lands under the summary, and the
// bottom line stays untouched.
func TestStatusHUDColored(t *testing.T) {
	p := fullHUD(t)
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")
	writeStubData(t, data, "count-agent-blocked", "0\n")
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
		HUD:      p,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		hudWave(p, 0) + "\n" +
		"queue: workers " + p.Accent + "0/2" + p.Reset + " busy (slot-0: free, slot-1: free); max_parallel 2 — default\n" +
		"queue: respond worker: free — slot-respond\n" +
		"queue: " + p.Or + "3" + p.Reset + " ready, " +
		p.Accent + "1" + p.Reset + " working, " +
		p.Cuivre + "0" + p.Reset + " blocked\n" +
		p.Fer + "queue: #77 — 60% (3/5 criteria)" + p.Reset + "\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// TestStatusHUDNextPassBronze colors the next-pass clock and duration,
// and the started-session clock, in bronze.
func TestStatusHUDNextPassBronze(t *testing.T) {
	p := fullHUD(t)
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	e := &Env{
		Slug:        "tester",
		LogDir:      t.TempDir(),
		UnitDir:     t.TempDir(),
		LockFile:    filepath.Join(t.TempDir(), "drain.lock"),
		MaxParallel: "2",
		HUD:         p,
	}
	writeNextPassTimer(t, e, "*:0/5")
	writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	got := passProgressLine(e, "active", instanceServiceName(e))
	want := "queue: next pass at " + p.Bronze + "10:25" + p.Reset +
		" (" + p.Bronze + "in 2 min" + p.Reset + ")" +
		"; a pass is running now (2 sessions, started " + p.Bronze + "10:00" + p.Reset + ")"
	if got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
}
