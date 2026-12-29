package telemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var rollupNow = time.Date(2026, 12, 7, 6, 0, 0, 0, time.UTC)

func rollupWriteLog(t *testing.T, e *Env, lines ...string) {
	t.Helper()
	path := filepath.Join(e.Root, "costs.jsonl")
	content := ""
	if len(lines) > 0 {
		content = strings.Join(lines, "\n") + "\n"
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rollupLine(t time.Time, repo string, issue int, tokIn, tokOut, durS any, outcome string) string {
	issueTxt := "null"
	if issue > 0 {
		issueTxt = fmt.Sprint(issue)
	}
	return fmt.Sprintf(`{"time":%q,"repo":%q,"issue":%s,"kind":"issue","model":"stub/model",`+
		`"tokens_in":%s,"tokens_out":%s,"duration_s":%s,"outcome":%q}`,
		t.UTC().Format(time.RFC3339), repo, issueTxt, rollupNum(tokIn), rollupNum(tokOut),
		rollupNum(durS), outcome)
}

func rollupNum(v any) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(v)
}

func TestRollupUnknownArgDiesWithUsage(t *testing.T) {
	for _, args := range [][]string{{"--json"}, {"extra"}} {
		out, err := Rollup(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		want := fmt.Sprintf("rollup: unknown argument '%s'\nusage: factory rollup",
			args[len(args)-1])
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestRollupMissingFileQuiet(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("missing file should not die: %v", err)
	}
	want := fmt.Sprintf(
		"no cost entries in the last 14 days in %s (0 line(s) read)",
		filepath.Join(e.Root, "costs.jsonl"))
	if !strings.Contains(out, want) {
		t.Fatalf("missing file output:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

func TestRollupEmptyFileQuiet(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	rollupWriteLog(t, e, []string{}...)
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("empty file should not die: %v", err)
	}
	if !strings.Contains(out, "no cost entries") || !strings.Contains(out, "(0 line(s) read)") {
		t.Fatalf("empty file output:\n%s", out)
	}
	if strings.Contains(out, "repo") {
		t.Fatalf("empty file should not print the table:\n%s", out)
	}
}

func TestRollupUndatedOnlyQuiet(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	rollupWriteLog(t, e, `{"repo":"mlhamel/zeta","outcome":"pr"}`)
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("undated-only log should not die: %v", err)
	}
	want := fmt.Sprintf(
		"no cost entries in the last 14 days in %s (1 line(s) read, 1 undated skipped)",
		filepath.Join(e.Root, "costs.jsonl"))
	if !strings.Contains(out, want) {
		t.Fatalf("undated-only output:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

// TestRollupRoundTripWriterAndNumericIssue is the #1162 acceptance
// round trip: AppendCost (the writer) serializes issue as a JSON
// string ("1162"), and the rollup lens must decode those lines with
// skipped == 0 — plus the legacy bare-number form (1162) older logs
// carry, both through the one shared reader (readCostEntries) stats
// also uses.
func TestRollupRoundTripWriterAndNumericIssue(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	e.CostFile = filepath.Join(e.Root, "costs.jsonl")

	// Legacy log line first (bare number), then the writer appends its
	// own record (string issue; AppendCost creates the file on demand).
	rollupWriteLog(t, e, rollupLine(rollupNow.Add(-2*time.Hour), "mlhamel/factory", 1162, nil, nil, 60, "timeout"))
	tokIn := int64(1200)
	if err := AppendCost(e, costRecord{
		Time: rollupNow.Add(-time.Hour).UTC().Format(time.RFC3339),
		Repo: "mlhamel/factory", Issue: "1162", Kind: "pass",
		Model: "stub/model", TokensIn: &tokIn, DurationS: 42.5,
		Outcome: "pr",
	}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}

	// Reader level: the shared read sees both forms, nothing skipped.
	entries, read, skipped, err := readCostEntries(e.CostFile)
	if err != nil {
		t.Fatalf("readCostEntries: %v", err)
	}
	if read != 2 || skipped != 0 || len(entries) != 2 {
		t.Fatalf("round trip: want read 2, skipped 0, 2 entries; got read %d, skipped %d, %d entries",
			read, skipped, len(entries))
	}
	if got := rollupLabel(entries[0]); got != "mlhamel/factory #1162" {
		t.Fatalf("numeric-form label = %q", got)
	}
	if got := rollupLabel(entries[1]); got != "mlhamel/factory #1162" {
		t.Fatalf("writer-form label = %q", got)
	}

	// Lens level: the rollup output counts both lines, reports no
	// malformed skips, and resolves the writer's string form to the
	// #1162 label.
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("runRollup: %v", err)
	}
	if !strings.Contains(out, "#1162") || !strings.Contains(out, "2 line(s) read") {
		t.Fatalf("rollup output must count both lines under #1162:\n%s", out)
	}
	if strings.Contains(out, "malformed") {
		t.Fatalf("writer output must not be skipped:\n%s", out)
	}
}

func TestRollupPerRepoTableAndTimeouts(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	rollupWriteLog(t, e,
		rollupLine(rollupNow.Add(-24*time.Hour), "mlhamel/alpha", 300, 1000, 500, 300, "pr"),
		rollupLine(rollupNow.Add(-48*time.Hour), "mlhamel/alpha", 299, nil, nil, 600, "timeout"),
		rollupLine(rollupNow.Add(-12*time.Hour), "mlhamel/gamma", 260, nil, nil, 300, "timeout"),
		rollupLine(rollupNow.Add(-72*time.Hour), "mlhamel/beta", 280, 800, nil, 120, "timeout"),
		rollupLine(rollupNow.Add(-96*time.Hour), "mlhamel/beta", 279, 1200, 0, 240, "pr"),
		rollupLine(rollupNow.Add(-18*time.Hour), "mlhamel/epsilon", 250, 100, 0, 60, "pr"),
		rollupLine(rollupNow.Add(-8*24*time.Hour), "mlhamel/epsilon", 240, 100, 0, 60, "pr"),
		rollupLine(rollupNow.Add(-8*24*time.Hour), "mlhamel/alpha", 290, 1000, 0, 1000, "pr"),
		rollupLine(rollupNow.Add(-9*24*time.Hour), "mlhamel/beta", 270, nil, nil, 200, "timeout"),
		rollupLine(rollupNow.Add(-10*24*time.Hour), "mlhamel/delta", 230, 5000, 0, 100, "pr"),
		"not json at all",
		`{"repo":"mlhamel/zeta","outcome":"pr"}`,
	)
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("rollup died: %v", err)
	}

	wants := []string{
		"rollup of 7-day cost windows ending 2026-12-07 06:00 UTC",
		"mlhamel/alpha", "1.5k", "15m", "up (tok)",
		"mlhamel/beta", "2.0k", "6m", "up (dur)",
		"mlhamel/delta", "n/a", "down (count)",
		"mlhamel/epsilon", "flat (tok)",
		"mlhamel/gamma", "up (count)",
		"timeout-killed sessions (7d): 3 · spend where tokens known: 800",
		"mlhamel/beta #280 — 2m, 800",
		"mlhamel/alpha #299 — 10m, tok unknown",
		"mlhamel/gamma #260 — 5m, tok unknown",
		"12 line(s) read · 1 malformed skipped · 1 undated skipped",
	}
	for _, frag := range wants {
		if !strings.Contains(out, frag) {
			t.Fatalf("output missing %q:\n%s", frag, out)
		}
	}

	for _, tc := range []struct{ repo, cols string }{
		{"mlhamel/alpha", "mlhamel/alpha 1.5k 15m 2 1 up (tok)"},
		{"mlhamel/beta", "mlhamel/beta 2.0k 6m 2 1 up (dur)"},
		{"mlhamel/delta", "mlhamel/delta n/a n/a 0 1 down (count)"},
		{"mlhamel/epsilon", "mlhamel/epsilon 100 1m 1 1 flat (tok)"},
		{"mlhamel/gamma", "mlhamel/gamma n/a 5m 1 0 up (count)"},
	} {
		got := rollupRow(out, tc.repo)
		if got != tc.cols {
			t.Fatalf("row repo %q columns:\nwant: %q\ngot:  %q", tc.repo, tc.cols, got)
		}
	}
}

func rollupRow(out, repo string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), repo) {
			return strings.Join(strings.Fields(line), " ")
		}
	}
	return ""
}

func TestRollupCostFileOverride(t *testing.T) {
	other := t.TempDir()
	path := filepath.Join(other, "elsewhere.jsonl")
	e := &Env{Root: t.TempDir()}
	costOverride := path
	t.Setenv("QUEUE_COST_FILE", costOverride)
	content := rollupLine(rollupNow.Add(-time.Hour), "mlhamel/override", 900, 10, 0, 30, "pr") + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("rollup died: %v", err)
	}
	if !strings.Contains(out, "mlhamel/override") {
		t.Fatalf("override log ignored:\n%s", out)
	}
	if !strings.Contains(out, "source: "+path) {
		t.Fatalf("footer must name the override path:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(e.Root, "costs.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("default log should not exist under the state root: %v", err)
	}
}

func TestRollupDefaultPathUnderRoot(t *testing.T) {
	e := &Env{Root: t.TempDir()}
	t.Setenv("QUEUE_COST_FILE", "")
	rollupWriteLog(t, e, rollupLine(rollupNow.Add(-time.Hour), "mlhamel/local", 901, 10, 0, 30, "pr"))
	out, err := runRollup(e, rollupNow)
	if err != nil {
		t.Fatalf("rollup died: %v", err)
	}
	want := "source: " + filepath.Join(e.Root, "costs.jsonl")
	if !strings.Contains(out, want) {
		t.Fatalf("footer:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

func TestRollupFormatHelpers(t *testing.T) {
	tok := map[int64]string{
		0:         "0",
		999:       "999",
		1234:      "1.2k",
		1500:      "1.5k",
		9999:      "10.0k",
		2_500_000: "2.5M",
	}
	for in, want := range tok {
		if got := rollupTok(in); got != want {
			t.Fatalf("rollupTok(%d) = %q, want %q", in, got, want)
		}
	}
	dur := map[float64]string{
		0:    "0m",
		30:   "<1m",
		59:   "<1m",
		90:   "1m",
		3600: "1h",
		5400: "1h30m",
		-5:   "0m",
	}
	for in, want := range dur {
		if got := rollupDur(in); got != want {
			t.Fatalf("rollupDur(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestRollupTokenParsing(t *testing.T) {
	cases := map[string]int64{
		"":                 0,
		"   ":              0,
		" 833 ":            833,
		"1000":             1000,
		"not-a-number":     0,
		"-5":               0,
		"9007199254740993": 9007199254740993,
	}
	for in, want := range cases {
		if got := rollupParseInt(in); got != want {
			t.Fatalf("rollupParseInt(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestRollupTrendBoundsAndBases(t *testing.T) {
	cases := []struct {
		name string
		s    rollupStats
		want string
	}{
		{"both empty", rollupStats{}, "flat (count)"},
		{"cur only", rollupStats{curSessions: 3}, "up (count)"},
		{"prev only", rollupStats{prevSessions: 3}, "down (count)"},
		{"tok up", rollupStats{curSessions: 1, prevSessions: 1, curTokKnown: 1, prevTokKnown: 1, curTok: 2000, prevTok: 1000}, "up (tok)"},
		{"tok flat within 10%", rollupStats{curSessions: 1, prevSessions: 1, curTokKnown: 1, prevTokKnown: 1, curTok: 1000, prevTok: 1050}, "flat (tok)"},
		{"tok down", rollupStats{curSessions: 1, prevSessions: 1, curTokKnown: 1, prevTokKnown: 1, curTok: 500, prevTok: 1000}, "down (tok)"},
		{"dur up", rollupStats{curSessions: 1, prevSessions: 1, curDurKnown: 1, prevDurKnown: 1, curTokKnown: 1, curDur: 200, prevDur: 100}, "up (dur)"},
		{"count fallback", rollupStats{curSessions: 2, prevSessions: 2, curTokKnown: 1}, "flat (count)"},
	}
	for _, tc := range cases {
		if got := rollupTrend(&tc.s); got != tc.want {
			t.Fatalf("%s: rollupTrend = %q, want %q", tc.name, got, tc.want)
		}
	}
}
