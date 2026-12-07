package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// rollupEntry is one line of the per-session cost log (#291 format:
// {"time","repo","issue","kind","model","tokens_in","tokens_out",
// "duration_s","outcome"} in costs.jsonl at the state root,
// QUEUE_COST_FILE to override). Every numeric field is optional —
// V1 records tokens as null — so the parser is tolerant and the
// rollup degrades where they are missing.
type rollupEntry struct {
	Time      string       `json:"time"`
	Repo      string       `json:"repo"`
	Issue     int          `json:"issue"`
	Kind      string       `json:"kind"`
	Model     string       `json:"model"`
	TokensIn  *json.Number `json:"tokens_in"`
	TokensOut *json.Number `json:"tokens_out"`
	DurationS *json.Number `json:"duration_s"`
	Outcome   string       `json:"outcome"`
}

const rollupWindow = 7 * 24 * time.Hour

// Rollup renders the weekly cost rollup: per-repo spend for the last
// 7 days with a trend against the week before, plus the
// timeout-killed sessions. Read-only over the cost log; it never
// re-parses session transcripts and changes no drain behavior.
func Rollup(e *Env, args []string) (string, error) {
	for _, arg := range args {
		return "", ArgError("rollup", fmt.Sprintf("rollup: unknown argument '%s'", arg))
	}
	return runRollup(e, time.Now())
}

// runRollup is Rollup with the clock injected for tests.
func runRollup(e *Env, now time.Time) (string, error) {
	path := rollupCostPath(e)
	entries, skipped, err := rollupParse(path)
	if err != nil {
		return "", DieError{msg: fmt.Sprintf("rollup: %s", err.Error())}
	}
	read := len(entries) + skipped

	curFrom := now.Add(-rollupWindow)
	prevFrom := now.Add(-2 * rollupWindow)

	var cur, prev []rollupEntry
	undated := 0
	for _, en := range entries {
		t, ok := rollupTime(en.Time)
		if !ok {
			undated++
			continue
		}
		if t.After(curFrom) && !t.After(now) {
			cur = append(cur, en)
		} else if t.After(prevFrom) && !t.After(curFrom) {
			prev = append(prev, en)
		}
	}

	stats := map[string]*rollupStats{}
	for _, en := range cur {
		rollupWindowStats(stats, en, 1)
	}
	for _, en := range prev {
		rollupWindowStats(stats, en, 2)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "rollup of 7-day cost windows ending %s UTC (prev week for trend)\n",
		now.UTC().Format("2006-01-02 15:04"))

	if len(cur) == 0 && len(prev) == 0 {
		fmt.Fprintf(&b, "no cost entries in the last 14 days in %s (%d line(s) read", path, read)
		if skipped > 0 {
			fmt.Fprintf(&b, ", %d malformed skipped", skipped)
		}
		b.WriteString(")\n")
		return b.String(), nil
	}

	rollupTable(&b, stats)
	rollupTimeouts(&b, cur)
	rollupFoot(&b, path, read, skipped, undated)
	return b.String(), nil
}

// rollupStats accumulates one repo's numbers across the two windows.
type rollupStats struct {
	curSessions  int
	curTok       int64
	curTokKnown  int
	curDur       float64
	curDurKnown  int
	prevSessions int
	prevTok      int64
	prevTokKnown int
	prevDur      float64
	prevDurKnown int
}

// rollupWindowStats folds one entry into its repo's accumulator for
// the chosen window (1 = last 7 days, 2 = the week before).
func rollupWindowStats(stats map[string]*rollupStats, en rollupEntry, which int) {
	repo := rollupRepo(en)
	s, ok := stats[repo]
	if !ok {
		s = &rollupStats{}
		stats[repo] = s
	}
	tok, tokKnown := rollupTokens(&en)
	dur, durKnown := rollupDuration(&en)
	if which == 1 {
		s.curSessions++
		if tokKnown {
			s.curTok += tok
			s.curTokKnown++
		}
		if durKnown {
			s.curDur += dur
			s.curDurKnown++
		}
		return
	}
	s.prevSessions++
	if tokKnown {
		s.prevTok += tok
		s.prevTokKnown++
	}
	if durKnown {
		s.prevDur += dur
		s.prevDurKnown++
	}
}

// rollupTable renders the per-repo block: 7-day token spend and
// duration, session counts, and the trend against the week before.
// The trend rides the best basis both windows share — tokens when
// known-token sessions exist on both sides, else duration, else bare
// session counts — so unknown-token and sparse logs still trend.
func rollupTable(b *strings.Builder, stats map[string]*rollupStats) {
	repos := make([]string, 0, len(stats))
	for repo, s := range stats {
		if s.curSessions > 0 || s.prevSessions > 0 {
			repos = append(repos, repo)
		}
	}
	if len(repos) == 0 {
		return
	}
	sort.Strings(repos)

	width := len("repo")
	for _, repo := range repos {
		if len(repo) > width {
			width = len(repo)
		}
	}
	fmt.Fprintf(b, "\n  %-*s  %9s  %8s  %9s  %5s  %s\n", width, "repo",
		"7d tok", "7d dur", "sessions", "prev", "trend")
	for _, repo := range repos {
		s := stats[repo]
		tokTxt, durTxt := "n/a", "n/a"
		if s.curTokKnown > 0 {
			tokTxt = rollupTok(s.curTok)
		}
		if s.curDurKnown > 0 {
			durTxt = rollupDur(s.curDur)
		}
		fmt.Fprintf(b, "  %-*s  %9s  %8s  %9d  %5d  %s\n", width, repo,
			tokTxt, durTxt, s.curSessions, s.prevSessions, rollupTrend(s))
	}
}

// rollupTrend word-compares the windows on the chosen basis: ±10% is
// flat, everything beyond is up or down. It is directional (trend,
// not accounting) on purpose.
func rollupTrend(s *rollupStats) string {
	basis, cur, prev := "count", float64(s.curSessions), float64(s.prevSessions)
	if s.curTokKnown > 0 && s.prevTokKnown > 0 {
		basis, cur, prev = "tok", float64(s.curTok), float64(s.prevTok)
	} else if s.curDurKnown > 0 && s.prevDurKnown > 0 {
		basis, cur, prev = "dur", s.curDur, s.prevDur
	}
	switch {
	case prev == 0 && cur == 0, prev == cur:
		return "flat (" + basis + ")"
	case prev == 0 || cur > prev*1.1:
		return "up (" + basis + ")"
	case cur < prev*0.9:
		return "down (" + basis + ")"
	default:
		return "flat (" + basis + ")"
	}
}

// rollupTimeouts renders the timeout-killed sessions of the last 7
// days with their spend where tokens are known; unknown-token rows
// degrade to a quiet "tok unknown".
func rollupTimeouts(b *strings.Builder, cur []rollupEntry) {
	var rows []rollupEntry
	for _, en := range cur {
		if en.Outcome == "timeout" {
			rows = append(rows, en)
		}
	}
	if len(rows) == 0 {
		return
	}
	sort.Slice(rows, func(i, j int) bool { return rollupLess(rows[i], rows[j]) })
	var known int64
	nKnown := 0
	for i := range rows {
		if tok, ok := rollupTokens(&rows[i]); ok {
			known += tok
			nKnown++
		}
	}
	fmt.Fprintf(b, "\ntimeout-killed sessions (7d): %d · spend where tokens known: %s\n",
		len(rows), rollupTokKnown(int64(nKnown), known))
	for i := range rows {
		en := &rows[i]
		label := rollupLabel(*en)
		dur, durKnown := rollupDuration(en)
		durTxt := "dur unknown"
		if durKnown {
			durTxt = rollupDur(dur)
		}
		tok, tokKnown := rollupTokens(en)
		tokTxt := "tok unknown"
		if tokKnown {
			tokTxt = rollupTok(tok)
		}
		fmt.Fprintf(b, "  · %s — %s, %s\n", label, durTxt, tokTxt)
	}
}

// rollupFoot traces what the rollup read: the source log, and the
// lines it had to skip (malformed JSON or undated entries), so a
// degraded run stays visible.
func rollupFoot(b *strings.Builder, path string, read, skipped, undated int) {
	fmt.Fprintf(b, "\nsource: %s · %d line(s) read", path, read)
	if skipped > 0 {
		fmt.Fprintf(b, " · %d malformed skipped", skipped)
	}
	if undated > 0 {
		fmt.Fprintf(b, " · %d undated skipped", undated)
	}
	b.WriteString("\n")
}

// rollupParse reads the whole cost log tolerantly: malformed JSON
// lines are counted and skipped, never fatal. A missing file is not
// an error — the recording half (#291) creates it.
func rollupParse(path string) ([]rollupEntry, int, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	var entries []rollupEntry
	skipped := 0
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var en rollupEntry
		if json.Unmarshal([]byte(line), &en) != nil {
			skipped++
			continue
		}
		entries = append(entries, en)
	}
	return entries, skipped, nil
}

// rollupCostPath resolves the cost log: QUEUE_COST_FILE overrides,
// resolved like the other env paths (~ allowed); the default sits in
// the state root next to the queue data.
func rollupCostPath(e *Env) string {
	return pathMaybeHome(os.Getenv("QUEUE_COST_FILE"),
		filepath.Join(e.Root, "costs.jsonl"))
}

// rollupTime accepts the RFC3339 stamps the recorder writes and the
// common fallbacks; anything else is undated.
func rollupTime(iso string) (time.Time, bool) {
	for _, layout := range []string{
		time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02",
	} {
		if t, err := time.Parse(layout, iso); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// rollupTokens sums the known token counters; ok is false when the
// session carries no token data at all (V1 records them as null).
func rollupTokens(en *rollupEntry) (int64, bool) {
	if en.TokensIn == nil && en.TokensOut == nil {
		return 0, false
	}
	var sum int64
	if en.TokensIn != nil {
		sum += int64(rollupParseNum(string(*en.TokensIn)))
	}
	if en.TokensOut != nil {
		sum += int64(rollupParseNum(string(*en.TokensOut)))
	}
	return sum, true
}

// rollupDuration returns duration_s in seconds when known.
func rollupDuration(en *rollupEntry) (float64, bool) {
	if en.DurationS == nil {
		return 0, false
	}
	return rollupParseNum(string(*en.DurationS)), true
}

func rollupParseNum(raw string) float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func rollupTokKnown(nKnown, total int64) string {
	if nKnown == 0 {
		return "n/a"
	}
	return rollupTok(total)
}

func rollupTok(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fk", float64(n)/1_000)
	default:
		return strconv.FormatInt(n, 10)
	}
}

func rollupDur(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	mins := int64(seconds / 60)
	if seconds > 0 && mins == 0 {
		return "<1m"
	}
	h, m := mins/60, mins%60
	switch {
	case h > 0 && m > 0:
		return fmt.Sprintf("%dh%dm", h, m)
	case h > 0:
		return fmt.Sprintf("%dh", h)
	default:
		return fmt.Sprintf("%dm", m)
	}
}

func rollupRepo(en rollupEntry) string {
	if repo := strings.TrimSpace(en.Repo); repo != "" {
		return repo
	}
	return "<unknown>"
}

func rollupLess(a, b rollupEntry) bool {
	ta, oka := rollupTime(a.Time)
	tb, okb := rollupTime(b.Time)
	if oka && okb && !ta.Equal(tb) {
		return ta.Before(tb)
	}
	return rollupLabel(a) < rollupLabel(b)
}

// rollupLabel names a session as "repo #issue", dropping the issue
// when the log does not carry one.
func rollupLabel(en rollupEntry) string {
	label := rollupRepo(en)
	if en.Issue > 0 {
		label += fmt.Sprintf(" #%d", en.Issue)
	}
	return label
}
