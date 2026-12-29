package telemetry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

// statsEnv builds a hermetic stats target: no QUEUE_COST_FILE override
// and a private HOME so the all-repos scan (stateQueueBase) sees only
// what the test writes, whatever the runner's real state dir holds.
func statsEnv(t *testing.T) *Env {
	t.Helper()
	t.Setenv("QUEUE_COST_FILE", "")
	t.Setenv("QUEUE_PRICING_FILE", "")
	t.Setenv("HOME", t.TempDir())
	return &Env{Root: t.TempDir()}
}

func statsWriteLog(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func statsWriteRoot(t *testing.T, e *Env, lines ...string) {
	t.Helper()
	statsWriteLog(t, filepath.Join(e.Root, "costs.jsonl"), lines...)
}

// statsLine renders one costs.jsonl record. issue carries the raw JSON
// value ("714" a writer-style string, "714" a bare number, "" for a
// session without one); empty repo/kind/model fields are omitted so a
// line can exercise the blanks-gather-under-<unknown> paths.
func statsLine(stamp, repo, issue, kind, model, outcome string, tokIn, tokOut, dur any) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`{"time":%q`, stamp))
	if repo != "" {
		b.WriteString(fmt.Sprintf(`,"repo":%q`, repo))
	}
	if issue != "" {
		b.WriteString(`,"issue":` + issue)
	}
	if kind != "" {
		b.WriteString(fmt.Sprintf(`,"kind":%q`, kind))
	}
	if model != "" {
		b.WriteString(fmt.Sprintf(`,"model":%q`, model))
	}
	b.WriteString(fmt.Sprintf(`,"tokens_in":%s,"tokens_out":%s,"duration_s":%s,"outcome":%q}`,
		rollupNum(tokIn), rollupNum(tokOut), rollupNum(dur), outcome))
	return b.String()
}

// statsLineDigest is statsLine plus the #1198 identity fields; empty
// digests are omitted (a legacy spelling again, hand-fed this time).
func statsLineDigest(stamp, repo, issue, kind, model, outcome, modelDigest, promptDigest string, tokIn, tokOut, dur any) string {
	base := statsLine(stamp, repo, issue, kind, model, outcome, tokIn, tokOut, dur)
	extra := ""
	for _, kv := range [][2]string{{"model_digest", modelDigest}, {"prompt_digest", promptDigest}} {
		if kv[1] != "" {
			// Trailing comma: the injection lands right before
			// "time", whose separator the field itself provides.
			extra += fmt.Sprintf("%q:%q,", kv[0], kv[1])
		}
	}
	if extra == "" {
		return base
	}
	return strings.Replace(base, `{"time`, `{`+extra+`"time`, 1)
}

// statsStampAgo makes an RFC3339 stamp now-hoursAgo hours old.
func statsStampAgo(hoursAgo float64) string {
	return time.Now().UTC().Add(-time.Duration(hoursAgo * float64(time.Hour))).Format(time.RFC3339)
}

// statsKeyOf computes the group key a stamp lands in, exactly the way
// statsCollect does.
func statsKeyOf(group, stamp string) string {
	t, _ := rollupTime(stamp)
	return statsPeriodKey(group, t)
}

// trendStampAgo stamps a moment weeksAgo weeks back, measured from the
// current week's Monday: weeks ago land mid-week (Thursday, local) so
// the entry always buckets into that week's trend cell whatever weekday
// the test runs on; 0 stays inside [Monday, now) — normally 30min ago.
func trendStampAgo(weeksAgo int) string {
	now := time.Now().Local()
	mon := now.AddDate(0, 0, -(int(now.Weekday())+6)%7)
	if weeksAgo <= 0 {
		t := now.Add(-30 * time.Minute)
		if t.Before(mon) {
			t = mon.Add(now.Sub(mon) / 2)
		}
		return t.Format(time.RFC3339)
	}
	return mon.AddDate(0, 0, 3-7*weeksAgo).Format(time.RFC3339)
}

func trendStampFixed(weeksAgo int) string {
	return time.Date(2026, 11, 30, 23, 59, 59, 0, time.Local).AddDate(0, 0, -7*weeksAgo).Format(time.RFC3339)
}

func TestStatsUnknownArgDiesWithUsage(t *testing.T) {
	e := &Env{}
	for _, args := range [][]string{{"bogus"}, {"--json=yes"}, {"--by"}} {
		out, err := Stats(e, args, true)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if !strings.HasPrefix(err.Error(), "stats: ") ||
			!strings.Contains(err.Error(), "usage: factory stats") {
			t.Fatalf("%v: error missing usage:\n%q", args, err.Error())
		}
	}
}

func TestStatsQuietMissingLog(t *testing.T) {
	e := statsEnv(t)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatalf("missing file should not die: %v", err)
	}
	want := fmt.Sprintf("stats: no cost log at %s (window",
		filepath.Join(e.Root, "costs.jsonl"))
	if !strings.Contains(out, want) {
		t.Fatalf("missing log output:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

func TestStatsQuietEmptyLog(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatalf("empty log should not die: %v", err)
	}
	if !strings.Contains(out, "stats: no cost entries in") ||
		!strings.Contains(out, "(0 line(s) read)") {
		t.Fatalf("empty log output:\n%s", out)
	}
}

func TestStatsQuietMissingScan(t *testing.T) {
	e := statsEnv(t) // no scan dirs under HOME, no e.Root log either
	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatalf("missing scan should not die: %v", err)
	}
	want := fmt.Sprintf("stats: no cost log under %s (window", config.StateQueueBase())
	if !strings.Contains(out, want) {
		t.Fatalf("missing scan output:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

func TestStatsDefaultWeekWindow(t *testing.T) {
	e := statsEnv(t)
	stamps := []string{statsStampAgo(2), statsStampAgo(9 * 24), statsStampAgo(31 * 24)}
	statsWriteRoot(t, e,
		statsLine(stamps[0], "mlhamel/factory", "714", "pass", "stub/model", "pr", 100, 20, 60),
		statsLine(stamps[1], "mlhamel/factory", "714", "pass", "stub/model", "pr", 100, 20, 60),
		statsLine(stamps[2], "mlhamel/factory", "714", "pass", "stub/model", "pr", 100, 20, 60),
	)
	// explicit=false is exactly the default view: no --repo, no scan
	// dirs → the e.Root fallback log.
	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "factory stats · ") || !strings.Contains(out, " by week") {
		t.Fatalf("default header:\n%s", out)
	}
	inKeys := []string{statsKeyOf("week", stamps[0]), statsKeyOf("week", stamps[1])}
	outKey := statsKeyOf("week", stamps[2])
	if inKeys[0] == inKeys[1] {
		if strings.Count(out, "  "+inKeys[0]) != 1 {
			t.Fatalf("expected one row for the shared week %q:\n%s", inKeys[0], out)
		}
	} else {
		for _, k := range inKeys {
			if !strings.Contains(out, k) {
				t.Fatalf("missing week row %q:\n%s", k, out)
			}
		}
	}
	if strings.Contains(out, outKey) {
		t.Fatalf("31d-old session leaked into the default window:\n%s", out)
	}
	if !strings.Contains(out, "3 line(s) read") ||
		!strings.Contains(out, "tokens known for 2 of 2 session(s)") {
		t.Fatalf("honesty foot:\n%s", out)
	}
}

func TestStatsTableMetrics(t *testing.T) {
	e := statsEnv(t)
	durs := []int{60, 120, 600, 3000}
	var lines []string
	for _, d := range durs {
		lines = append(lines, statsLine(
			statsStampAgo(1), "mlhamel/factory", "714", "pass", "stub/model", "pr", 1000, 0, d))
	}
	statsWriteRoot(t, e, lines...)
	out, err := Stats(e, []string{"--by", "repo"}, true)
	if err != nil {
		t.Fatal(err)
	}
	// med of 4 = (120+600)/2 = 360s; p95 nearest-rank = 4th = 3000s.
	// succ 4/4, nh 0/4, t/o 0/4; tokens known for all four.
	for _, frag := range []string{
		"mlhamel/factory     4     4     4   100%", "   0%", "      6m", "     50m",
		"  4.0k(4)", "     0(4)", "  4.0k(4)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("table missing %q:\n%s", frag, out)
		}
	}
	if !strings.Contains(out, "tokens known for 4 of 4 session(s)") {
		t.Fatalf("coverage foot:\n%s", out)
	}
	// repo groupings draw no charts (the trend curve is fine — the
	// charts' success row carries the (%pr of pass) legend).
	if strings.Contains(out, "(%pr of pass)") {
		t.Fatalf("repo grouping must not draw charts:\n%s", out)
	}
}

func TestStatsChartsTemporal(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", "", "pass", "stub/model", "pr", 1000, 0, 60),
	)
	out, err := Stats(e, []string{"--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	// One period, one session: the bar is full-height on both rows and
	// the spark maps 1/1 onto the top glyph; plain bytes, no palette.
	for _, frag := range []string{
		"sessions  ████████  (peak 1)",
		"tokens    ████████",
		"success   ████████  (%pr of pass)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("chart missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("unthemed output must be plain bytes:\n%s", out)
	}

	// A pass with no pr is a 0 reading, not unknown; a no-pass period is
	// the bare dot.
	if got := statsSpark(0, 1); got != "▁" {
		t.Fatalf("0%% spark = %q, want ▁", got)
	}
	if got := statsSpark(1, 0); got != "·" {
		t.Fatalf("no-pass spark = %q, want ·", got)
	}
}

func TestStatsChartsThemed(t *testing.T) {
	e := statsEnv(t)
	e.HUD = func() theme.Palette {
		p := theme.Palette{}
		p.Reset = "\x1b[0m"
		p.Wave = [7]string{"\x1b[31m", "\x1b[32m", "", "", "", "", ""}
		return p
	}()
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", "", "pass", "stub/model", "pr", 1000, 0, 60),
	)
	out, err := Stats(e, []string{"--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	// One period paints with wave role 0 — glyph wrapped in the color.
	if !strings.Contains(out, "\x1b[31m████████\x1b[0m") {
		t.Fatalf("themed bar missing:\n%s", out)
	}
}

func TestStatsChartsBarStride(t *testing.T) {
	e := statsEnv(t)
	e.HUD = func() theme.Palette {
		p := theme.Palette{}
		p.Reset = "\x1b[0m"
		p.Wave = [7]string{"\x1b[31m", "", "", "\x1b[32m", "", "", "\x1b[34m"}
		return p
	}()
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(26), "mlhamel/factory", "", "pass", "stub/model", "pr", 1000, 0, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", "", "pass", "stub/model", "pr", 500, 0, 60),
	)
	out, err := Stats(e, []string{"--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var sess, tok, succ string
	for _, line := range strings.Split(out, "\n") {
		switch {
		// The chart rows come first — the trend section repeats these
		// prefixes below the charts, so keep the first match per role.
		case strings.HasPrefix(line, "sessions") && sess == "":
			sess = line
		case strings.HasPrefix(line, "tokens") && tok == "":
			tok = line
		case strings.HasPrefix(line, "success") && succ == "":
			succ = line
		}
	}
	// Period k takes the ramp 3 apart (roles 0 then 3 in the sessions
	// row) and each row steps a stride further, so one day's three
	// stacked bars take the distinct roles 0/3/6 — here red, green and
	// blue — instead of sharing one color.
	if !strings.Contains(sess, "\x1b[31m") || !strings.Contains(sess, "\x1b[32m") {
		t.Fatalf("sessions stride roles missing:\n%s", sess)
	}
	if !strings.Contains(tok, "\x1b[32m") || !strings.Contains(tok, "\x1b[34m") {
		t.Fatalf("tokens row-offset roles missing:\n%s", tok)
	}
	if !strings.Contains(succ, "\x1b[34m") || strings.Contains(succ, "\x1b[31m") ||
		strings.Contains(succ, "\x1b[32m") {
		t.Fatalf("success row colors wrong:\n%s", succ)
	}
}

func TestStatsByDimsAndFilters(t *testing.T) {
	e := statsEnv(t)
	base := statsStampAgo(1)
	statsWriteRoot(t, e,
		statsLine(base, "mlhamel/factory", "", "pass", "stub/model", "pr", 100, 0, 60),
		statsLine(statsStampAgo(2), "", "", "", "", "needs-human", nil, nil, nil),
		statsLine(statsStampAgo(3), "mlhamel/factory", "", "", "other/model", "timeout", 10, 0, nil),
		statsLine(statsStampAgo(4), "acme/other", "", "review", "stub/model", "done", 20, 0, 30),
	)
	// --by model: both named models, the blank-model pair under
	// <unknown>, which sorts last.
	out, err := Stats(e, []string{"--by", "model"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "stub/model") || !strings.Contains(out, "other/model") ||
		!strings.Contains(out, "<unknown>") {
		t.Fatalf("--by model rows:\n%s", out)
	}
	// --by model draws no charts either (charts-only success legend).
	if strings.Contains(out, "(%pr of pass)") {
		t.Fatalf("--by model must not draw charts:\n%s", out)
	}
	iUnknown := strings.Index(out, "<unknown>")
	// #1198: the run-identities block sits after the dim tables and
	// restates models by design — the sort-order claim is about the
	// table region only.
	dimRegion := out
	if iIdentities := strings.Index(out, "run identities ("); iIdentities >= 0 {
		dimRegion = out[:iIdentities]
	}
	if iUnknown >= 0 && strings.LastIndex(dimRegion, "stub/model") > iUnknown {
		t.Fatalf("<unknown> must sort last:\n%s", out)
	}

	// --by kind: blanks gather under <unknown> too.
	out, err = Stats(e, []string{"--by", "kind"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{"  pass  ", "review", "<unknown>"} {
		if !strings.Contains(out, frag) {
			t.Fatalf("--by kind missing %q:\n%s", frag, out)
		}
	}

	// --outcome filters before grouping: only the timeout session.
	out, err = Stats(e, []string{"--outcome", "timeout", "--by", "outcome"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "timeout     1") {
		t.Fatalf("--outcome timeout row:\n%s", out)
	}
	if strings.Contains(out, "needs-human") && strings.Contains(out, "needs-human   ") {
		t.Fatalf("outcome filter leaked other outcomes:\n%s", out)
	}
}

func TestStatsRepoScanMultiSource(t *testing.T) {
	e := statsEnv(t)
	base := config.StateQueueBase()
	repoA := filepath.Join(base, "mlhamel--factory")
	repoB := filepath.Join(base, "acme--other")
	// repo blank in the record: the scan supplies the slug's repo.
	statsWriteLog(t, filepath.Join(repoA, "costs.jsonl"),
		statsLine(statsStampAgo(1), "", "", "pass", "stub/model", "pr", 100, 0, 60))
	statsWriteLog(t, filepath.Join(repoB, "costs.jsonl"),
		statsLine(statsStampAgo(2), "", "714", "pass", "stub/model", "pr", 200, 0, 60))
	out, err := Stats(e, []string{"--by", "repo"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "mlhamel/factory") || !strings.Contains(out, "acme/other") {
		t.Fatalf("scan rows missing slug repos:\n%s", out)
	}
	if strings.Contains(out, "<unknown>") {
		t.Fatalf("blank repo must fall back to the slug:\n%s", out)
	}
	if !strings.Contains(out, "sources: ") ||
		!strings.Contains(out, filepath.Join(repoA, "costs.jsonl")) ||
		!strings.Contains(out, filepath.Join(repoB, "costs.jsonl")) {
		t.Fatalf("sources foot:\n%s", out)
	}
}

func TestStatsMalformedUndated(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", "", "pass", "stub/model", "pr", 100, 0, 60),
		"not json at all",
		`{"repo":"mlhamel/factory","outcome":"pr"}`,
	)
	out, err := Stats(e, []string{"--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "3 line(s) read") ||
		!strings.Contains(out, "1 malformed skipped") ||
		!strings.Contains(out, "1 undated skipped") {
		t.Fatalf("skip counts missing:\n%s", out)
	}
	if !strings.Contains(out, "tokens known for 1 of 1 session(s)") {
		t.Fatalf("coverage must count kept sessions only:\n%s", out)
	}
}

func TestStatsJSONGroups(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", "714", "pass", "stub/model", "pr", 1000, 100, 60),
		statsLine(statsStampAgo(2), "acme/other", "", "review", "stub/model", "timeout", nil, nil, nil),
		"garbage",
	)
	out, err := Stats(e, []string{"--json", "--by", "repo"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Window    struct{ Since, Until string } `json:"window"`
		By        string                        `json:"by"`
		Sources   []string                      `json:"sources"`
		LinesRead int                           `json:"lines_read"`
		Malformed int                           `json:"malformed_skipped"`
		TokKnown  *struct {
			Total *int64 `json:"total"`
			Known int    `json:"known"`
		} `json:"tokens_known"`
		Groups []struct {
			Key  string   `json:"key"`
			Sess int      `json:"sessions"`
			Pass int      `json:"pass_sessions"`
			PR   int      `json:"pr"`
			Succ *float64 `json:"success_rate"`
			In   struct {
				Total *int64 `json:"total"`
				Known int    `json:"known"`
			} `json:"tokens_in"`
			Dur struct {
				Median *float64 `json:"median_s"`
				P95    *float64 `json:"p95_s"`
			} `json:"duration_s"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if doc.By != "repo" || len(doc.Groups) != 2 || doc.LinesRead != 3 || doc.Malformed != 1 {
		t.Fatalf("json summary: by %q groups %d read %d bad %d", doc.By, len(doc.Groups), doc.LinesRead, doc.Malformed)
	}
	var repoA struct {
		Key  string   `json:"key"`
		Sess int      `json:"sessions"`
		Succ *float64 `json:"success_rate"`
		In   struct {
			Total *int64 `json:"total"`
			Known int    `json:"known"`
		} `json:"tokens_in"`
		Dur struct {
			Median *float64 `json:"median_s"`
			P95    *float64 `json:"p95_s"`
		} `json:"duration_s"`
	}
	for _, g := range doc.Groups {
		if g.Key == "mlhamel/factory" {
			repoA.Key, repoA.Sess, repoA.Succ, repoA.In, repoA.Dur = g.Key, g.Sess, g.Succ, g.In, g.Dur
		}
	}
	if repoA.Sess != 1 || repoA.Succ == nil || *repoA.Succ != 1 {
		t.Fatalf("mlhamel/factory group: %+v", repoA)
	}
	if repoA.In.Total == nil || *repoA.In.Total != 1000 || repoA.In.Known != 1 {
		t.Fatalf("mlhamel/factory tokens_in: %+v", repoA.In)
	}
	if repoA.Dur.Median == nil || *repoA.Dur.Median != 60 {
		t.Fatalf("mlhamel/factory duration_s: %+v", repoA.Dur)
	}
	if doc.TokKnown == nil || doc.TokKnown.Known != 1 {
		t.Fatalf("tokens_known coverage: %+v", doc.TokKnown)
	}
}

type trendWeek struct {
	Week     string `json:"week"`
	Sessions *int64 `json:"sessions"`
	Passes   *int64 `json:"pass_sessions"`
	PRs      *int64 `json:"pr"`
	Tokens   struct {
		Total *int64 `json:"total"`
		Known int    `json:"known"`
	} `json:"tokens"`
}

type trendJSON struct {
	Weeks    []trendWeek `json:"weeks"`
	Baseline []trendWeek `json:"baseline"`
	Delta    struct {
		Sessions *float64 `json:"sessions"`
		Tokens   *float64 `json:"tokens"`
		Success  *float64 `json:"success"`
	} `json:"delta"`
}

func trendJSONOf(t *testing.T, out string) *trendJSON {
	t.Helper()
	var wrap struct {
		Trend *trendJSON `json:"trend"`
	}
	if err := json.Unmarshal([]byte(out), &wrap); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if wrap.Trend == nil {
		t.Fatalf("trend absent from output\n%s", out)
	}
	return wrap.Trend
}

func trendFixtureLines() []string {
	lines := []string{
		statsLine(trendStampFixed(15), "factory", "", "pass", "glm", "pr", 800, 200, nil),
		statsLine(trendStampFixed(14), "factory", "", "pass", "glm", "op", nil, nil, nil),
		statsLine(trendStampFixed(13), "factory", "", "pass", "glm", "pr", nil, nil, nil),
		statsLine(trendStampFixed(12), "factory", "", "pass", "glm", "op", nil, nil, nil),
	}
	toks := []int{500, 1000, 1500, 2000, 2500, 3000, 4000, 4000}
	prs := []int{0, 0, 1, 1, 1, 2, 2, 2}
	for i := 0; i < 8; i++ {
		for j := 0; j <= i; j++ {
			tokIn, tokOut := any(nil), any(nil)
			if j == 0 {
				tokIn, tokOut = toks[i]/2, toks[i]-toks[i]/2
			}
			outcome := "op"
			if j < prs[i] {
				outcome = "pr"
			}
			lines = append(lines, statsLine(trendStampFixed(7-i), "factory", "", "pass", "glm", outcome, tokIn, tokOut, nil))
		}
	}
	return lines
}

func TestStatsChartsTrend(t *testing.T) {
	e := statsEnv(t)
	args := []string{"--since", "2026-08-01", "--until", "2026-12-02", "--by", "day"}
	statsWriteRoot(t, e, trendFixtureLines()...)
	main, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(main, "\x1b[") {
		t.Fatalf("palette leaked into trend rows:\n%s", main)
	}
	for _, want := range []string{
		"\nlast 8 weeks  (Δ vs prior 8 weeks)\n",
		"sessions  ▂▂▂▂▁▁▁▁▂▃▄▅▆▇██  (peak 8)  +800%\n",
		"tokens    ▃▁▁▁▁▁▁▁▂▃▄▅▆▇██  +1750%\n",
		"success   ████████▁████████▁····▁▁███████████████  -50%\n",
	} {
		if !strings.Contains(main, want) {
			t.Fatalf("trend rows missing %q in:\n%s", want, main)
		}
	}
	statsWriteRoot(t, e,
		statsLine(trendStampFixed(10), "factory", "", "pass", "glm", "pr", nil, nil, nil),
		statsLine(trendStampFixed(0), "factory", "", "pass", "glm", "pr", nil, nil, nil),
	)
	mini, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mini, "\x1b[") {
		t.Fatalf("palette leaked into trend rows:\n%s", mini)
	}
	for _, want := range []string{
		"sessions  ·····█▁▁▁▁▁▁▁▁▁█  (peak 1)  +0%\n",
		"tokens    ·····▁▁▁▁▁▁▁▁▁▁▁  +0%\n",
		"success   ·····████████·········████████  +0%\n",
	} {
		if !strings.Contains(mini, want) {
			t.Fatalf("trend rows missing %q in:\n%s", want, mini)
		}
	}
	statsWriteRoot(t, e, statsLine(trendStampFixed(0), "factory", "", "pass", "glm", "pr", nil, nil, nil))
	only, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"sessions  ···············█  (peak 1)  n/a\n",
		"tokens    ···············▁  n/a\n",
		"success   ···············████████  n/a\n",
	} {
		if !strings.Contains(only, want) {
			t.Fatalf("trend rows missing %q in:\n%s", want, only)
		}
	}
}

func TestStatsJSONTrend(t *testing.T) {
	e := statsEnv(t)
	args := []string{"--json", "--since", "2026-08-01", "--until", "2026-12-02", "--by", "repo"}
	statsWriteRoot(t, e, trendFixtureLines()...)
	out, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	doc := trendJSONOf(t, out)
	if len(doc.Weeks) != 8 || len(doc.Baseline) != 8 {
		t.Fatalf("trend weeks %d baseline %d", len(doc.Weeks), len(doc.Baseline))
	}
	if doc.Weeks[0].Week != "2026-10-12" || doc.Weeks[7].Week != "2026-11-30" ||
		doc.Baseline[0].Week != "2026-08-17" || doc.Baseline[7].Week != "2026-10-05" {
		t.Fatalf("week stamps: %q %q %q %q",
			doc.Baseline[0].Week, doc.Baseline[7].Week, doc.Weeks[0].Week, doc.Weeks[7].Week)
	}
	bSess := []int64{1, 1, 1, 1, 0, 0, 0, 0}
	bPrs := []int64{1, 0, 1, 0, 0, 0, 0, 0}
	for i, w := range doc.Baseline {
		if w.Sessions == nil || *w.Sessions != bSess[i] || w.Passes == nil || *w.Passes != bSess[i] || w.PRs == nil || *w.PRs != bPrs[i] {
			t.Fatalf("baseline %d: %+v", i, w)
		}
		if i == 0 {
			if w.Tokens.Known != 1 || w.Tokens.Total == nil || *w.Tokens.Total != 1000 {
				t.Fatalf("baseline 0 tokens: %+v", w.Tokens)
			}
		} else if w.Tokens.Known != 0 || w.Tokens.Total != nil {
			t.Fatalf("baseline %d tokens: %+v", i, w.Tokens)
		}
	}
	wToks := []int64{500, 1000, 1500, 2000, 2500, 3000, 4000, 4000}
	wPrs := []int64{0, 0, 1, 1, 1, 2, 2, 2}
	for i, w := range doc.Weeks {
		want := int64(i + 1)
		if w.Sessions == nil || *w.Sessions != want || w.Passes == nil || *w.Passes != want || w.PRs == nil || *w.PRs != wPrs[i] {
			t.Fatalf("week %d: %+v", i, w)
		}
		if w.Tokens.Known != 1 || w.Tokens.Total == nil || *w.Tokens.Total != wToks[i] {
			t.Fatalf("week %d tokens: %+v", i, w.Tokens)
		}
	}
	if doc.Delta.Sessions == nil || *doc.Delta.Sessions != 800.0 ||
		doc.Delta.Tokens == nil || *doc.Delta.Tokens != 1750.0 ||
		doc.Delta.Success == nil || *doc.Delta.Success != -50.0 {
		t.Fatalf("delta: %+v", doc.Delta)
	}
	statsWriteRoot(t, e,
		statsLine(trendStampFixed(10), "factory", "", "pass", "glm", "pr", nil, nil, nil),
		statsLine(trendStampFixed(0), "factory", "", "pass", "glm", "pr", nil, nil, nil),
	)
	miniOut, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	mini := trendJSONOf(t, miniOut)
	if mini.Delta.Sessions == nil || *mini.Delta.Sessions != 0.0 || mini.Delta.Tokens != nil ||
		mini.Delta.Success == nil || *mini.Delta.Success != 0.0 {
		t.Fatalf("mini delta: %+v", mini.Delta)
	}
	if mini.Weeks[7].Sessions == nil || *mini.Weeks[7].Sessions != 1 ||
		mini.Weeks[7].PRs == nil || *mini.Weeks[7].PRs != 1 ||
		mini.Weeks[0].Sessions == nil || *mini.Weeks[0].Sessions != 0 ||
		mini.Weeks[0].Tokens.Known != 0 || mini.Weeks[0].Tokens.Total != nil {
		t.Fatalf("mini weeks: %+v %+v", mini.Weeks[0], mini.Weeks[7])
	}
	statsWriteRoot(t, e, statsLine(trendStampFixed(0), "factory", "", "pass", "glm", "pr", nil, nil, nil))
	onlyOut, err := Stats(e, args, true)
	if err != nil {
		t.Fatal(err)
	}
	only := trendJSONOf(t, onlyOut)
	if only.Delta.Sessions != nil || only.Delta.Tokens != nil || only.Delta.Success != nil {
		t.Fatalf("baseline-unmeasured delta: %+v", only.Delta)
	}
	if only.Baseline[0].Sessions != nil || only.Baseline[7].Sessions != nil {
		t.Fatalf("unmeasured baseline should keep null counts: %+v %+v", only.Baseline[0], only.Baseline[7])
	}
	if only.Weeks[7].Sessions == nil || *only.Weeks[7].Sessions != 1 ||
		only.Weeks[7].PRs == nil || *only.Weeks[7].PRs != 1 ||
		only.Weeks[7].Tokens.Known != 0 || only.Weeks[7].Tokens.Total != nil ||
		only.Weeks[7].Week != "2026-11-30" || only.Baseline[0].Week != "2026-08-17" {
		t.Fatalf("only week: %+v baseline 0: %+v", only.Weeks[7], only.Baseline[0])
	}
}

func TestStatsIssueView(t *testing.T) {
	e := statsEnv(t)
	// Known tokens first, unknown trails; the writer's string issue and
	// a bare numeric issue both count toward #714.
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(2), "mlhamel/factory", `"714"`, "pass", "stub/model", "pr", nil, nil, 120),
		statsLine(statsStampAgo(1), "mlhamel/factory", `714`, "pass", "stub/model", "pr", 2000, 400, 60),
		statsLine(statsStampAgo(1), "mlhamel/factory", `999`, "pass", "stub/model", "pr", 5000, 0, 60),
	)
	out, err := Stats(e, []string{"--issue", "714"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"factory stats · issue #714 ·",
		"  sessions    2",
		"  outcomes    pr 2",
		"rates       succ 100% (of 2 pass)",
		"  duration    med 1m · p95 2m (of 2 with duration)",
		"in 2.0k(1)",
		"in n/a",
		"costliest sessions (tokens known first, top 5):",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("issue view missing %q:\n%s", frag, out)
		}
	}
	if strings.Count(out, "in 2.0k(1)") != 1 || strings.Count(out, "in n/a") != 1 {
		t.Fatalf("costliest rows wrong:\n%s", out)
	}
	// The known-token session leads.
	if iKnown := strings.Index(out, "in 2.0k(1)"); iKnown >= 0 {
		if iNA := strings.Index(out, "in n/a"); iNA >= 0 && iNA < iKnown {
			t.Fatalf("unknown-token session must trail:\n%s", out)
		}
	}
	if !strings.Contains(out, "3 line(s) read") {
		t.Fatalf("the #999 session is read, not kept:\n%s", out)
	}
}

// TestStatsRoundTripWriterRecords reads a log fed by the writer
// itself: AppendCost serializes issue as a JSON string, and the stats
// lens — through the one shared reader (#1162) — must decode those
// lines with skipped == 0, alongside the legacy bare-number form.
func TestStatsRoundTripWriterRecords(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	e := &Env{CostFile: path}

	// Legacy numeric line first, then the writer record appended after.
	statsWriteLog(t, path, statsLine(statsStampAgo(2), "mlhamel/factory", `1162`, "pass", "stub/model", "pr", nil, nil, 60))
	tokIn := int64(900)
	if err := AppendCost(e, costRecord{
		Time: statsStampAgo(1), Repo: "mlhamel/factory", Issue: "1162",
		Kind: "pass", Model: "stub/model", TokensIn: &tokIn,
		DurationS: 42.5, Outcome: "pr",
	}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}

	entries, read, skipped, err := statsParse(path, "")
	if err != nil {
		t.Fatalf("statsParse: %v", err)
	}
	if read != 2 || skipped != 0 || len(entries) != 2 {
		t.Fatalf("round trip: want read 2, skipped 0, 2 entries; got read %d, skipped %d, %d entries",
			read, skipped, len(entries))
	}
	for _, en := range entries {
		if got := statsIssueLabel(en); got != "#1162" {
			t.Fatalf("issue label = %q, want \"#1162\" (entry %+v)", got, en)
		}
	}
}

func TestStatsIssueJSON(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"714"`, "pass", "stub/model", "pr", 1000, 100, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", `"714"`, "pass", "stub/model", "needs-human", nil, nil, 180),
		statsLine(statsStampAgo(3), "mlhamel/factory", `999`, "pass", "stub/model", "pr", 100, 0, 60),
	)
	out, err := Stats(e, []string{"--json", "--issue", "#714"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Issue    string         `json:"issue"`
		Sessions int            `json:"sessions"`
		Pass     int            `json:"pass_sessions"`
		Outcomes map[string]int `json:"outcomes"`
		Succ     *float64       `json:"success_rate"`
		NH       *float64       `json:"needs_human_rate"`
		TO       *float64       `json:"timeout_rate"`
		In       struct {
			Total *int64 `json:"total"`
			Known int    `json:"known"`
		} `json:"tokens_in"`
		Costliest []struct {
			Time string `json:"time"`
		} `json:"costliest_sessions"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if doc.Issue != "#714" || doc.Sessions != 2 || doc.Pass != 2 {
		t.Fatalf("issue json summary: %q sess %d pass %d", doc.Issue, doc.Sessions, doc.Pass)
	}
	if doc.Outcomes["pr"] != 1 || doc.Outcomes["needs-human"] != 1 {
		t.Fatalf("outcomes: %v", doc.Outcomes)
	}
	if doc.Succ == nil || *doc.Succ != 0.5 {
		t.Fatalf("success_rate: %+v", doc.Succ)
	}
	if doc.NH == nil || *doc.NH != 0.5 || doc.TO == nil || *doc.TO != 0 {
		t.Fatalf("rates: nh %+v t/o %+v", doc.NH, doc.TO)
	}
	if doc.In.Total == nil || *doc.In.Total != 1000 || doc.In.Known != 1 {
		t.Fatalf("tokens_in coverage: %+v", doc.In)
	}
	if len(doc.Costliest) != 2 {
		t.Fatalf("costliest_sessions: %d", len(doc.Costliest))
	}
}

// #1198: costliest sessions carry the identity on record; legacy lines
// surface nil, a writer-stamped line carries the binary's prompt digest.
func TestStatsIssueJSONSessionDigests(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(2), "mlhamel/factory", `"714"`, "pass", "stub/model", "pr", 1000, 100, 60),
		statsLine(statsStampAgo(3), "mlhamel/factory", `"714"`, "pass", "stub/model", "needs-human", nil, nil, 180),
	)
	tokIn := int64(11)
	if err := AppendCost(&Env{CostFile: filepath.Join(e.Root, "costs.jsonl")}, costRecord{
		Time: statsStampAgo(1), Repo: "mlhamel/factory", Issue: "714",
		Kind: "pass", Model: "stub/model", TokensIn: &tokIn, DurationS: 30, Outcome: "pr",
	}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	out, err := Stats(e, []string{"--json", "--issue", "#714"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Costliest []struct {
			Model        string  `json:"model"`
			ModelDigest  *string `json:"model_digest"`
			PromptDigest *string `json:"prompt_digest"`
		} `json:"costliest_sessions"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Costliest) != 3 {
		t.Fatalf("costliest_sessions: %d", len(doc.Costliest))
	}
	// Exactly the writer-stamped session carries the prompt digest —
	// the two legacy rows (and any :cloud model) show nothing on record.
	stamped := 0
	for _, row := range doc.Costliest {
		if row.ModelDigest != nil {
			t.Fatalf(":cloud model digest must stay unset, got %q", *row.ModelDigest)
		}
		if row.PromptDigest == nil {
			continue
		}
		if *row.PromptDigest != costPromptDigest() {
			t.Fatalf("stamped costliest row: %+v", row)
		}
		stamped++
	}
	if stamped != 1 {
		t.Fatalf("want exactly 1 stamped costliest row, got %d:\n%s", stamped, out)
	}
}

// #1198: the identities tuple — the window folds into distinct
// (model, model_digest, prompt_digest) rows, newest first, so two
// recorded runs compare by reading the tuples.
func TestStatsIdentitiesJSON(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(3), "mlhamel/factory", `"714"`, "pass", "stub/model", "pr", 1000, 100, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", `"715"`, "pass", "stub/model", "needs-human", nil, nil, 60),
	)
	tokIn := int64(11)
	if err := AppendCost(&Env{CostFile: filepath.Join(e.Root, "costs.jsonl")}, costRecord{
		Time: statsStampAgo(1), Repo: "mlhamel/factory", Issue: "716",
		Kind: "pass", Model: "stub/model", TokensIn: &tokIn, DurationS: 30, Outcome: "pr",
	}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	out, err := Stats(e, []string{"--json", "--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Identities []struct {
			Model        string  `json:"model"`
			ModelDigest  *string `json:"model_digest"`
			PromptDigest *string `json:"prompt_digest"`
			Sessions     int     `json:"sessions"`
			Last         *string `json:"last"`
		} `json:"identities"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Identities) != 2 {
		t.Fatalf("identities: want 2 tuples, got %d:\n%s", len(doc.Identities), out)
	}
	// Same model, different identity: the stamped record is its own
	// tuple and leads (newest first); the legacy pair folds into one
	// row with no digests on record.
	lead := doc.Identities[0]
	if lead.Model != "stub/model" || lead.Sessions != 1 ||
		lead.PromptDigest == nil || *lead.PromptDigest != costPromptDigest() ||
		lead.ModelDigest != nil || lead.Last == nil {
		t.Fatalf("stamped identity tuple: %+v", lead)
	}
	legacy := doc.Identities[1]
	if legacy.Model != "stub/model" || legacy.Sessions != 2 ||
		legacy.PromptDigest != nil || legacy.ModelDigest != nil || legacy.Last == nil {
		t.Fatalf("legacy identity tuple: %+v", legacy)
	}
	// And a model change mints its own tuple: one line with a different
	// model splits the fold.
	modelChange := func() {
		e2 := statsEnv(t)
		statsWriteRoot(t, e2,
			statsLine(statsStampAgo(2), "o/r", `1`, "pass", "old/model", "pr", nil, nil, 60),
			statsLine(statsStampAgo(1), "o/r", `1`, "pass", "new/model", "pr", nil, nil, 60),
		)
		out2, err := Stats(e2, []string{"--json", "--by", "day"}, true)
		if err != nil {
			t.Fatal(err)
		}
		var doc2 struct {
			Identities []struct {
				Model    string `json:"model"`
				Sessions int    `json:"sessions"`
			} `json:"identities"`
		}
		if err := json.Unmarshal([]byte(out2), &doc2); err != nil {
			t.Fatalf("json2: %v\n%s", err, out2)
		}
		if len(doc2.Identities) != 2 || doc2.Identities[0].Model != "new/model" || doc2.Identities[1].Model != "old/model" {
			t.Fatalf("model-change tuples: %+v", doc2.Identities)
		}
	}
	modelChange()
}

// #1198: the text lens prints the identities block; a row's inline
// identity rides on the costliest line when the record carries one.
func TestStatsIdentitiesText(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLineDigest(statsStampAgo(2), "mlhamel/factory", `"718"`, "pass", "stub/model", "pr",
			"", "abc012def456", 1000, 100, 60),
	)
	out, err := Stats(e, []string{"--by", "day"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"run identities (distinct model",
		"stub/model · mdig - · prompt abc012def456 · 1 session(s)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("identities text missing %q:\n%s", frag, out)
		}
	}
	// The issue view's costliest row carries the inline identity cell;
	// only the pieces the record knows ride along.
	issueOut, err := Stats(e, []string{"--issue", "718"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(issueOut, "model stub/model · prompt abc012def456") {
		t.Fatalf("costliest row missing inline identity cell:\n%s", issueOut)
	}
}

func TestStatsIssueAndByRejected(t *testing.T) {
	e := &Env{}
	out, err := Stats(e, []string{"--issue", "714", "--by", "day"}, true)
	if out != "" || err == nil {
		t.Fatalf("want die, got out %q err %v", out, err)
	}
	if !strings.Contains(err.Error(), "--issue and --by cannot be combined") {
		t.Fatalf("error:\n%q", err.Error())
	}
}

func TestStatsIssueNotFoundMessage(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `1`, "pass", "stub/model", "pr", 100, 0, 60),
	)
	out, err := Stats(e, []string{"--issue", "999"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no cost entries for #999") ||
		!strings.Contains(out, "1 line(s) read") {
		t.Fatalf("issue not-found message:\n%s", out)
	}
}

func TestStatsWindowBeforeLogStartNote(t *testing.T) {
	e := statsEnv(t)
	stamp := statsStampAgo(1)
	statsWriteRoot(t, e,
		statsLine(stamp, "mlhamel/factory", "", "pass", "stub/model", "pr", 100, 0, 60))
	out, err := Stats(e, nil, true) // default 30d window reaches before the log
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("log starts %s — the window reaches earlier",
		statsKeyOf("day", stamp)[:10])
	if !strings.Contains(out, want) {
		t.Fatalf("log-start note:\nwant fragment: %q\ngot:\n%s", want, out)
	}
}

func TestStatsSpanValidation(t *testing.T) {
	e := &Env{}
	cases := [][]string{
		{"--until", "2026-12-01", "--since", "2026-12-10"},
		{"--since", "0d"},
		{"--since", "4x"},
		{"--since", "6000w"},  // 42000 days — past the 100-year cap
		{"--since", "40000d"}, // past the 100-year cap
		{"--by", "decade"},
		{"--issue", "pr"},
	}
	for _, args := range cases {
		out, err := Stats(e, args, true)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if !strings.HasPrefix(err.Error(), "stats: ") {
			t.Fatalf("%v: error not stats-prefixed: %q", args, err.Error())
		}
	}
	if _, err := Stats(e, []string{"--until", "2026-12-01", "--since", "2026-12-10"}, true); err != nil &&
		!strings.Contains(err.Error(), "before --since") {
		t.Fatalf("reversed window error:\n%q", err.Error())
	}
}

// Review round 2, blind spot: --json must emit a JSON document on the
// empty paths too — the prose quiet/not-found messages are text-mode
// only, so `stats --json | jq` never meets plain words.
func TestStatsJSONMissingLogStaysJSON(t *testing.T) {
	e := statsEnv(t)
	out, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		LinesRead int `json:"lines_read"`
		Groups    []struct {
			Key string `json:"key"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json on a missing log is not JSON:\n%s", out)
	}
	if doc.LinesRead != 0 || len(doc.Groups) != 0 {
		t.Fatalf("missing log json: read %d groups %d", doc.LinesRead, len(doc.Groups))
	}
}

func TestStatsJSONEmptyWindowStaysJSON(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(100*24), "mlhamel/factory", `714`, "pass", "stub/model", "pr", 10, 1, 30),
	)
	out, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		LinesRead int        `json:"lines_read"`
		Groups    []struct{} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json on an empty window is not JSON:\n%s", out)
	}
	if doc.LinesRead != 1 || len(doc.Groups) != 0 {
		t.Fatalf("empty window json: read %d groups %d", doc.LinesRead, len(doc.Groups))
	}
	if strings.Contains(out, "no cost entries") {
		t.Fatalf("--json leaked the no-window prose:\n%s", out)
	}
}

// The issue view's zero-group branch: no kept sessions must render a
// JSON answer with sessions:0, never panic on groups[0].
func TestStatsJSONIssueNoSessions(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `999`, "pass", "stub/model", "pr", 10, 1, 30),
	)
	out, err := Stats(e, []string{"--json", "--issue", "#714"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Issue     string         `json:"issue"`
		Sessions  int            `json:"sessions"`
		Outcomes  map[string]int `json:"outcomes"`
		Costliest []struct{}     `json:"costliest_sessions"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("--json issue view with no kept sessions is not JSON:\n%s", out)
	}
	if doc.Issue != "#714" || doc.Sessions != 0 || len(doc.Outcomes) != 0 || len(doc.Costliest) != 0 {
		t.Fatalf("issue no-sessions json: issue %q sessions %d outcomes %v costliest %d",
			doc.Issue, doc.Sessions, doc.Outcomes, len(doc.Costliest))
	}
	if strings.Contains(out, "no cost entries for #714") {
		t.Fatalf("--json leaked the not-found prose:\n%s", out)
	}
}

// Per-PR tokens: the numerator sums only PR sessions carrying token
// data and so does the denominator — an unknown-PR line never dilutes
// the mean and a needs-human line never contributes, even a
// token-carrying one.
func TestStatsPerPRTokenDilution(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `714`, "pass", "stub/model", "pr", 1000, 100, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", `715`, "pass", "stub/model", "pr", nil, nil, nil),
		statsLine(statsStampAgo(3), "mlhamel/factory", `716`, "pass", "stub/model", "needs-human", 500, 50, 60),
	)
	out, err := Stats(e, []string{"--json", "--by", "repo"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Groups []struct {
			PRs struct {
				Total *int64 `json:"total"`
				Known int    `json:"known"`
			} `json:"tokens_per_pr"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Groups) != 1 {
		t.Fatalf("groups: %d", len(doc.Groups))
	}
	prs := doc.Groups[0].PRs
	if prs.Total == nil || *prs.Total != 1100 || prs.Known != 1 {
		t.Fatalf("per-PR tokens: total %v known %d — want 1100/1", prs.Total, prs.Known)
	}
}

// Kind and outcome are a fixed lowercase vocabulary (cost.go); a
// hand-fed log can shout — entries normalize on read so the exact-
// match classification sees one form, and the --kind/--outcome flags
// normalize the same way.
func TestStatsKindOutcomeCaseNormalization(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `714`, "PASS", "stub/model", " PR ", 1000, 100, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", `715`, " Review", "stub/model", "Done", 1, 0, 30),
	)
	out, err := Stats(e, []string{"--json", "--by", "repo"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Groups []struct {
			Sessions int      `json:"sessions"`
			Pass     int      `json:"pass_sessions"`
			PR       int      `json:"pr"`
			Succ     *float64 `json:"success_rate"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Groups) != 1 {
		t.Fatalf("groups: %d", len(doc.Groups))
	}
	g := doc.Groups[0]
	if g.Sessions != 2 || g.Pass != 1 || g.PR != 1 {
		t.Fatalf("normalized group: sessions %d pass %d pr %d", g.Sessions, g.Pass, g.PR)
	}
	if g.Succ == nil || *g.Succ != 1 {
		t.Fatalf("success_rate: %v — want 1", g.Succ)
	}

	// The uppercase flags meet the lowercased entries.
	for _, args := range [][]string{
		{"--outcome", "PR"},
		{"--kind", "Pass"},
	} {
		out, err := Stats(e, append([]string{"--json", "--by", "repo"}, args...), true)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Groups []struct {
				Sessions int `json:"sessions"`
			} `json:"groups"`
		}
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("%v json: %v\n%s", args, err, out)
		}
		if len(doc.Groups) != 1 || doc.Groups[0].Sessions != 1 {
			t.Fatalf("%v: want one kept session, got %+v", args, doc.Groups)
		}
	}
}

// The --issue flag parses unsigned: signs die ("-5", "+714"), a
// zero-padded count reads back as its number ("0714" → "#714").
func TestStatsIssueArgSignAndZeroPad(t *testing.T) {
	e := &Env{}
	for _, args := range [][]string{
		{"--issue", "-5"},
		{"--issue", "+714"},
		{"--issue=-3"},
	} {
		out, err := Stats(e, args, true)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if !strings.Contains(err.Error(), "--issue wants a number") {
			t.Fatalf("%v: unexpected error %q", args, err.Error())
		}
	}
	herm := statsEnv(t)
	statsWriteRoot(t, herm,
		statsLine(statsStampAgo(1), "mlhamel/factory", `999`, "pass", "stub/model", "pr", 10, 1, 30),
	)
	out, err := Stats(herm, []string{"--issue", "0714"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no cost entries for #714") {
		t.Fatalf("zero-padded issue not normalized to #714:\n%s", out)
	}
}

// ---- per-job stats view (#810) -----------------------------------------

// statsJobEnv is a hermetic job-view target: the stats env pinned to
// one repo, with its own log dir to host the session log.
func statsJobEnv(t *testing.T) *Env {
	t.Helper()
	e := statsEnv(t)
	e.Repo = "mlhamel/factory"
	e.LogDir = filepath.Join(e.Root, "logs")
	return e
}

// statsPinJobClock pins the log-stamp zone and the session clock so
// start gates and elapsed renders are deterministic across runners.
func statsPinJobClock(t *testing.T, now time.Time) {
	t.Helper()
	origZone, origNow := StampZone, StatusNow
	t.Cleanup(func() { StampZone, StatusNow = origZone, origNow })
	StampZone = func() *time.Location { return time.UTC }
	StatusNow = func() time.Time { return now }
}

const statsJobLogStart = "20261214-100000"

// statsJobLog writes the fixture session log — 40 tokens in, 12 out —
// at the fixture start stamp.
func statsJobLog(t *testing.T, e *Env) string {
	t.Helper()
	path := filepath.Join(e.LogDir, "issue-810-"+statsJobLogStart+".log")
	statsWriteLog(t, path, consumeFrame(`{"input":40,"output":12}`))
	return path
}

func TestStatsJobRunningLiveTail(t *testing.T) {
	e := statsJobEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 1, 30, 0, time.UTC))
	log := statsJobLog(t, e)

	out, err := Stats(e, []string{"810"}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "factory stats · job #810 · running\n" +
		"  tokens      in 40 · out 12\n" +
		"  model       n/a\n" +
		"  session     running · elapsed 1m\n"
	if out != want {
		t.Fatalf("running job view:\n%q\nwant:\n%q", out, want)
	}

	// The run continues and appends its step; the next view counts the
	// appended bytes — in 50 · out 17 — on top of what it already held.
	if err := appendFile(log, consumeFrame(`{"input":10,"output":5}`)+"\n"); err != nil {
		t.Fatal(err)
	}
	out, err = Stats(e, []string{"810"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "  tokens      in 50 · out 17\n") {
		t.Fatalf("appended steps not reflected in the live view:\n%s", out)
	}
}

// A record stamped before the session log's start is prior-session
// history: it must not read as this session's ending.
func TestStatsJobPriorRecordNotTerminal(t *testing.T) {
	e := statsJobEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 1, 30, 0, time.UTC))
	statsJobLog(t, e)
	statsWriteRoot(t, e, statsLine("2026-12-14T09:00:00Z", "mlhamel/factory", `"810"`, "pass", "old/model", "pr", 999, 999, 60))

	out, err := Stats(e, []string{"810"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "factory stats · job #810 · running\n") {
		t.Fatalf("prior-session record must leave the session running:\n%s", out)
	}
	if !strings.Contains(out, "  tokens      in 40 · out 12\n") {
		t.Fatalf("prior-session tokens must not enter the view:\n%s", out)
	}
	// The job's own records carry a model — it is reported, never invented.
	if !strings.Contains(out, "  model       old/model\n") {
		t.Fatalf("records carrying a model must report it:\n%s", out)
	}
}

func TestStatsJobRecordedView(t *testing.T) {
	t.Run("terminal record", func(t *testing.T) {
		e := statsJobEnv(t)
		statsWriteRoot(t, e, statsLine("2026-12-14T10:01:00Z", "mlhamel/factory", `"810"`, "pass", "stub/model", "passed", 40, 12, 30))

		out, err := Stats(e, []string{"810"}, false)
		if err != nil {
			t.Fatal(err)
		}
		want := "factory stats · job #810 · recorded\n" +
			"  tokens      in 40 · out 12\n" +
			"  model       stub/model\n" +
			"  session     passed · dur <1m\n"
		if out != want {
			t.Fatalf("recorded job view:\n%q\nwant:\n%q", out, want)
		}
		// A finished job without --watch simply prints its recorded
		// view — once, no watch loop.
		if strings.Count(out, "factory stats · job #810") != 1 {
			t.Fatalf("finished job rendered more than once:\n%s", out)
		}
	})
	t.Run("unmeasured duration reads n/a", func(t *testing.T) {
		e := statsJobEnv(t)
		statsWriteRoot(t, e, statsLine("2026-12-14T10:01:00Z", "mlhamel/factory", `"810"`, "pass", "", "failed", 7, 3, 0))

		out, err := Stats(e, []string{"810"}, false)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "  session     failed · dur n/a\n") {
			t.Fatalf("dur 0 must read n/a:\n%s", out)
		}
		if !strings.Contains(out, "  model       n/a\n") {
			t.Fatalf("no record carries a model, so none is reported:\n%s", out)
		}
	})
}

// Both paths render the same frame shape: same row count, same token
// cells — live tail or recorded total, the cells hold the story.
func TestStatsJobShapeParity(t *testing.T) {
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 1, 30, 0, time.UTC))

	live := statsJobEnv(t)
	statsJobLog(t, live)
	liveOut, err := Stats(live, []string{"810"}, false)
	if err != nil {
		t.Fatal(err)
	}

	recorded := statsJobEnv(t)
	statsWriteRoot(t, recorded, statsLine("2026-12-14T10:01:00Z", "mlhamel/factory", `"810"`, "pass", "stub/model", "passed", 40, 12, 30))
	recordedOut, err := Stats(recorded, []string{"810"}, false)
	if err != nil {
		t.Fatal(err)
	}

	if got, want := len(strings.Split(strings.TrimRight(liveOut, "\n"), "\n")), len(strings.Split(strings.TrimRight(recordedOut, "\n"), "\n")); got != want {
		t.Fatalf("shape mismatch: live has %d rows, recorded %d\nlive:\n%s\nrecorded:\n%s", got, want, liveOut, recordedOut)
	}
	tokens := "  tokens      in 40 · out 12"
	if !strings.Contains(liveOut, tokens) || !strings.Contains(recordedOut, tokens) {
		t.Fatalf("token cells diverge between paths\nlive:\n%s\nrecorded:\n%s", liveOut, recordedOut)
	}
}

func TestStatsJobWatch(t *testing.T) {
	t.Run("terminal lands mid-watch and exits cleanly", func(t *testing.T) {
		e := statsJobEnv(t)
		statsPinJobClock(t, time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC))
		statsJobLog(t, e)

		var out bytes.Buffer
		spec, err := StatsWatch(e, []string{"810"}, false, 2*time.Second, &out)
		if err != nil {
			t.Fatal(err)
		}
		if spec.Interval != 2*time.Second || spec.StopCode != liveStopCode {
			t.Fatalf("watch spec: %+v", spec)
		}
		spec.IsTTY = func() bool { return true }
		waits := 0
		spec.Wait = func(time.Duration) bool {
			waits++
			statsWriteRoot(t, e, statsLine("2026-12-14T10:02:00Z", "mlhamel/factory", `"810"`, "pass", "stub/model", "passed", 40, 12, 120))
			return true
		}
		code, werr := Watch(spec)
		if code != 0 || werr != nil {
			t.Fatalf("Watch: code %d, err %v", code, werr)
		}
		if waits != 1 {
			t.Fatalf("waits=%d — the watch must exit at the terminal frame", waits)
		}
		got := out.String()
		if !strings.Contains(got, "factory stats · job #810 · running\n") {
			t.Fatalf("first frame not the live view:\n%q", got)
		}
		final := "factory stats · job #810 · recorded\n" +
			"  tokens      in 40 · out 12\n" +
			"  model       stub/model\n" +
			"  session     passed · dur 2m\n"
		if !strings.Contains(got, final) {
			t.Fatalf("final frame not the recorded totals:\n%q", got)
		}
		if strings.Contains(got, "  note        ") {
			t.Fatalf("totals that match the tail must not carry a note:\n%q", got)
		}
	})
	t.Run("reader divergence renders its note", func(t *testing.T) {
		e := statsJobEnv(t)
		statsPinJobClock(t, time.Date(2026, 12, 14, 10, 5, 0, 0, time.UTC))
		statsJobLog(t, e)

		var out bytes.Buffer
		spec, err := StatsWatch(e, []string{"810"}, false, 2*time.Second, &out)
		if err != nil {
			t.Fatal(err)
		}
		spec.IsTTY = func() bool { return true }
		spec.Wait = func(time.Duration) bool {
			statsWriteRoot(t, e, statsLine("2026-12-14T10:02:00Z", "mlhamel/factory", `"810"`, "pass", "", "failed", 60, 30, 120))
			return true
		}
		if _, err := Watch(spec); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.Contains(got, "  note        record ahead of the last tail — final step not yet flushed\n") {
			t.Fatalf("divergence note missing:\n%q", got)
		}
	})
}

func TestStatsWatchInterval(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
		die  string
	}{
		{in: "", want: MinWatchIntervalSeconds * time.Second},
		{in: "3", want: 3 * time.Second},
		{in: "1", want: MinWatchIntervalSeconds * time.Second},
		{in: "0", want: MinWatchIntervalSeconds * time.Second},
		{in: "x", die: `invalid --watch-interval "x" (seconds)`},
	}
	for _, c := range cases {
		d, err := StatsWatchInterval(c.in)
		if c.die != "" {
			if err == nil || !strings.Contains(err.Error(), c.die) {
				t.Fatalf("StatsWatchInterval(%q): %v, want die %q", c.in, err, c.die)
			}
			continue
		}
		if err != nil || d != c.want {
			t.Fatalf("StatsWatchInterval(%q) = (%v, %v), want %v", c.in, d, err, c.want)
		}
	}
}

func TestStatsJobNoneView(t *testing.T) {
	e := statsJobEnv(t)
	out, err := Stats(e, []string{"809"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := "factory stats · job #809 · no session on record\n"; out != want {
		t.Fatalf("jobless view:\n%q\nwant:\n%q", out, want)
	}
}

// No repo anywhere — a plain env whose repo probe has no git origin —
// and the job view refuses rather than guessing.
func TestStatsJobNeedsRepo(t *testing.T) {
	e := statsEnv(t)
	e.RepoDir = filepath.Join(e.Root, "not-git")
	if _, err := Stats(e, []string{"810"}, false); err == nil || !strings.Contains(err.Error(), "stats: the job view needs a repo — point it at one with --repo or QUEUE_REPO") {
		t.Fatalf("missing-repo job view: %v, want the repo arg error", err)
	}
}

func TestStatsJobArgumentConflicts(t *testing.T) {
	e := statsJobEnv(t)
	cases := []struct {
		argv []string
		die  string
	}{
		{[]string{"810", "--issue", "9"}, "--issue cannot be combined with the 810 argument — both pick one session — give the job number alone"},
		{[]string{"810", "--json"}, "--json cannot be combined with the 810 argument — the job view prints text, not JSON"},
		{[]string{"810", "--by", "kind"}, "--by cannot be combined with the 810 argument — the job view is one session, not a grouping"},
		{[]string{"810", "--kind", "run"}, "--kind cannot be combined with the 810 argument — the job view is one session, not a filter"},
		{[]string{"810", "--model", "m"}, "--model cannot be combined with the 810 argument — the job view is one session, not a filter"},
		{[]string{"810", "--outcome", "passed"}, "--outcome cannot be combined with the 810 argument — the job view is one session, not a filter"},
		{[]string{"810", "--since", "30d"}, "--since cannot be combined with the 810 argument — the job view shows one session, not a window"},
		{[]string{"810", "--until", "2026-12-13"}, "--until cannot be combined with the 810 argument — the job view shows one session, not a window"},
		{[]string{"810", "905"}, "job given twice"},
		{[]string{"905x"}, `stats wants a job number, got "905x"`},
	}
	for _, c := range cases {
		if _, err := Stats(e, c.argv, false); err == nil || !strings.Contains(err.Error(), c.die) {
			t.Fatalf("stats %v: %v, want die %q", c.argv, err, c.die)
		}
	}
}

func TestStatsWatchRefusesNonJob(t *testing.T) {
	e := statsJobEnv(t)
	if _, err := StatsWatch(e, nil, false, 2*time.Second, io.Discard); err == nil || !strings.Contains(err.Error(), "stats: --watch watches one job — give the job number to watch") {
		t.Fatalf("stats --watch without a job: %v, want the one-job refusal", err)
	}
}

// ---- running jobs list (#811) ------------------------------------------

// statsRunningLog writes one pass-session log — the name shape the
// queue mints — under a scan dir's logs/ and returns its path. The
// state-root scan idiom is the same one TestStatsRepoScanMultiSource
// reads: dirs under config.StateQueueBase(), beneath the pinned HOME.
func statsRunningLog(t *testing.T, slug, issue, stamp, frame string) string {
	t.Helper()
	path := filepath.Join(config.StateQueueBase(), slug, "logs",
		fmt.Sprintf("issue-%s-%s.log", issue, stamp))
	statsWriteLog(t, path, frame)
	return path
}

func TestStatsRunningJobsListTracksAppends(t *testing.T) {
	e := statsEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 6, 30, 0, time.UTC))
	log811 := statsRunningLog(t, "mlhamel--factory", "811", "20261214-100000",
		consumeFrame(`{"input":40,"output":12}`))
	statsRunningLog(t, "mlhamel--factory", "812", "20261214-100200",
		consumeFrame(`{"input":7,"output":2}`))
	// #811's only costs record is prior-session history (it precedes
	// the log's start): its model is reported, its tokens are not. The
	// issue is a JSON string — the shape AppendCost serializes.
	statsWriteLog(t, filepath.Join(config.StateQueueBase(), "mlhamel--factory", "costs.jsonl"),
		statsLine("2026-12-14T09:00:00Z", "mlhamel/factory", `"811"`, "pass", "stub/model", "pr", 999, 999, 60))

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	wantList := "\n  running now · 2 jobs\n" +
		"  #811 · in 40 · out 12 · model stub/model · running · elapsed 6m\n" +
		"  #812 · in 7 · out 2 · model n/a · running · elapsed 4m\n"
	if !strings.Contains(out, wantList) {
		t.Fatalf("running list:\n%s\nwant fragment:\n%q", out, wantList)
	}

	// The run continues and appends its step; the next aggregate view
	// counts the appended bytes — in 50 · out 17 — while the other
	// job's row stands untouched.
	if err := appendFile(log811, consumeFrame(`{"input":10,"output":5}`)+"\n"); err != nil {
		t.Fatal(err)
	}
	out, err = Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "  #811 · in 50 · out 17 · model stub/model · running · elapsed 6m\n") {
		t.Fatalf("appended steps not reflected in the running list:\n%s", out)
	}
	if !strings.Contains(out, "  #812 · in 7 · out 2 · model n/a · running · elapsed 4m\n") {
		t.Fatalf("the other running job lost its row:\n%s", out)
	}
}

// A terminal record on or after the session's start is the session's
// ending — #810's recorded view owns it and the running list must not
// list it; a record before the start is prior history and must not
// end the next session either.
func TestStatsRunningTerminalJobSuppressed(t *testing.T) {
	e := statsEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 3, 0, 0, time.UTC))
	statsRunningLog(t, "mlhamel--factory", "813", "20261214-100000",
		consumeFrame(`{"input":40,"output":12}`))
	statsRunningLog(t, "mlhamel--factory", "814", "20261214-100100",
		consumeFrame(`{"input":9,"output":3}`))
	statsWriteLog(t, filepath.Join(config.StateQueueBase(), "mlhamel--factory", "costs.jsonl"),
		statsLine("2026-12-14T10:03:00Z", "mlhamel/factory", `"813"`, "pass", "stub/model", "passed", 40, 12, 180),
		statsLine("2026-12-14T09:00:00Z", "mlhamel/factory", `"814"`, "pass", "stub/model", "pr", 77, 22, 60))

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "#813") {
		t.Fatalf("ended session read as running:\n%s", out)
	}
	want814 := "\n  running now · 1 job\n" +
		"  #814 · in 9 · out 3 · model stub/model · running · elapsed 2m\n"
	if !strings.Contains(out, want814) {
		t.Fatalf("prior-session record must leave the session running:\n%s\nwant fragment:\n%q", out, want814)
	}
}

// A live burn writes nothing to costs.jsonl, so the aggregate itself
// reads quiet — and the live list is still the answer.
func TestStatsRunningOnQuietPath(t *testing.T) {
	e := statsEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 2, 0, 0, time.UTC))
	statsRunningLog(t, "mlhamel--factory", "815", "20261214-100000",
		consumeFrame(`{"input":5,"output":1}`))

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	quiet := fmt.Sprintf("stats: no cost log under %s (window", config.StateQueueBase())
	if !strings.Contains(out, quiet) {
		t.Fatalf("quiet message without the cost log:\n%s", out)
	}
	want := "\n  running now · 1 job\n" +
		"  #815 · in 5 · out 1 · model n/a · running · elapsed 2m\n"
	if !strings.Contains(out, want) {
		t.Fatalf("quiet output must still list the live burn:\n%s\nwant fragment:\n%q", out, want)
	}
}

// Multiple scan dirs are in play: each row names the repo it belongs
// to, ordered repo then issue.
func TestStatsRunningRepoPrefixMultiSource(t *testing.T) {
	e := statsEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 2, 0, 0, time.UTC))
	statsRunningLog(t, "mlhamel--factory", "816", "20261214-100000",
		consumeFrame(`{"input":1,"output":2}`))
	statsRunningLog(t, "acme--other", "714", "20261214-100000",
		consumeFrame(`{"input":3,"output":4}`))

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "\n  running now · 2 jobs\n" +
		"  acme/other  #714 · in 3 · out 4 · model n/a · running · elapsed 2m\n" +
		"  mlhamel/factory  #816 · in 1 · out 2 · model n/a · running · elapsed 2m\n"
	if !strings.Contains(out, want) {
		t.Fatalf("multi-source rows:\n%s\nwant fragment:\n%q", out, want)
	}
}

// --json stays a pure aggregate document and the --issue view renders
// its own shape — neither meets the running list.
func TestStatsRunningSectionStaysOffJSONAndIssue(t *testing.T) {
	e := statsEnv(t)
	statsPinJobClock(t, time.Date(2026, 12, 14, 10, 2, 0, 0, time.UTC))
	statsRunningLog(t, "mlhamel--factory", "817", "20261214-100000",
		consumeFrame(`{"input":1,"output":1}`))
	statsWriteLog(t, filepath.Join(config.StateQueueBase(), "mlhamel--factory", "costs.jsonl"),
		statsLine("2026-12-14T09:00:00Z", "mlhamel/factory", `"900"`, "pass", "stub/model", "pr", 5, 5, 5))

	jsonOut, err := Stats(e, []string{"--json"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(jsonOut, "running now") {
		t.Fatalf("--json must stay a pure aggregate document:\n%s", jsonOut)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
		t.Fatalf("--json broke as a document: %v\n%s", err, jsonOut)
	}
	issueOut, err := Stats(e, []string{"--issue", "817"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(issueOut, "running now") {
		t.Fatalf("--issue must render its own view, not the running list:\n%s", issueOut)
	}
}

// ---- quiet gate on the running list (#992) ------------------------------

func TestStatsQuietSeconds(t *testing.T) {
	if got := (&Env{}).GetStatsQuietSeconds(); got != stallSecondsDefault {
		t.Fatalf("no knob: %ds, want the stall default %d", got, stallSecondsDefault)
	}
	for _, bad := range []string{"garbage", "0", "-5"} {
		if got := (&Env{StatsQuietMinutes: bad}).GetStatsQuietSeconds(); got != stallSecondsDefault {
			t.Fatalf("knob %q: %ds, want the stall default %d", bad, got, stallSecondsDefault)
		}
	}
	if got := (&Env{StatsQuietMinutes: "2"}).GetStatsQuietSeconds(); got != 120 {
		t.Fatalf("knob 2: %ds, want 120", got)
	}
	if got := (&Env{StatsQuietMinutes: "9223372036854775807"}).GetStatsQuietSeconds(); got != math.MaxInt64/60*60 {
		t.Fatalf("knob MaxInt64: %ds, want the overflow clamp %d", got, math.MaxInt64/60*60)
	}
}

// A session log that has stopped moving past the quiet window is not
// "running now" — the pinned clock reads its mtime two hours back, past
// the 15-minute default, and only the fresh log survives the scan.
func TestStatsRunningDropsQuietLog(t *testing.T) {
	e := statsEnv(t)
	now := time.Date(2026, 12, 14, 10, 6, 30, 0, time.UTC)
	statsPinJobClock(t, now)
	fresh := statsRunningLog(t, "mlhamel--factory", "811", "20261214-100000",
		consumeFrame(`{"input":40,"output":12}`))
	dead := statsRunningLog(t, "mlhamel--factory", "812", "20261214-100200",
		consumeFrame(`{"input":7,"output":2}`))
	if err := os.Chtimes(fresh, now, now); err != nil {
		t.Fatal(err)
	}
	quiet := now.Add(-2 * time.Hour) // past the 15-minute default window
	if err := os.Chtimes(dead, quiet, quiet); err != nil {
		t.Fatal(err)
	}

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "\n  running now · 1 job\n") {
		t.Fatalf("the dead session must leave the running list:\n%s", out)
	}
	if !strings.Contains(out, "  #811 · in 40 · out 12 · model n/a · running · elapsed 6m\n") {
		t.Fatalf("the fresh session dropped out of the running list:\n%s", out)
	}
	if strings.Contains(out, "#812") {
		t.Fatalf("the quiet-dead log is still listed as running:\n%s", out)
	}
}

// The knob tightens the window: QUEUE_STATS_QUIET_MINUTES=1 drops a log
// 90 seconds quiet, one the 15-minute default would still call live.
func TestStatsQuietMinutesKnobTightens(t *testing.T) {
	e := statsEnv(t)
	now := time.Date(2026, 12, 14, 10, 6, 30, 0, time.UTC)
	statsPinJobClock(t, now)
	e.StatsQuietMinutes = "1"
	path := statsRunningLog(t, "mlhamel--factory", "812", "20261214-100200",
		consumeFrame(`{"input":7,"output":2}`))
	quiet := now.Add(-90 * time.Second)
	if err := os.Chtimes(path, quiet, quiet); err != nil {
		t.Fatal(err)
	}

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "#812") {
		t.Fatalf("the 90s-quiet log survived the 1-minute window:\n%s", out)
	}
}

// statsSessionStampAgo renders a session stamp (the unproductive
// tally's format) hours back, in the same zone ClaimedAtFromStamp
// parses in.
func statsSessionStampAgo(hours int) string {
	return time.Now().Add(-time.Duration(hours) * time.Hour).Format("20060102-150405")
}

// #1175: costs.jsonl reasons tally as normalized heads — cut at the
// autopsy/why separators, digits squashed — ranked count-descending in
// the text section and the JSON array. A silent record stays in the
// window count but out of the reason tally, and raw embedded paths,
// codes and timeouts never leak into the rows.
func TestStatsReasonDistribution(t *testing.T) {
	e := &Env{CostFile: filepath.Join(t.TempDir(), "costs.jsonl")}
	recs := []costRecord{
		{Time: statsStampAgo(1), Repo: "mlhamel/factory", Issue: "1175", Kind: "pass",
			Outcome: "needs-human", Reason: "checkpoint missed — worktree left dirty (wt-3)"},
		{Time: statsStampAgo(2), Repo: "mlhamel/factory", Issue: "1175", Kind: "pass",
			Outcome: "needs-human", Reason: "checkpoint missed: no push inside the budget"},
		{Time: statsStampAgo(3), Repo: "mlhamel/factory", Issue: "1176", Kind: "pass",
			Outcome: "timeout", Reason: "verification timeout after 600s"},
		{Time: statsStampAgo(4), Repo: "mlhamel/factory", Issue: "1176", Kind: "pass",
			Outcome: "pr"}, // silent record: counted in the window, not as a reason
	}
	for _, rec := range recs {
		if err := AppendCost(e, rec); err != nil {
			t.Fatalf("AppendCost: %v", err)
		}
	}

	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "reason · 3 of 4 session(s) say why"; !strings.Contains(out, want) {
		t.Fatalf("missing reason header %q in:\n%s", want, out)
	}
	for _, junk := range []string{"worktree left dirty", "no push inside the budget", "600s", "wt-3"} {
		if strings.Contains(out, junk) {
			t.Fatalf("raw reason tail %q leaked into:\n%s", junk, out)
		}
	}
	if i, j := strings.Index(out, "checkpoint missed"), strings.Index(out, "verification timeout after Ns"); i < 0 || j < 0 || i > j {
		t.Fatalf("rows not count-descending (checkpoint %d, timeout %d):\n%s", i, j, out)
	}

	out, err = Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Reasons []struct {
			Reason string `json:"reason"`
			Count  int    `json:"count"`
		} `json:"reasons"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Reasons) != 2 || doc.Reasons[0].Reason != "checkpoint missed" || doc.Reasons[0].Count != 2 ||
		doc.Reasons[1].Reason != "verification timeout after Ns" || doc.Reasons[1].Count != 1 {
		t.Fatalf("reasons array = %+v", doc.Reasons)
	}
}

// #1175: drain autopsy classes tally from the sibling
// unproductive-state.json's passes — written by the production writer —
// windowed by the pass stamps. An out-of-window pass and a classless
// pass contribute nothing; the JSON array ranks count-descending.
func TestStatsClassDistribution(t *testing.T) {
	dir := t.TempDir()
	e := &Env{CostFile: filepath.Join(dir, "costs.jsonl"),
		UnproductiveStateFile: filepath.Join(dir, "unproductive-state.json")}
	if err := AppendCost(e, costRecord{Time: statsStampAgo(1), Repo: "mlhamel/factory",
		Issue: "714", Kind: "pass", Model: "stub/model", Outcome: "needs-human"}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	// The production writer records the passes. A tally keeps only
	// UnproductivePassesKept (3) newest passes per issue, so the
	// window's classes are spread across issues: 2 infrastructure + 1
	// provider-stall stay in window, the 31d-old oversize sits past
	// the 30d window, and the classless pass is not a classification.
	passes := []struct {
		issue  string
		p      UnproductivePass
		wantIn bool // counted: in window and classified
	}{
		{"714", UnproductivePass{Stamp: statsSessionStampAgo(2), Class: "infrastructure"}, true},
		{"715", UnproductivePass{Stamp: statsSessionStampAgo(3), Class: "provider-stall"}, true},
		{"716", UnproductivePass{Stamp: statsSessionStampAgo(4), Class: "infrastructure"}, true},
		{"717", UnproductivePass{Stamp: statsSessionStampAgo(31 * 24), Class: "oversize"}, false}, // past the 30d window
		{"718", UnproductivePass{Stamp: statsSessionStampAgo(5)}, false},                          // classless
	}
	for _, tc := range passes {
		if _, ok := UnproductiveAdvance(e, tc.issue, tc.p); !ok {
			t.Fatalf("UnproductiveAdvance(%s) rejected", tc.p.Stamp)
		}
	}

	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := "autopsy class · 3 pass(es) classified"; !strings.Contains(out, want) {
		t.Fatalf("missing class header %q in:\n%s", want, out)
	}
	if i, j := strings.Index(out, "infrastructure"), strings.Index(out, "provider-stall"); i < 0 || j < 0 || i > j {
		t.Fatalf("rows not count-descending (infrastructure %d, provider-stall %d):\n%s", i, j, out)
	}
	if strings.Contains(out, "oversize") {
		t.Fatalf("out-of-window class oversize leaked into:\n%s", out)
	}

	out, err = Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Classes []struct {
			Class string `json:"class"`
			Count int    `json:"count"`
		} `json:"classes"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, out)
	}
	if len(doc.Classes) != 2 || doc.Classes[0].Class != "infrastructure" || doc.Classes[0].Count != 2 ||
		doc.Classes[1].Class != "provider-stall" || doc.Classes[1].Count != 1 {
		t.Fatalf("classes array = %+v", doc.Classes)
	}
}

// #1175: the JSON distributions are always arrays — an empty tally
// marshals as [] (never null), so consumers can range them unguarded.
// A kept record with no Reason and a missing state file (readable
// fail-open) is the empty shape.
func TestStatsDistributionsEmptyJSON(t *testing.T) {
	e := &Env{CostFile: filepath.Join(t.TempDir(), "costs.jsonl")}
	if err := AppendCost(e, costRecord{Time: statsStampAgo(1), Repo: "mlhamel/factory",
		Issue: "9", Kind: "pass", Outcome: "pr"}); err != nil {
		t.Fatalf("AppendCost: %v", err)
	}
	out, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"reasons": []`, `"classes": []`} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, `"reasons": null`) || strings.Contains(out, `"classes": null`) {
		t.Fatalf("null distribution leaked in:\n%s", out)
	}
}

// #1175: the reason bucket key is the head before the earliest " — " or
// ": " separator (autopsy tails and why clauses), digit runs squashed
// to N, capped at 96 runes with an ellipsis tail.
func TestStatsReasonHead(t *testing.T) {
	cases := []struct{ in, want string }{
		{"checkpoint missed — worktree left dirty", "checkpoint missed"},
		{"checkpoint missed: no push inside the budget", "checkpoint missed"},
		{"verification timeout after 600s", "verification timeout after Ns"},
		{"attempt 3 failed: exit 17", "attempt N failed"},
		{"  spaced out  ", "spaced out"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := statsReasonHead(tc.in); got != tc.want {
			t.Fatalf("statsReasonHead(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	long := strings.Repeat("é", 120) // rune-safe: 96 runes + the ellipsis
	got := statsReasonHead(long)
	if n := len([]rune(got)); n != 97 || !strings.HasSuffix(got, "…") {
		t.Fatalf("cap: got %d runes, want 97 with an ellipsis tail", n)
	}
}

// ---- #1176 the cost lens: table math, estimates, success view ----

// statsPricingFile writes a pricing.json and points QUEUE_PRICING_FILE
// at it; the empty string makes a missing file (pricingPath keeps the
// HOME default). Returns the path for provenance assertions.
func statsPricingFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pricing.json")
	if content != "" {
		statsWriteLog(t, path, content)
	}
	t.Setenv("QUEUE_PRICING_FILE", path)
	return path
}

// testStatsJSONCost mirrors the doc's cost object shape.
type testStatsJSONCost struct {
	Source           string            `json:"pricing_source"`
	Currency         string            `json:"currency"`
	Total            float64           `json:"total"`
	PerSession       *float64          `json:"per_session"`
	PerIssue         *float64          `json:"per_issue"`
	PricedSessions   int               `json:"priced_sessions"`
	UnpricedSessions int               `json:"unpriced_sessions"`
	Sessions         int               `json:"sessions"`
	PRs              int               `json:"prs"`
	SuccessRate      *float64          `json:"success_rate"`
	CleanPRIssues    int               `json:"clean_pr_issues"`
	PRIssues         int               `json:"pr_issues"`
	IssuesPriced     int               `json:"issues_priced"`
	ByModel          []testStatsJModel `json:"by_model"`
	Warnings         []string          `json:"warnings"`
}

type testStatsJModel struct {
	Model     string  `json:"model"`
	Total     float64 `json:"total"`
	Sessions  int     `json:"sessions"`
	TokensIn  int64   `json:"tokens_in"`
	TokensOut int64   `json:"tokens_out"`
}

func TestStatsCostEstimates(t *testing.T) {
	e := statsEnv(t)
	path := statsPricingFile(t, `{"currency":"USD",`+
		`"models":{"anthropic/claude-x":{"in":3,"out":15}},`+
		`"fallback":{"in":1,"out":2}}`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(3), "mlhamel/factory", `"1176"`, "pass", "anthropic/claude-x", "pr", 1_000_000, 500_000, 600),
		statsLine(statsStampAgo(2), "mlhamel/factory", `"1175"`, "pass", "other/model", "needs-human", 1_000_000, 1_000_000, 60),
		statsLine(statsStampAgo(1), "factory", `"999"`, "pass", "anthropic/claude-x", "needs-human", nil, nil, 60),
	)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"cost · $13.50 total (USD) · rates from " + path,
		"  $/session   $6.75  (2 priced of 3 session(s))",
		"  $/issue     $6.75  (2 priced of 3 issue(s))",
		"  success     33%  (1 pr of 3 session(s)) · clean 1 of 1 PR issue(s) (one PR, no later pass)",
		"  anthropic/claude-x  $10.50  1 sess  1.0M/500.0k tok",
		"other/model",
		"$3.00  1 sess  1.0M/1.0M tok",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("cost text missing %q:\n%s", frag, out)
		}
	}
	// claude-x outranks other/model even though the tie-break keeps
	// alphabetical names inside equal spend. #1198: the run-identities
	// block restates models below the dims by design, so the ranking
	// claim is about the cost region alone.
	costRegion := ""
	if iCost := strings.Index(out, "cost · "); iCost >= 0 {
		costRegion = out[iCost:]
	} else {
		t.Fatalf("cost block missing:\n%s", out)
	}
	if strings.Index(costRegion, "other/model") < strings.Index(costRegion, "anthropic/claude-x  $10.50") {
		t.Fatalf("model rows not ranked by spend:\n%s", out)
	}
	if strings.Contains(out, "<unpriced>") {
		t.Fatalf("fallback priced everything; no unpriced row should render:\n%s", out)
	}

	var doc struct {
		Cost *testStatsJSONCost `json:"cost"`
	}
	jout, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, jout)
	}
	if doc.Cost == nil {
		t.Fatalf("cost object missing:\n%s", jout)
	}
	c := doc.Cost
	sr := 1.0 / 3.0
	if c.Source != path || c.Currency != "USD" || c.Total != 13.5 ||
		c.PerSession == nil || *c.PerSession != 6.75 ||
		c.PerIssue == nil || *c.PerIssue != 6.75 ||
		c.PricedSessions != 2 || c.UnpricedSessions != 0 ||
		c.Sessions != 3 || c.PRs != 1 ||
		c.SuccessRate == nil || *c.SuccessRate < sr-1e-9 || *c.SuccessRate > sr+1e-9 ||
		c.CleanPRIssues != 1 || c.PRIssues != 1 || c.IssuesPriced != 2 ||
		len(c.ByModel) != 2 || len(c.Warnings) != 0 {
		t.Fatalf("cost json: %+v", c)
	}
	if c.ByModel[0].Model != "anthropic/claude-x" || c.ByModel[0].Total != 10.5 ||
		c.ByModel[0].Sessions != 1 || c.ByModel[0].TokensIn != 1_000_000 || c.ByModel[0].TokensOut != 500_000 ||
		c.ByModel[1].Model != "other/model" || c.ByModel[1].Total != 3.0 {
		t.Fatalf("by_model: %+v", c.ByModel)
	}
}

func TestStatsCostUnpricedAndSilent(t *testing.T) {
	e := statsEnv(t)
	statsPricingFile(t, `{"currency":"USD","models":{"anthropic/claude-x":{"in":3,"out":15}}}`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(2), "mlhamel/factory", `"1177"`, "pass", "anthropic/claude-x", "pr", 1_000_000, 1_000_000, 60),
		statsLine(statsStampAgo(1), "mlhamel/factory", `"999"`, "pass", "unknown/model", "needs-human", 10_000, 20_000, 60),
	)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"cost · $18.00 total (USD) · rates from",
		"  $/session   $18.00  (1 priced of 2 session(s))",
		"  <unpriced>  1 session(s) with tokens, no rate in the table",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("unpriced text missing %q:\n%s", frag, out)
		}
	}
	// #1198: the identities block names unpriced models too — identity
	// is a fact about the run, not a spend row; the claim "no spend
	// row" stays with the cost region.
	if iCost := strings.Index(out, "cost · "); iCost >= 0 {
		if strings.Contains(out[iCost:], "unknown/model") {
			t.Fatalf("unpriced model must not render a spend row:\n%s", out)
		}
	} else {
		t.Fatalf("cost block missing:\n%s", out)
	}

	// No pricing file at all: tokens stay the only currency — the
	// section and the cost object both stay silent (documented
	// contract: no rate configured, no cost figure).
	e2 := statsEnv(t)
	statsWriteRoot(t, e2,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"7"`, "pass", "m", "pr", 100, 200, 60))
	out2, err := Stats(e2, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out2, "cost ·") {
		t.Fatalf("section rendered without a rate table:\n%s", out2)
	}
	jout2, err := Stats(e2, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(jout2, `"cost"`) {
		t.Fatalf("cost object without a rate table:\n%s", jout2)
	}

	// A table with rates but no token-bearing session: silent too.
	e3 := statsEnv(t)
	statsPricingFile(t, `{"currency":"USD","models":{"m":{"in":1,"out":1}}}`)
	statsWriteRoot(t, e3,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"7"`, "pass", "m", "pr", nil, nil, 60))
	out3, err := Stats(e3, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out3, "cost ·") {
		t.Fatalf("section rendered with nothing priced:\n%s", out3)
	}
}

func TestStatsCostCleanPRProxy(t *testing.T) {
	e := statsEnv(t)
	statsPricingFile(t, `{"currency":"USD","fallback":{"in":0.5,"out":1}}`)
	statsWriteRoot(t, e,
		// A: two PR sessions — always rework.
		statsLine(statsStampAgo(4), "mlhamel/factory", `"1170"`, "pass", "m", "pr", 100_000, 100_000, 60),
		statsLine(statsStampAgo(3), "mlhamel/factory", `"1170"`, "pass", "m", "pr", 100_000, 100_000, 60),
		// B: one PR, then a later repair pass — rework.
		statsLine(statsStampAgo(2.5), "mlhamel/factory", `"1171"`, "pass", "m", "pr", 100_000, 100_000, 60),
		statsLine(statsStampAgo(2), "mlhamel/factory", `"1171"`, "pass", "m", "needs-human", 100_000, 100_000, 60),
		// C: a lone PR — clean.
		statsLine(statsStampAgo(1.5), "mlhamel/factory", `"1172"`, "pass", "m", "pr", 100_000, 100_000, 60),
		// D: no PR at all — outside the PR tally.
		statsLine(statsStampAgo(1), "mlhamel/factory", `"1173"`, "pass", "m", "needs-human", 100_000, 100_000, 60),
		// E: one PR followed only by a review-family session (kind
		// review, not pass) — still clean; reviews aren't repairs.
		statsLine(statsStampAgo(0.5), "mlhamel/factory", `"1174"`, "pass", "m", "pr", 100_000, 100_000, 60),
		statsLine(statsStampAgo(0.2), "mlhamel/factory", `"1174"`, "review", "m", "needs-human", 100_000, 100_000, 60),
	)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	want := "  success     62%  (5 pr of 8 session(s)) · clean 2 of 4 PR issue(s) (one PR, no later pass)"
	if !strings.Contains(out, want) {
		t.Fatalf("clean-PR proxy line wrong, want %q:\n%s", want, out)
	}
	var doc struct {
		Cost *testStatsJSONCost `json:"cost"`
	}
	jout, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, jout)
	}
	if doc.Cost == nil || doc.Cost.CleanPRIssues != 2 || doc.Cost.PRIssues != 4 ||
		doc.Cost.PRs != 5 || doc.Cost.Sessions != 8 {
		t.Fatalf("proxy json: %+v", doc.Cost)
	}
}

func TestStatsCostBrokenTable(t *testing.T) {
	// Malformed JSON: the empty table rides in with a warning, and the
	// section renders on the warning's back even without priced spend.
	e := statsEnv(t)
	path := statsPricingFile(t, `{"currency": not json`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"7"`, "pass", "m", "pr", nil, nil, 60))
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"cost · no rates applied · rates from " + path,
		"  warning     pricing.json: malformed JSON ",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("broken-table text missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "embedded defaults") {
		t.Fatalf("source label should name the file, not the defaults:\n%s", out)
	}
	var doc struct {
		Cost *testStatsJSONCost `json:"cost"`
	}
	jout, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, jout)
	}
	if doc.Cost == nil || doc.Cost.Total != 0 || doc.Cost.PricedSessions != 0 ||
		len(doc.Cost.Warnings) != 1 || doc.Cost.PerSession != nil || len(doc.Cost.ByModel) != 0 {
		t.Fatalf("broken-table json: %+v", doc.Cost)
	}
	if !strings.Contains(doc.Cost.Warnings[0], "malformed JSON") {
		t.Fatalf("warning text: %q", doc.Cost.Warnings[0])
	}

	// Unusable entries skip with per-key warnings and count as
	// unpriced, never as free.
	e2 := statsEnv(t)
	statsPricingFile(t, `{"currency":"USD",`+
		`"models":{"bad/model":{"in":-1,"out":5}},`+
		`"fallback":{"in":0,"out":-2}}`)
	statsWriteRoot(t, e2,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"7"`, "pass", "bad/model", "pr", 1_000, 1_000, 60))
	out2, err := Stats(e2, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		`model "bad/model": in is negative — skipped`,
		"fallback: out is negative — skipped",
		"1 session(s) with tokens priced nothing — no rate for their model",
	} {
		if !strings.Contains(out2, frag) {
			t.Fatalf("bad-entry text missing %q:\n%s", frag, out2)
		}
	}
	if strings.Contains(out2, "$0.00 total") {
		t.Fatalf("skipped entries must not price at zero:\n%s", out2)
	}
}

func TestStatsCostDefaultPath(t *testing.T) {
	e := statsEnv(t)
	// No QUEUE_PRICING_FILE: the default location is the queue state
	// base under HOME, beside the per-repo state roots.
	home := os.Getenv("HOME")
	path := filepath.Join(home, ".local", "share", "factory", "queue", "pricing.json")
	statsWriteLog(t, path, `{"currency":"USD","models":{"m":{"in":1,"out":1}}}`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"7"`, "pass", "m", "pr", 1_000_000, 0, 60))
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "cost · $1.00 total (USD) · rates from "+path) {
		t.Fatalf("default-path table not picked up:\n%s", out)
	}
}

func TestStatsCostIssueView(t *testing.T) {
	e := statsEnv(t)
	statsPricingFile(t, `{"currency":"USD","models":{"anthropic/claude-x":{"in":3,"out":15}},"fallback":{"in":1,"out":2}}`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(4), "mlhamel/factory", `"1176"`, "pass", "anthropic/claude-x", "pr", 1_000_000, 500_000, 600),
		statsLine(statsStampAgo(1), "mlhamel/factory", `"1176"`, "review", "anthropic/claude-x", "needs-human", nil, nil, 60),
	)
	out, err := Stats(e, []string{"--issue", "1176"}, true)
	if err != nil {
		t.Fatal(err)
	}
	// The scoped tally: 2 sessions, 1 priced, and the review-family
	// record does not break the clean-PR state.
	want := "  cost        $10.50 of 1 priced of 2 session(s) · clean pr yes (1 PR issue(s))"
	if !strings.Contains(out, want) {
		t.Fatalf("issue cost line wrong, want %q:\n%s", want, out)
	}
	var doc struct {
		Cost *testStatsJSONCost `json:"cost"`
	}
	jout, err := Stats(e, []string{"--json", "--issue", "#1176"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, jout)
	}
	if doc.Cost == nil || doc.Cost.Total != 10.5 || doc.Cost.PerSession == nil || *doc.Cost.PerSession != 10.5 ||
		doc.Cost.PricedSessions != 1 || doc.Cost.Sessions != 2 || doc.Cost.PRs != 1 ||
		doc.Cost.CleanPRIssues != 1 || doc.Cost.PRIssues != 1 {
		t.Fatalf("issue cost json: %+v", doc.Cost)
	}

	// No rates: the issue view's cost line stays silent too.
	e2 := statsEnv(t)
	statsWriteRoot(t, e2,
		statsLine(statsStampAgo(1), "mlhamel/factory", `"1176"`, "pass", "m", "pr", 1_000, 2_000, 60))
	out2, err := Stats(e2, []string{"--issue", "1176"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out2, "  cost ") || strings.Contains(out2, "  cost\t") {
		t.Fatalf("issue cost line without rates:\n%s", out2)
	}
}

// TestStatsCostIssuelessPriced covers a priced run whose only session
// carries no issue field: $/issue must degrade to n/a (0 priced of 0
// issue(s)) instead of a division by zero, and — both text and JSON —
// the per-issue rate must be absent, the success line hidden (no PR
// issues), and a whitespace-padded model key in the rate table must
// still match the record.
func TestStatsCostIssuelessPriced(t *testing.T) {
	e := statsEnv(t)
	path := statsPricingFile(t, `{"currency":"USD","models":{"  priced-m  ":{"in":1,"out":2}}}`)
	statsWriteRoot(t, e,
		statsLine(statsStampAgo(1), "", "", "pass", "priced-m", "", 1_000_000, nil, 60),
	)
	out, err := Stats(e, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, frag := range []string{
		"cost · $1.00 total (USD) · rates from " + path,
		"  $/session   $1.00  (1 priced of 1 session(s))",
		"  $/issue     n/a  (0 priced of 0 issue(s))",
		"  priced-m  $1.00  1 sess  1.0M/0 tok",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("issueless cost text missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "  success     ") {
		t.Fatalf("no PR issues: success line must stay hidden:\n%s", out)
	}
	if strings.Contains(out, "<unpriced>") {
		t.Fatalf("padded key priced the record; unpriced row leaked:\n%s", out)
	}

	var doc struct {
		Cost *testStatsJSONCost `json:"cost"`
	}
	jout, err := Stats(e, []string{"--json"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(jout), &doc); err != nil {
		t.Fatalf("json: %v\n%s", err, jout)
	}
	if doc.Cost == nil {
		t.Fatalf("cost object missing:\n%s", jout)
	}
	c := doc.Cost
	if c.Source != path || c.Total != 1.0 ||
		c.PerSession == nil || *c.PerSession != 1.0 ||
		c.PerIssue != nil || c.IssuesPriced != 0 ||
		c.PricedSessions != 1 || c.UnpricedSessions != 0 ||
		c.Sessions != 1 || c.PRs != 0 ||
		len(c.ByModel) != 1 || c.ByModel[0].Model != "priced-m" ||
		len(c.Warnings) != 0 {
		t.Fatalf("issueless cost json: %+v", c)
	}
}
