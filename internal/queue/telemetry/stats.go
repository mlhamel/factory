package telemetry

// Stats is the read-only cost-history lens over costs.jsonl (#714): the
// same per-session records rollup reads, grouped and filtered freely —
// by day/week/month/repo/model/kind/outcome — with an --issue total and
// a machine-readable --json twin. Zero new dependencies: the charts are
// hand-drawn Unicode bars, theme-colored only on a live TTY.
//
// Honesty rules carried over from rollup (#291): token aggregates show
// their coverage (known/total), malformed and undated lines are skipped
// and counted, a missing or empty log prints quietly, and when the log
// starts after the requested window opens a note says so. Read-only —
// no merge-state enrichment, nothing written back.

import (
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

// StatsSource is one costs.jsonl to read: Dir names the state-root
// directory the file was found under — the repo fallback for records
// that leave their repo field blank — and Logs is the session-log dir
// paired with that repo (the queue's sibling logs/ of the cost file;
// the explicit repo honors QUEUE_LOG_DIR). Every construction path
// sets it; a source whose Dir names no readable logs scans empty.
type StatsSource struct {
	Dir  string
	Path string
	Logs string
	// State is the source's paired unproductive-state.json (#1175):
	// the tally always lives beside the costs.jsonl it tracks, so the
	// class breakdown derives it as a sibling of Path.
	State string
}

// statsParse reads one costs.jsonl through the shared reader
// (readCostEntries: blank lines pass, malformed lines are skipped and
// counted, undated lines stay in the entry list; a missing file is not
// an error — the default view scans many roots that need not exist)
// and applies the stats-lens normalization on top.
func statsParse(path, fallbackRepo string) ([]costEntry, int, int, error) {
	entries, read, skipped, err := readCostEntries(path)
	if err != nil {
		return nil, 0, 0, err
	}
	for i := range entries {
		en := &entries[i]
		if strings.TrimSpace(en.Repo) == "" {
			en.Repo = fallbackRepo
		}
		// Kind/outcome have a fixed lowercase vocabulary (cost.go); the
		// writer can never emit otherwise, but a hand-fed log can —
		// normalize once here so the exact-match outcome switch and the
		// lowercase flag filters see one canonical form.
		en.Kind = strings.ToLower(strings.TrimSpace(en.Kind))
		en.Outcome = strings.ToLower(strings.TrimSpace(en.Outcome))
	}
	return entries, read, skipped, nil
}

func statsTime(iso string) (time.Time, bool) {
	return rollupTime(strings.TrimSpace(iso))
}

// statsHasTokens tests the coverage-only half of rollupTokens: either
// side of the token pair present counts the session as carrying token
// data.
func statsHasTokens(en *costEntry) bool {
	return en.TokensIn != nil || en.TokensOut != nil
}

// statsIssueLabel renders the issue as "#N" ("" when absent): the raw
// value is a JSON string or number and either decodes leniently
// (costIssueText). An unparseable value passes through trimmed so the
// line still shows up under its own text rather than vanishing.
func statsIssueLabel(en costEntry) string {
	txt := costIssueText(en.Issue)
	if txt == "" {
		return ""
	}
	if n, err := strconv.ParseInt(txt, 10, 64); err == nil {
		return "#" + strconv.FormatInt(n, 10)
	}
	return txt
}

// statsIssueArg normalizes an --issue value to the "#N" label form,
// rejecting anything that is not a plain non-negative number: the
// unsigned parse refuses signs ("-5", "+714") the signed one would
// accept, and "0714" reads back as "#714".
func statsIssueArg(v string) (string, error) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "#")
	n, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return "", fmt.Errorf("--issue wants a number, got %q", v)
	}
	return "#" + strconv.FormatUint(n, 10), nil
}

// statsJobArg normalizes a positional job argument to its digits:
// "810" (or issue-style "#810") reads back as "810"; the unsigned
// parse refuses signs so "-5" and "+714" fail like they do for
// --issue.
func statsJobArg(a string) (string, error) {
	a = strings.TrimPrefix(strings.TrimSpace(a), "#")
	n, err := strconv.ParseUint(a, 10, 64)
	if err != nil {
		return "", fmt.Errorf("stats wants a job number, got %q", a)
	}
	return strconv.FormatUint(n, 10), nil
}

// slugToRepo reverses StateSlug where it is reversible: "owner--repo"
// splits on the first double dash (owner names cannot carry one); a
// slug without one (sanitized leftovers, or "default") passes through.
func slugToRepo(slug string) string {
	if i := strings.Index(slug, "--"); i > 0 {
		return slug[:i] + "/" + slug[i+2:]
	}
	return slug
}

func statsRepoTxt(en costEntry) string {
	if repo := strings.TrimSpace(en.Repo); repo != "" {
		return repo
	}
	return "<unknown>"
}

const (
	statsDefaultWindow = 30 * 24 * time.Hour
	statsTopSessions   = 5
	statsChartSteps    = 8
	statsSpanMaxDays   = 100 * 365 // relative spans cap at ~100 years
)

// The trend curve is anchored in weeks, wider than --by: statsTrendCells
// weeks ending at --until's week plus the same number of prior weeks as
// the Δ baseline.
const (
	statsTrendCells = 8
	statsTrendBase  = 8
)

// The one Unicode ramp the stats charts draw from — but the value lives
// in the repeat length, not the glyph height: statsBar repeats the ramp's
// tallest glyph █ once per ceil(v/max·8) steps, and statsSpark borrows
// the bottom glyph ▁ only for a real zero (· stays an unknown). No font,
// no library.
const StatsRamp = "▁▂▃▄▅▆▇█"

// statsRampRunes is the ramp cut by rune, not byte: the glyphs are
// three bytes in UTF-8 and StatsRamp[:n] would slice mid-rune.
var statsRampRunes = []rune(StatsRamp)

var statsSpanRe = regexp.MustCompile(`^([0-9]+)([dwm])$`)

var statsGroupKinds = []string{"day", "week", "month", "repo", "model", "kind", "outcome"}

var statsValueFlags = map[string]bool{
	"--by": true, "--since": true, "--until": true,
	"--kind": true, "--model": true, "--outcome": true, "--issue": true,
}

type StatsOptions struct {
	since   time.Time
	until   time.Time
	group   string
	kind    string
	model   string
	outcome string
	issue   string
	Job     string
	jsonOut bool
}

// parseStatsSpan accepts a date (YYYY-MM-DD, or a full RFC3339 stamp)
// or a relative span (30d / 4w / 2m — months are calendar months back
// from now). Date-only values are read on the local clock: since takes
// that day's 00:00, until that day's 23:59:59, so "until 2026-12-12"
// keeps everything stamped later that local evening.
func parseStatsSpan(v string, now time.Time, isUntil bool) (time.Time, error) {
	if m := statsSpanRe.FindStringSubmatch(v); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return time.Time{}, fmt.Errorf("span %q wants a positive count", v)
		}
		days := n
		switch m[2] {
		case "w":
			days = n * 7
		case "m":
			days = n * 31
		}
		if days < 0 || days > statsSpanMaxDays { // overflow wraps negative
			return time.Time{}, fmt.Errorf("span %q exceeds the 100-year cap", v)
		}
		switch m[2] {
		case "m":
			return now.AddDate(0, -n, 0), nil
		default:
			return now.Add(-time.Duration(days) * 24 * time.Hour), nil
		}
	}
	if t, err := time.ParseInLocation("2006-01-02", v, time.Local); err == nil {
		if isUntil {
			return t.AddDate(0, 0, 1).Add(-time.Second), nil
		}
		return t, nil
	}
	if t, ok := rollupTime(v); ok {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("want a YYYY-MM-DD date or a span like 30d, 4w, 2m, got %q", v)
}

func ParseStatsArgs(rest []string, now time.Time) (StatsOptions, error) {
	var o StatsOptions
	o.group = "week"
	bySet := false
	set := func(flag, v string) error {
		switch flag {
		case "--by":
			ok := false
			for _, k := range statsGroupKinds {
				if v == k {
					ok = true
					break
				}
			}
			if !ok {
				return fmt.Errorf("--by wants one of %s, got %q",
					strings.Join(statsGroupKinds, "|"), v)
			}
			o.group = v
			bySet = true
		case "--since":
			t, err := parseStatsSpan(v, now, false)
			if err != nil {
				return fmt.Errorf("--since: %v", err)
			}
			o.since = t
		case "--until":
			t, err := parseStatsSpan(v, now, true)
			if err != nil {
				return fmt.Errorf("--until: %v", err)
			}
			o.until = t
		case "--kind":
			o.kind = strings.ToLower(strings.TrimSpace(v))
		case "--model":
			o.model = strings.TrimSpace(v)
		case "--outcome":
			o.outcome = strings.ToLower(strings.TrimSpace(v))
		case "--issue":
			if o.issue != "" {
				return fmt.Errorf("--issue given twice")
			}
			label, err := statsIssueArg(v)
			if err != nil {
				return err
			}
			o.issue = label
		default:
			return fmt.Errorf("unknown argument '%s'", flag)
		}
		return nil
	}
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		var flag, inline string
		if v, ok := strings.CutPrefix(a, "--"); ok {
			if f, val, hasEq := strings.Cut(v, "="); hasEq {
				flag, inline = "--"+f, val
			} else {
				flag = "--" + v
			}
		} else {
			if o.Job != "" {
				return o, fmt.Errorf("job given twice")
			}
			digits, err := statsJobArg(a)
			if err != nil {
				return o, err
			}
			o.Job = digits
			continue // a positional token is done — the flag tail does not apply
		}
		if flag == "--json" {
			if inline != "" {
				return o, fmt.Errorf("flag --json takes no value")
			}
			o.jsonOut = true
			continue
		}
		if _, ok := statsValueFlags[flag]; !ok {
			return o, fmt.Errorf("unknown argument '%s'", flag)
		}
		if inline != "" {
			if err := set(flag, inline); err != nil {
				return o, err
			}
			continue
		}
		if i+1 >= len(rest) {
			return o, fmt.Errorf("flag %s requires a value", flag)
		}
		i++
		if err := set(flag, rest[i]); err != nil {
			return o, err
		}
	}
	if o.issue != "" && bySet {
		return o, fmt.Errorf("--issue and --by cannot be combined — the issue view is one total, not a grouping")
	}
	if o.Job != "" {
		conflict := func(flag, reason string) (StatsOptions, error) {
			return o, fmt.Errorf("%s cannot be combined with the %s argument — %s", flag, o.Job, reason)
		}
		if o.issue != "" {
			return conflict("--issue", "both pick one session — give the job number alone")
		}
		if o.jsonOut {
			return conflict("--json", "the job view prints text, not JSON")
		}
		if bySet {
			return conflict("--by", "the job view is one session, not a grouping")
		}
		for _, kv := range [][2]string{
			{"--kind", o.kind}, {"--model", o.model}, {"--outcome", o.outcome},
		} {
			if kv[1] != "" {
				return conflict(kv[0], "the job view is one session, not a filter")
			}
		}
		if !o.since.IsZero() {
			return conflict("--since", "the job view shows one session, not a window")
		}
		if !o.until.IsZero() {
			return conflict("--until", "the job view shows one session, not a window")
		}
	}
	if !o.since.IsZero() && !o.until.IsZero() && o.until.Before(o.since) {
		return o, fmt.Errorf("--until %s is before --since %s",
			o.until.Format("2006-01-02"), o.since.Format("2006-01-02"))
	}
	return o, nil
}

// statsIsTemporal reports whether the grouping is time-based — the
// charts apply to those groupings only.
func statsIsTemporal(g string) bool {
	return g == "day" || g == "week" || g == "month"
}

// Stats prints the cost-history view over the cost log. explicit is
// true when the caller pointed at one repo (a --repo/--dir flag or
// QUEUE_REPO): the view then scopes to that repo's log alone. The
// default — no pointer — scans every repo's log under the queue state
// root. QUEUE_COST_FILE always wins, exactly as rollup resolves its
// path. Read-only by contract: unlike rollup it does not even run the
// legacy-state migration — nothing here writes.
//
// A positional job argument switches to the per-job view: the one
// session's consumption, live when it is still running and from its
// recorded terminal record once it finished (statsJobView).
func Stats(e *Env, rest []string, explicit bool) (string, error) {
	now := time.Now()
	o, err := ParseStatsArgs(rest, now)
	if err != nil {
		return "", ArgError("stats", "stats: "+err.Error())
	}
	if o.Job != "" {
		return statsJobView(e, o.Job, explicit)
	}
	if o.since.IsZero() {
		o.since = now.Add(-statsDefaultWindow)
	}
	if o.until.IsZero() {
		o.until = now
	}
	return runStats(e, o, explicit)
}

// StatsSources resolves the cost logs to read. QUEUE_COST_FILE wins
// outright; an explicit repo pointer reads that repo's log alone; the
// default scans every state-root directory. When the scan finds no
// directory at all the per-repo log still gets one read so an isolated
// Root (override, test) works.
// statsStateFor pairs a cost log with its unproductive tally: the
// state file lives beside the costs.jsonl it tracks (the queue-root
// layout), except when QUEUE_UNPRODUCTIVE_STATE_FILE relocates it — a
// single-log override that applies to the single-source reads here and
// never to the all-repos scan, which derives the sibling for each
// seeded root so no tally is ever counted twice.
func statsStateFor(costPath string) string {
	if f := config.PathMaybeHome(os.Getenv("QUEUE_UNPRODUCTIVE_STATE_FILE"), ""); f != "" {
		return f
	}
	return filepath.Join(filepath.Dir(costPath), "unproductive-state.json")
}

func StatsSources(e *Env, explicit bool) []StatsSource {
	if f := config.PathMaybeHome(os.Getenv("QUEUE_COST_FILE"), ""); f != "" {
		return []StatsSource{{Dir: filepath.Base(filepath.Dir(f)), Path: f,
			Logs: filepath.Join(filepath.Dir(f), "logs"), State: statsStateFor(f)}}
	}
	if explicit {
		if e.CostFile == "" {
			e.CostFile = rollupCostPath(e)
		}
		logs := e.LogDir
		if logs == "" {
			logs = filepath.Join(filepath.Dir(e.CostFile), "logs")
		}
		return []StatsSource{{Dir: e.Slug, Path: e.CostFile, Logs: logs,
			State: statsStateFor(e.CostFile)}}
	}
	var srcs []StatsSource
	base := config.StateQueueBase()
	des, _ := os.ReadDir(base)
	for _, de := range des {
		if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
			continue
		}
		srcs = append(srcs, StatsSource{
			Dir:   de.Name(),
			Path:  filepath.Join(base, de.Name(), "costs.jsonl"),
			Logs:  filepath.Join(base, de.Name(), "logs"),
			State: filepath.Join(base, de.Name(), "unproductive-state.json"),
		})
	}
	if srcs == nil {
		costPath := rollupCostPath(e)
		logs := e.LogDir
		if logs == "" {
			logs = filepath.Join(filepath.Dir(costPath), "logs")
		}
		srcs = []StatsSource{{Dir: e.Slug, Path: costPath, Logs: logs,
			State: statsStateFor(costPath)}}
	}
	return srcs
}

// statsAgg accumulates one group's raw counts; the derived metrics —
// rates, duration quantiles, per-PR tokens — are computed at render
// time so the table's wording and the JSON's nulls share one source.
type statsAgg struct {
	key    string
	sortBy time.Time

	session int
	pass    int
	prs     int
	needsH  int
	timeout int
	done    int
	errors  int

	durs []float64

	tokIn   int64
	tokInN  int
	tokOut  int64
	tokOutN int
	prTok   int64
	prTokN  int
}

type statsTrendCell struct {
	monday time.Time // Monday, local week start
	sessn  int
	pass   int
	prs    int
	tok    int64
	tokN   int // sessions carrying token data
}

type statsData struct {
	p        theme.Palette
	opts     StatsOptions
	sources  []StatsSource
	groups   []*statsAgg
	kept     []costEntry
	read     int
	skipped  int
	undated  int
	logStart time.Time
	tokAnyN  int

	// drain wedge accounting (#942): sentinel records (kind "drain")
	// never enter groups or d.kept — the grouped view counts them for
	// the foot and the JSON doc, the --issue view never matches them.
	drainFails int
	lastDrain  *costEntry
	lastDrainT time.Time

	// #1175 distributions: reasons over the window-kept records
	// (normalized heads — exact reasons embed log paths and exit
	// codes, so raw strings bucket a count per session), autopsy
	// classes over the paired tallies' passes (windowed by pass
	// stamp). Both are gathered read-only; nothing here writes.
	reasons map[string]int
	classes map[string]int

	// #1176 cost lens: the loaded per-model rate table plus the
	// window's priced accruals. The table comes from pricing.json
	// beside the queue state (QUEUE_PRICING_FILE overrides); with no
	// file on disk it is the empty default and stays silent — tokens
	// remain the only currency. Nothing here writes to the queue.
	price *pricingTable
	cost  *statsCost

	// trend: week cells oldest first — the statsTrendBase baseline then
	// the statsTrendCells curve — ending at until's Monday; a zero
	// anchor (the --issue view) turns the curve off.
	trendAnchor time.Time
	trend       [statsTrendCells + statsTrendBase]statsTrendCell
}

// statsDimKey maps an entry to its group key for the non-time dims;
// blanks gather under "<unknown>" so nothing vanishes from the table.
func statsDimKey(dim string, en costEntry) string {
	switch dim {
	case "repo":
		return statsRepoTxt(en)
	case "model":
		if v := strings.TrimSpace(en.Model); v != "" {
			return v
		}
	case "kind":
		if v := strings.TrimSpace(en.Kind); v != "" {
			return v
		}
	default:
		if v := strings.TrimSpace(en.Outcome); v != "" {
			return v
		}
	}
	return "<unknown>"
}

// statsPeriodKey maps an entry to its time-bucket key: day ISO, week
// Monday-start marked with a " wk" suffix, month YYYY-MM. Weeks anchor
// on the local clock.
func statsPeriodKey(g string, t time.Time) string {
	local := t.Local()
	switch g {
	case "day":
		return local.Format("2006-01-02")
	case "week":
		monday := local.AddDate(0, 0, -(int(local.Weekday())+6)%7)
		return monday.Format("2006-01-02") + " wk"
	default: // month
		return local.Format("2006-01")
	}
}

func statsPasses(o StatsOptions, en *costEntry) bool {
	if o.kind != "" && !strings.EqualFold(strings.TrimSpace(en.Kind), o.kind) {
		return false
	}
	if o.model != "" && !strings.EqualFold(strings.TrimSpace(en.Model), o.model) {
		return false
	}
	if o.outcome != "" && !strings.EqualFold(strings.TrimSpace(en.Outcome), o.outcome) {
		return false
	}
	if o.issue != "" && statsIssueLabel(*en) != o.issue {
		return false
	}
	return true
}

func statsCollect(e *Env, o StatsOptions, explicit bool) (*statsData, error) {
	d := &statsData{p: e.HUD, opts: o, sources: StatsSources(e, explicit)}
	// #1176: one rate-table read per collect, beside the costs.jsonl it
	// estimates (QUEUE_PRICING_FILE overrides the path)
	d.price = loadPricing()
	d.cost = newStatsCost()
	if o.issue == "" {
		d.trendInit()
	}
	for _, src := range d.sources {
		entries, read, skipped, err := statsParse(src.Path, slugToRepo(src.Dir))
		if err != nil {
			return nil, DieError{Msg: fmt.Sprintf("stats: %s: %v", src.Path, err)}
		}
		d.read += read
		d.skipped += skipped
		statsCountClasses(d, src)
		for i := range entries {
			t, dated := statsTime(entries[i].Time)
			if !dated {
				d.undated++
				continue
			}
			if d.logStart.IsZero() || t.Before(d.logStart) {
				d.logStart = t
			}
			if !statsPasses(o, &entries[i]) {
				continue
			}
			// the trend's own span is wider than --since by default,
			// so bucket before the window drop
			if !t.After(o.until) {
				d.trendKeep(&entries[i], t)
			}
			if t.Before(o.since) || t.After(o.until) {
				continue
			}
			d.keep(&entries[i], t)
		}
	}
	if o.issue == "" {
		if statsIsTemporal(o.group) {
			sort.Slice(d.groups, func(i, j int) bool {
				if !d.groups[i].sortBy.Equal(d.groups[j].sortBy) {
					return d.groups[i].sortBy.Before(d.groups[j].sortBy)
				}
				return d.groups[i].key < d.groups[j].key
			})
		} else {
			sort.Slice(d.groups, func(i, j int) bool {
				return statsKeyLess(d.groups[i].key, d.groups[j].key)
			})
		}
	}
	return d, nil
}

// statsKeyLess orders dimension keys alphabetically with "<unknown>"
// kept last — the unknown bucket reads as an appendix, not a heading.
func statsKeyLess(a, b string) bool {
	if a == "<unknown>" {
		return false
	}
	if b == "<unknown>" {
		return true
	}
	return a < b
}

func (d *statsData) keep(en *costEntry, t time.Time) {
	// #942: a drain sentinel is a wedge marker, not a session — no
	// session/pass/outcome/token accrual and nothing in d.kept (the
	// foot's len(d.kept) stays session-only). It only counts the
	// foot/JSON surface, and only in the grouped view: the --issue
	// view never matches sentinels.
	if strings.EqualFold(strings.TrimSpace(en.Kind), DrainKind) {
		if d.opts.issue == "" {
			if d.lastDrain == nil || t.After(d.lastDrainT) {
				cp := *en
				d.lastDrain = &cp
				d.lastDrainT = t
			}
			d.drainFails++
		}
		return
	}
	key := d.opts.issue
	if key == "" {
		if statsIsTemporal(d.opts.group) {
			key = statsPeriodKey(d.opts.group, t)
		} else {
			key = statsDimKey(d.opts.group, *en)
		}
	}
	g := d.groupFor(key, t)
	g.session++
	d.kept = append(d.kept, *en)
	// #1175: a record reasons only when it says why — blank reason
	// fields ride every pass, and the bucket key is the normalized
	// head so the same failure shape aggregates across sessions.
	if reason := strings.TrimSpace(en.Reason); reason != "" {
		if d.reasons == nil {
			d.reasons = map[string]int{}
		}
		d.reasons[statsReasonHead(reason)]++
	}
	if strings.EqualFold(strings.TrimSpace(en.Kind), "pass") {
		g.pass++
	}
	switch {
	case en.Outcome == "pr":
		g.prs++
	case en.Outcome == "needs-human":
		g.needsH++
	case en.Outcome == "timeout":
		g.timeout++
	case en.Outcome == "done":
		g.done++
	case en.Outcome == "error":
		g.errors++
	}
	if dur, ok := rollupDuration(en); ok {
		g.durs = append(g.durs, dur)
	}
	if en.TokensIn != nil {
		g.tokIn += rollupParseInt(string(*en.TokensIn))
		g.tokInN++
	}
	if en.TokensOut != nil {
		g.tokOut += rollupParseInt(string(*en.TokensOut))
		g.tokOutN++
	}
	if statsHasTokens(en) {
		d.tokAnyN++
	}
	// tokens per PR counts only PR-outcome sessions: the numerator sums
	// their known tokens, the denominator the PR sessions that carry
	// token data — unknown-PR spend never dilutes the mean.
	if en.Outcome == "pr" && statsHasTokens(en) {
		// Either side present counts (statsHasTokens): sum the tokens
		// the record carries — a null half contributes nothing, never
		// a deref.
		if en.TokensIn != nil {
			g.prTok += rollupParseInt(string(*en.TokensIn))
		}
		if en.TokensOut != nil {
			g.prTok += rollupParseInt(string(*en.TokensOut))
		}
		g.prTokN++
	}
	// #1176: the estimate lens rides the same keep — totals over the
	// priced tokens, unpriced count, and the per-issue stamps for the
	// success/clean proxies. Read-only, like everything here.
	d.costKeep(en, t)
}

// ---- #1175 distributions: counts by reason, and by autopsy class ----

// statsCountClasses folds one source's unproductive tally into the
// class distribution: every retained pass's class, windowed by the
// pass stamp so --since/--until hold here too. The reader is the
// production one — fail-open to an empty tally — so a repo without a
// state file contributes nothing instead of an error.
func statsCountClasses(d *statsData, src StatsSource) {
	st := ReadUnproductive(&Env{UnproductiveStateFile: src.State})
	for _, rec := range st {
		for _, p := range rec.Passes {
			class := strings.TrimSpace(p.Class)
			if class == "" {
				continue
			}
			t, ok := ClaimedAtFromStamp(p.Stamp)
			if !ok || t.Before(d.opts.since) || t.After(d.opts.until) {
				continue
			}
			if d.classes == nil {
				d.classes = map[string]int{}
			}
			d.classes[class]++
		}
	}
}

// statsReasonHead normalizes a record reason into its bucket key:
// exact reasons embed log paths, exit codes and timeouts (one bucket
// per session — not a distribution). The head is the text before the
// first " — " or ": " separator (AutopsyReasonClause and the why
// tails both ride those), digit runs squash to N, and the key is
// capped at 96 runes so a long tail still bounds its row.
func statsReasonHead(reason string) string {
	s := strings.TrimSpace(reason)
	if i := strings.Index(s, " — "); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, ": "); i >= 0 {
		s = s[:i]
	}
	s = statsDigitsRe.ReplaceAllString(s, "N")
	if r := []rune(s); len(r) > 96 {
		s = string(r[:96]) + "…"
	}
	return s
}

// statsDigitsRe drives the N-squashing of statsReasonHead.
var statsDigitsRe = regexp.MustCompile(`[0-9]+`)

// statsDistKeys orders a distribution count-descending, ties
// alphabetical (statsKeyLess) — text rows and JSON rows rank alike.
func statsDistKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return statsKeyLess(keys[i], keys[j])
	})
	return keys
}

// statsDistSection renders one distribution: a header line naming the
// record set it tallies, then count-descending rows with each key's
// share of the section total (ties alphabetical by statsKeyLess). The
// padded key column caps at 44 — a longer head still prints whole (no
// truncation), and the width counts bytes, so rune-heavy keys can sit
// slightly off-grid.
func statsDistSection(b *strings.Builder, label string, m map[string]int, sub string) {
	if len(m) == 0 {
		return
	}
	total := statsDistTotal(m)
	fmt.Fprintf(b, "\n%s · %s\n", label, sub)
	w := 0
	for k := range m {
		if n := len(k); n > w {
			w = n
		}
	}
	if w > 44 {
		w = 44
	}
	for _, k := range statsDistKeys(m) {
		fmt.Fprintf(b, "  %-*s  %5d  %4.0f%%\n", w, k, m[k], 100*float64(m[k])/float64(total))
	}
}

// statsDistributionsText appends the #1175 breakdowns after the group
// table: counts by reason over the window's kept records and counts by
// drain autopsy class over the paired tallies' passes. Either section
// stays silent on an empty tally, so the quiet empty-window paths
// print exactly as before.
func statsDistributionsText(b *strings.Builder, d *statsData) {
	if len(d.reasons) == 0 && len(d.classes) == 0 {
		return
	}
	statsDistSection(b, "reason", d.reasons,
		fmt.Sprintf("%d of %d session(s) say why", statsDistTotal(d.reasons), len(d.kept)))
	statsDistSection(b, "autopsy class", d.classes,
		fmt.Sprintf("%d pass(es) classified", statsDistTotal(d.classes)))
}

// ---- #1176 the JSON twins' estimate object ----

// statsJSONCost is the estimate object both JSON twins carry: where
// the rates came from, the means, the success/clean view and the
// per-model rows. A nil pointer (omitted) keeps a document
// byte-compatible with the pre-#1176 shape until a rate is actually
// in play — no rate configured, no cost object, matching the text
// section's silence.
type statsJSONCost struct {
	Source           string               `json:"pricing_source"`
	Currency         string               `json:"currency"`
	Total            float64              `json:"total"`
	PerSession       *float64             `json:"per_session"`
	PerIssue         *float64             `json:"per_issue"`
	PricedSessions   int                  `json:"priced_sessions"`
	UnpricedSessions int                  `json:"unpriced_sessions"`
	Sessions         int                  `json:"sessions"`
	PRs              int                  `json:"prs"`
	SuccessRate      *float64             `json:"success_rate"`
	CleanPRIssues    int                  `json:"clean_pr_issues"`
	PRIssues         int                  `json:"pr_issues"`
	IssuesPriced     int                  `json:"issues_priced"`
	ByModel          []statsJSONCostModel `json:"by_model"`
	Warnings         []string             `json:"warnings,omitempty"`
}

// statsJSONCostModel is one model's priced spend row.
type statsJSONCostModel struct {
	Model     string  `json:"model"`
	Total     float64 `json:"total"`
	Sessions  int     `json:"sessions"`
	TokensIn  int64   `json:"tokens_in"`
	TokensOut int64   `json:"tokens_out"`
}

// statsCostJSON builds the shared estimate object for both twins —
// in the --issue view d.cost is already the issue's scoped tally, so
// one builder serves both documents.
func statsCostJSON(d *statsData) *statsJSONCost {
	c, p := d.cost, d.price
	if c == nil || p == nil {
		return nil
	}
	if c.pricedN == 0 && len(p.Warnings) == 0 {
		return nil
	}
	out := &statsJSONCost{
		Source:           p.costSourceLabel(),
		Currency:         p.Currency,
		Total:            c.usd,
		PricedSessions:   c.pricedN,
		UnpricedSessions: c.unpricedN,
		Sessions:         c.sessions,
		PRs:              c.prs,
		SuccessRate:      statsRateF64(c.prs, c.sessions),
		ByModel:          []statsJSONCostModel{},
		Warnings:         append([]string{}, p.Warnings...),
	}
	if c.pricedN > 0 {
		ps := c.usd / float64(c.pricedN)
		out.PerSession = &ps
		if n := c.issuesPriced(); n > 0 {
			pi := c.usd / float64(n)
			out.PerIssue = &pi
			out.IssuesPriced = n
		}
		out.CleanPRIssues, out.PRIssues = c.cleanPRs()
		for _, m := range c.costModelRows() {
			out.ByModel = append(out.ByModel, statsJSONCostModel{
				Model: m.name, Total: m.usd, Sessions: m.n,
				TokensIn: m.tokI, TokensOut: m.tokO,
			})
		}
	}
	return out
}

// statsDistTotal sums a distribution.
func statsDistTotal(m map[string]int) int {
	t := 0
	for _, n := range m {
		t += n
	}
	return t
}

// ---- #1176 the cost lens: rate-table estimates and the success view ----

// statsCostText renders the estimate section after the distributions:
// the priced total over the window's rate table (source included —
// the number carries where it came from), per-session and per-issue
// means, the success rate (PRs / sessions, the issue's definition —
// the table's succ% above is %pr of pass, a different lens) and the
// clean-PR proxy, then the per-model rows ranked by spend. It only
// renders when a rate is actually in play (or the table warned), so
// the section stays exactly as token-only as before until a rate
// file shows up; a table with rates but zero priced sessions stays
// silent too.
func statsCostText(b *strings.Builder, d *statsData) {
	c, p := d.cost, d.price
	if c == nil || p == nil {
		return
	}
	if c.pricedN == 0 && len(p.Warnings) == 0 {
		return
	}
	switch {
	case c.pricedN > 0:
		fmt.Fprintf(b, "\ncost · %s total (%s) · rates from %s\n",
			costMoney(c.usd, p.Currency), p.Currency, p.costSourceLabel())
	default:
		fmt.Fprintf(b, "\ncost · no rates applied · rates from %s\n", p.costSourceLabel())
	}
	for _, w := range p.Warnings {
		fmt.Fprintf(b, "  warning     %s: %s\n", filepath.Base(p.Path), w)
	}
	if c.pricedN > 0 {
		fmt.Fprintf(b, "  $/session   %s  (%d priced of %d session(s))\n",
			costMoney(c.usd/float64(c.pricedN), p.Currency), c.pricedN, c.sessions)
		n := c.issuesPriced()
		perIssue := "n/a"
		if n > 0 {
			perIssue = costMoney(c.usd/float64(n), p.Currency)
		}
		fmt.Fprintf(b, "  $/issue     %s  (%d priced of %s)\n",
			perIssue, n, costIssueCount(len(c.issues)))
	} else if c.unpricedN > 0 {
		fmt.Fprintf(b, "  %d session(s) with tokens priced nothing — no rate for their model\n", c.unpricedN)
	}
	if c.pricedN > 0 {
		clean, prIssues := c.cleanPRs()
		if prIssues > 0 {
			fmt.Fprintf(b, "  success     %s  (%d pr of %d session(s)) · clean %d of %d PR issue(s) (one PR, no later pass)\n",
				statsRateLabel(c.prs, c.sessions), c.prs, c.sessions,
				clean, prIssues)
		}
	}
	statsCostModelRows(b, c, p)
	if c.pricedN > 0 && c.unpricedN > 0 {
		fmt.Fprintf(b, "  <unpriced>  %d session(s) with tokens, no rate in the table\n", c.unpricedN)
	}
}

// statsCostModelRows renders the per-model spend rows: ranked
// USD-descending with ties alphabetical, name column capped like the
// distribution rows.
func statsCostModelRows(b *strings.Builder, c *statsCost, p *pricingTable) {
	rows := c.costModelRows()
	if len(rows) == 0 {
		return
	}
	w := 0
	for _, m := range rows {
		if n := len(m.name); n > w {
			w = n
		}
	}
	if w > 44 {
		w = 44
	}
	for _, m := range rows {
		fmt.Fprintf(b, "  %-*s  %s  %d sess  %s/%s tok\n",
			w, m.name, costMoney(m.usd, p.Currency), m.n,
			rollupTok(m.tokI), rollupTok(m.tokO))
	}
}

// statsRateLabel renders a whole-percentage share, blank on an
// unknown denominator.
func statsRateLabel(num, den int) string {
	if den <= 0 {
		return "n/a"
	}
	return fmt.Sprintf("%d%%", 100*num/den)
}

// costIssueCount renders an issue tally with its unit.
func costIssueCount(n int) string {
	return fmt.Sprintf("%d issue(s)", n)
}

// statsIssueCostLine is the --issue view's estimate line: the issue's
// own priced spend (d.cost holds only the issue's records there),
// with the clean flag when the issue produced a PR. It stays silent
// unless something priced — the issue text never invents a dollar.
func statsIssueCostLine(d *statsData) string {
	c := d.cost
	if c == nil || c.pricedN == 0 {
		return ""
	}
	txt := fmt.Sprintf("%s of %d priced of %d session(s)",
		costMoney(c.usd, d.price.Currency), c.pricedN, c.sessions)
	clean, prIssues := c.cleanPRs()
	if prIssues > 0 {
		state := "no"
		if clean == prIssues {
			state = "yes"
		}
		txt += fmt.Sprintf(" · clean pr %s (%d PR issue(s))", state, prIssues)
	}
	return txt
}

// trendInit pre-creates the week cells ending at until's Monday,
// oldest first: the first statsTrendBase cells are the Δ baseline, the
// last statsTrendCells are the curve.
func (d *statsData) trendInit() {
	anchor := d.opts.until.Local()
	anchor = anchor.AddDate(0, 0, -(int(anchor.Weekday())+6)%7)
	d.trendAnchor = anchor
	n := len(d.trend)
	for i := range d.trend {
		d.trend[i].monday = anchor.AddDate(0, 0, -7*(n-1-i))
	}
}

// trendKeep adds one entry to its week cell — Mondays step a fixed 7
// days from until's anchor, and a DST-shifted week is rounded back onto
// its cell (the drift is at most an hour against 168); entries outside
// the span fall through.
func (d *statsData) trendKeep(en *costEntry, t time.Time) {
	if d.trendAnchor.IsZero() {
		return
	}
	// #942: sentinels carry no session shape — a wedge week adds
	// nothing to the curve.
	if strings.EqualFold(strings.TrimSpace(en.Kind), DrainKind) {
		return
	}
	monday := t.Local()
	monday = monday.AddDate(0, 0, -(int(monday.Weekday())+6)%7)
	off := int(math.Round(monday.Sub(d.trendAnchor).Hours() / 168))
	idx := len(d.trend) - 1 + off
	if idx < 0 || idx >= len(d.trend) || off > 0 {
		return
	}
	c := &d.trend[idx]
	c.sessn++
	if strings.EqualFold(strings.TrimSpace(en.Kind), "pass") {
		c.pass++
	}
	if en.Outcome == "pr" {
		c.prs++
	}
	if en.TokensIn != nil {
		c.tok += rollupParseInt(string(*en.TokensIn))
	}
	if en.TokensOut != nil {
		c.tok += rollupParseInt(string(*en.TokensOut))
	}
	if statsHasTokens(en) {
		c.tokN++
	}
}

func (d *statsData) groupFor(key string, t time.Time) *statsAgg {
	for _, g := range d.groups {
		if g.key == key {
			return g
		}
	}
	g := &statsAgg{key: key, sortBy: t}
	d.groups = append(d.groups, g)
	return g
}

func runStats(e *Env, o StatsOptions, explicit bool) (string, error) {
	d, err := statsCollect(e, o, explicit)
	if err != nil {
		return "", err
	}
	if o.jsonOut {
		// JSON branches before the empty-path gates: --json must always
		// emit a JSON document (missing log and empty window included)
		// so `stats --json | jq` never meets prose.
		if o.issue != "" {
			return statsIssueJSON(d)
		}
		return statsGroupsJSON(d)
	}
	// The running-jobs section (#811) rides every aggregate text path —
	// a still-running job contributes nothing to costs.jsonl, so the
	// live list stays visible even on the quiet and no-window paths.
	// --json stays a pure aggregate document, and the --issue view
	// already carries its own live frame.
	var running string
	if o.issue == "" {
		running = statsRunningSection(d, e)
	}
	if d.read == 0 {
		return statsQuietMsg(e, d, explicit) + running, nil
	}
	if len(d.groups) == 0 {
		return statsNoWindowMsg(d) + running, nil
	}
	if o.issue != "" {
		return statsIssueText(d), nil
	}
	return statsGroupsText(d) + running, nil
}

// statsQuietMsg covers the missing-log and empty-log cases quietly: no
// table, no charts, one line with the window so the absence is dated.
func statsQuietMsg(e *Env, d *statsData, explicit bool) string {
	window := fmt.Sprintf("%s → %s",
		d.opts.since.Local().Format("2006-01-02"), d.opts.until.Local().Format("2006-01-02"))
	exists := false
	for _, src := range d.sources {
		if _, err := os.Stat(src.Path); err == nil {
			exists = true
			break
		}
	}
	if exists {
		// An existing file with no usable lines is an empty log, not a
		// missing one.
		return fmt.Sprintf("stats: no cost entries in %s in %s (0 line(s) read)\n",
			window, statsSourcesLabel(d))
	}
	if f := config.PathMaybeHome(os.Getenv("QUEUE_COST_FILE"), ""); f != "" {
		return fmt.Sprintf("stats: no cost log at %s (window %s)\n", f, window)
	}
	if explicit {
		return fmt.Sprintf("stats: no cost log at %s (window %s)\n",
			rollupCostPath(e), window)
	}
	return fmt.Sprintf("stats: no cost log under %s (window %s)\n", config.StateQueueBase(), window)
}

// statsNoWindowMsg covers a log that read fine but kept nothing in the
// window — rollup's "no cost entries" line, with the skip counts so a
// fully-malformed or fully-undated log explains itself.
func statsNoWindowMsg(d *statsData) string {
	what := ""
	if d.opts.issue != "" {
		what = " for " + d.opts.issue
	}
	msg := fmt.Sprintf("stats: no cost entries%s in %s → %s (%d line(s) read",
		what,
		d.opts.since.Local().Format("2006-01-02"), d.opts.until.Local().Format("2006-01-02"),
		d.read)
	if d.skipped > 0 {
		msg += fmt.Sprintf(", %d malformed skipped", d.skipped)
	}
	if d.undated > 0 {
		msg += fmt.Sprintf(", %d undated skipped", d.undated)
	}
	msg += ")"
	// #942: a wedge-only log keeps groups empty — the sentinel note
	// alone carries the failed pass on this path.
	if note := statsDrainNote(d); note != "" {
		msg += "\n" + note
	}
	return msg + "\n"
}

// ---- text rendering -------------------------------------------------

func statsGroupsText(d *statsData) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "factory stats · %s → %s · by %s\n",
		d.opts.since.Local().Format("2006-01-02"), d.opts.until.Local().Format("2006-01-02"),
		d.opts.group)
	statsGroupTable(b, d)
	statsDistributionsText(b, d)
	statsIdentitiesText(b, d) // #1198: run identity, visible not guessable
	statsCostText(b, d)
	if statsIsTemporal(d.opts.group) {
		statsCharts(b, d)
	}
	statsTrendText(b, d)
	statsFoot(b, d)
	return b.String()
}

func statsGroupTable(b *strings.Builder, d *statsData) {
	w := len(d.opts.group)
	for _, g := range d.groups {
		if len(g.key) > w {
			w = len(g.key)
		}
	}
	fmt.Fprintf(b, "\n  %-*s  %4s  %4s  %4s  %5s  %5s  %5s  %7s  %7s  %9s  %9s  %9s\n",
		w, d.opts.group,
		"sess", "pass", "pr", "succ%", "nh%", "t/o%", "dur med", "dur p95",
		"tok in", "tok out", "tok/PR")
	for _, g := range d.groups {
		medTxt, p95Txt := "n/a", "n/a"
		if med, ok := StatsMedian(g.durs); ok {
			medTxt = rollupDur(med)
		}
		if p95, ok := statsP95(g.durs); ok {
			p95Txt = rollupDur(p95)
		}
		fmt.Fprintf(b, "  %-*s  %4d  %4d  %4d  %5s  %5s  %5s  %7s  %7s  %9s  %9s  %9s\n",
			w, g.key,
			g.session, g.pass, g.prs,
			statsRateOrNa(g.prs, g.pass),
			statsRateOrNa(g.needsH, g.pass),
			statsRateOrNa(g.timeout, g.session),
			medTxt, p95Txt,
			statsTokCell(g.tokIn, g.tokInN),
			statsTokCell(g.tokOut, g.tokOutN),
			statsTokCell(g.prTok, g.prTokN))
	}
}

// statsTokCell shows an aggregate as value(known-sessions): the paren
// is the coverage, so a total built from partial data says so inline.
func statsTokCell(total int64, knownN int) string {
	if knownN == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%s(%d)", rollupTok(total), knownN)
}

func statsRateOrNa(part, whole int) string {
	if whole == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(part)/float64(whole))
}

// StatsMedian is the plain median — even counts average the two
// middles; statsP95 is nearest-rank. Both report ok=false on empty
// input so callers render n/a / JSON null instead of a fake 0.
func StatsMedian(xs []float64) (float64, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return s[mid], true
	}
	return (s[mid-1] + s[mid]) / 2, true
}

func statsP95(xs []float64) (float64, bool) {
	if len(xs) == 0 {
		return 0, false
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)
	idx := int(math.Ceil(0.95 * float64(len(s))))
	if idx < 1 {
		idx = 1
	}
	if idx > len(s) {
		idx = len(s)
	}
	return s[idx-1], true
}

// statsBar renders one value as a run of block glyphs whose length
// scales with v relative to the period maximum; a bare middle dot when
// the period carries nothing — zero is a real reading, not silence.
func statsBar(v, max float64, zeroGlyph bool) string {
	if v <= 0 || max <= 0 {
		if zeroGlyph {
			return "·"
		}
		return ""
	}
	n := int(math.Ceil(v / max * float64(statsChartSteps)))
	if n < 1 {
		n = 1
	}
	if n > statsChartSteps {
		n = statsChartSteps
	}
	return strings.Repeat(string(statsRampRunes[statsChartSteps-1]), n)
}

// statsBarStride steps the wave ramp for the stats chart rows: the ramp
// is gradient-ordered, so a plain wrap leaves near-identical golds on
// adjacent periods; taking the ramp in steps of 3 alternates light and
// dark roles on neighbors (220·173·240·178·124·214·137 in the default
// palette) and visits all seven roles before repeating.
const statsBarStride = 3

// statsPaintWave colors one chart glyph — bar or spark — with the
// palette's wave roles: a period takes the ramp statsBarStride apart
// (the ramp is gradient-ordered, so a plain wrap leaves near-identical
// golds on adjacent periods), and each chart row steps a stride
// further, so the three bars stacked in one period — sessions, tokens,
// success — never share a role; both axes still cycle all seven roles
// (gcd(3,7)=1); the zero palette (piped, NO_COLOR) writes the plain
// glyph so bytes stay identical.
func statsPaintWave(p theme.Palette, i, row int, s string) string {
	if p.Reset == "" {
		return s
	}
	return p.Wave[((i+row)*statsBarStride)%len(p.Wave)] + s + p.Reset
}

// statsSpark maps pr/pass onto the ramp: a period with no pass sessions
// is not a zero — it is unknown, drawn as a bare dot; a pass with no pr
// is a real zero, drawn with the ramp's bottom glyph.
func statsSpark(prs, pass int) string {
	if pass == 0 {
		return "·"
	}
	if prs <= 0 {
		return string(statsRampRunes[0])
	}
	return statsBar(float64(prs)/float64(pass)*100, 100, true)
}

// statsCharts draws the temporal charts: two bar rows (sessions and
// known tokens) and one success-rate sparkline, one glyph per period,
// oldest first. Only time groupings get charts.
func statsCharts(b *strings.Builder, d *statsData) {
	maxSess, maxTok := 0, int64(0)
	for _, g := range d.groups {
		if g.session > maxSess {
			maxSess = g.session
		}
		if tok := g.tokIn + g.tokOut; tok > maxTok {
			maxTok = tok
		}
	}
	sessG := make([]string, 0, len(d.groups))
	tokG := make([]string, 0, len(d.groups))
	succG := make([]string, 0, len(d.groups))
	for i, g := range d.groups {
		sessG = append(sessG, statsPaintWave(d.p, i, 0, statsBar(float64(g.session), float64(maxSess), true)))
		tokG = append(tokG, statsPaintWave(d.p, i, 1, statsBar(float64(g.tokIn+g.tokOut), float64(maxTok), true)))
		succG = append(succG, statsPaintWave(d.p, i, 2, statsSpark(g.prs, g.pass)))
	}
	fmt.Fprintf(b, "\nsessions  %s  (peak %d)\n", strings.Join(sessG, ""), maxSess)
	fmt.Fprintf(b, "tokens    %s\n", strings.Join(tokG, ""))
	fmt.Fprintf(b, "success   %s  (%%pr of pass)\n", strings.Join(succG, ""))
}

// statsCurveGlyph draws one week as a positional ramp glyph (▁..█)
// scaled against its row's trend peak — unlike statsBar, which repeats
// the tallest glyph. A measured zero keeps the ramp's bottom glyph (a
// real reading, not silence); an unmeasured week is the bare dot.
func statsCurveGlyph(v, max float64, known bool) string {
	if !known {
		return "·"
	}
	if max <= 0 {
		return string(statsRampRunes[0])
	}
	n := int(math.Ceil(v / max * float64(len(statsRampRunes)-1)))
	if n > len(statsRampRunes)-1 {
		n = len(statsRampRunes) - 1
	}
	return string(statsRampRunes[n])
}

// trendCellKnown reports whether a trend week overlaps the measured
// span [logStart, until]: weeks before the log started or after until
// are unmeasured, not empty — they render as unknown dots.
func (d *statsData) trendCellKnown(i int) bool {
	if d.logStart.IsZero() {
		return false
	}
	c := d.trend[i]
	return c.monday.Before(d.opts.until) && c.monday.AddDate(0, 0, 7).After(d.logStart)
}

// trendHalfKnown sweeps one half (baseline or curve) for a measured
// week: a half with no known cell carries no Δ.
func (d *statsData) trendHalfKnown(base bool) bool {
	lo, hi := statsTrendBase, len(d.trend)
	if base {
		lo, hi = 0, statsTrendBase
	}
	for i := lo; i < hi; i++ {
		if d.trendCellKnown(i) {
			return true
		}
	}
	return false
}

// trendSum adds one count over a half of the cells.
func (d *statsData) trendSum(pick func(statsTrendCell) float64, base bool) float64 {
	lo, hi := statsTrendBase, len(d.trend)
	if base {
		lo, hi = 0, statsTrendBase
	}
	s := 0.0
	for i := lo; i < hi; i++ {
		s += pick(d.trend[i])
	}
	return s
}

// trendMax scales one metric against its trend-half peak — the eight
// baseline weeks never stretch the curve.
func (d *statsData) trendMax(pick func(statsTrendCell) float64) float64 {
	max := 0.0
	for i := statsTrendBase; i < len(d.trend); i++ {
		if v := pick(d.trend[i]); v > max {
			max = v
		}
	}
	return max
}

// statsTrendDeltaTxt renders Δ%: the relative change of one metric
// between the two halves — "n/a" when either half was never measured,
// "+new" when the prior weeks were all empty and the curve is not,
// "+0%" when both halves round to no movement.
func statsTrendDeltaTxt(cur, base float64, curKnown, baseKnown bool) string {
	if !curKnown || !baseKnown {
		return "n/a"
	}
	if base <= 0 {
		if cur > 0 {
			return "+new"
		}
		return "+0%"
	}
	p := math.Round((cur - base) / base * 100)
	if p == 0 {
		return "+0%"
	}
	return fmt.Sprintf("%+.0f%%", p)
}

// statsTrendText draws the week curve under the charts: one painted row
// per metric with the Δ% against the eight prior weeks. Unmeasured weeks
// — before the log started or ahead of until — stay bare dots so the
// pre-history is never mistaken for a zero.
func statsTrendText(b *strings.Builder, d *statsData) {
	if d.trendAnchor.IsZero() {
		return
	}
	n := len(d.trend)
	known := make([]bool, n)
	for i := range known {
		known[i] = d.trendCellKnown(i)
	}
	halfKnownT, halfKnownB := d.trendHalfKnown(false), d.trendHalfKnown(true)
	maxSess := d.trendMax(func(c statsTrendCell) float64 { return float64(c.sessn) })
	maxTok := d.trendMax(func(c statsTrendCell) float64 { return float64(c.tok) })
	sessG := make([]string, n)
	tokG := make([]string, n)
	succG := make([]string, n)
	for i, c := range d.trend {
		sessG[i] = statsPaintWave(d.p, i, 0, statsCurveGlyph(float64(c.sessn), maxSess, known[i]))
		tokG[i] = statsPaintWave(d.p, i, 1, statsCurveGlyph(float64(c.tok), maxTok, known[i]))
		g := "·"
		if known[i] {
			g = statsSpark(c.prs, c.pass)
		}
		succG[i] = statsPaintWave(d.p, i, 2, g)
	}
	dSess := statsTrendDeltaTxt(
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.sessn) }, false),
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.sessn) }, true),
		halfKnownT, halfKnownB)
	dTok := statsTrendDeltaTxt(
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.tok) }, false),
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.tok) }, true),
		halfKnownT, halfKnownB)
	dSucc := "n/a"
	tPass := d.trendSum(func(c statsTrendCell) float64 { return float64(c.pass) }, false)
	bPass := d.trendSum(func(c statsTrendCell) float64 { return float64(c.pass) }, true)
	if tPass > 0 && bPass > 0 {
		rateT := 100 / tPass * d.trendSum(func(c statsTrendCell) float64 { return float64(c.prs) }, false)
		rateB := 100 / bPass * d.trendSum(func(c statsTrendCell) float64 { return float64(c.prs) }, true)
		dSucc = statsTrendDeltaTxt(rateT, rateB, true, true)
	}
	fmt.Fprintf(b, "\nlast %d weeks  (Δ vs prior %d weeks)\n", statsTrendCells, statsTrendBase)
	fmt.Fprintf(b, "sessions  %s  (peak %d)  %s\n", strings.Join(sessG, ""), int(maxSess), dSess)
	fmt.Fprintf(b, "tokens    %s  %s\n", strings.Join(tokG, ""), dTok)
	fmt.Fprintf(b, "success   %s  %s\n", strings.Join(succG, ""), dSucc)
}

func statsSourcePaths(d *statsData) []string {
	paths := make([]string, 0, len(d.sources))
	for _, s := range d.sources {
		paths = append(paths, s.Path)
	}
	return paths
}

func statsSourcesLabel(d *statsData) string {
	paths := statsSourcePaths(d)
	if len(paths) == 1 {
		return paths[0]
	}
	if len(paths) > 3 {
		return strings.Join(paths[:3], ", ") + fmt.Sprintf(" +%d more", len(paths)-3)
	}
	return strings.Join(paths, ", ")
}

// statsDrainNote renders the wedge line ("drain failures: N · newest
// <stamp> — <reason>") shared by the foot and the no-window message,
// which is the path a wedge-only log actually reaches: groups stay
// empty when no session ran (#942).
func statsDrainNote(d *statsData) string {
	if d.drainFails == 0 || d.lastDrain == nil {
		return ""
	}
	note := fmt.Sprintf("drain failures: %d · newest %s",
		d.drainFails, d.lastDrainT.Local().Format("2006-01-02 15:04"))
	if d.lastDrain.Reason != "" {
		note += " — " + d.lastDrain.Reason
	}
	return note
}

// statsFoot writes the honesty foot footer: where the data came from,
// how many lines were read and skipped, token coverage, and the
// log-start note when the window reaches back further than the log
// does (#291).
func statsFoot(b *strings.Builder, d *statsData) {
	fmt.Fprintf(b, "\nsources: %s · %d line(s) read", statsSourcesLabel(d), d.read)
	if d.skipped > 0 {
		fmt.Fprintf(b, " · %d malformed skipped", d.skipped)
	}
	if d.undated > 0 {
		fmt.Fprintf(b, " · %d undated skipped", d.undated)
	}
	if len(d.kept) > 0 {
		fmt.Fprintf(b, " · tokens known for %d of %d session(s)", d.tokAnyN, len(d.kept))
	}
	if note := statsDrainNote(d); note != "" {
		fmt.Fprintf(b, " · %s", note)
	}
	if !d.logStart.IsZero() && d.opts.since.Before(d.logStart) {
		fmt.Fprintf(b, "\nlog starts %s — the window reaches earlier",
			d.logStart.Local().Format("2006-01-02"))
	}
	b.WriteString("\n")
}

// ---- per-issue view --------------------------------------------------

// statsOutcomesTxt lists the nonzero outcome counts inline; a group
// with no rendered outcome (all lines blank there) reads "none".
func statsOutcomesTxt(g *statsAgg) string {
	var parts []string
	add := func(n int, label string) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", label, n))
		}
	}
	add(g.prs, "pr")
	add(g.needsH, "needs-human")
	add(g.timeout, "timeout")
	add(g.errors, "error")
	add(g.done, "done")
	if parts == nil {
		return "none"
	}
	return strings.Join(parts, " · ")
}

// statsCostliest orders kept sessions for the per-issue view: known
// tokens first, descending; ties break on duration descending (unknown
// counts as the smallest), then on the newest stamp. Unknown-token
// sessions trail the known ones.
func statsCostliest(d *statsData) []*costEntry {
	rows := make([]*costEntry, len(d.kept))
	for i := range d.kept {
		rows[i] = &d.kept[i]
	}
	sort.SliceStable(rows, func(i, j int) bool {
		ti, ki := rollupTokens(rows[i])
		tj, kj := rollupTokens(rows[j])
		if ki != kj {
			return ki
		}
		if ki && ti != tj {
			return ti > tj
		}
		di, dk := rollupDuration(rows[i])
		dj, dkj := rollupDuration(rows[j])
		if !dk {
			di = -1
		}
		if !dkj {
			dj = -1
		}
		if di != dj {
			return di > dj
		}
		ta, _ := statsTime(rows[i].Time)
		tb, _ := statsTime(rows[j].Time)
		return ta.After(tb)
	})
	if len(rows) > statsTopSessions {
		rows = rows[:statsTopSessions]
	}
	return rows
}

// statsSessionLabel renders one costliest row: repo (multi-source
// scans only), local stamp, outcome, duration and the token pair —
// each honest about what it does not know.
func statsSessionLabel(d *statsData, en *costEntry) string {
	prefix := ""
	if len(d.sources) > 1 {
		if repo := statsRepoTxt(*en); repo != "<unknown>" {
			prefix = repo + " "
		}
	}
	stamp := "?"
	if t, ok := statsTime(en.Time); ok {
		stamp = t.Local().Format("2006-01-02 15:04")
	}
	out := strings.TrimSpace(en.Outcome)
	if out == "" {
		out = "(no outcome)"
	}
	durTxt := "dur n/a"
	if dur, ok := rollupDuration(en); ok {
		durTxt = rollupDur(dur)
	}
	inTxt, outTxt := "n/a", "n/a"
	if en.TokensIn != nil {
		inTxt = rollupTok(rollupParseInt(string(*en.TokensIn)))
	}
	if en.TokensOut != nil {
		outTxt = rollupTok(rollupParseInt(string(*en.TokensOut)))
	}
	label := fmt.Sprintf("%s%s — %s · %s · in %s, out %s",
		prefix, stamp, out, durTxt, inTxt, outTxt)
	// #1198: the run identity rides on the row when the record carries
	// one — the model that was requested, the backend digest when one
	// is on file, and the prompt template's digest. Pre-#1198 records
	// show none of it: the row keeps its old shape.
	idTxt := statsIdentityCell(*en)
	if idTxt != "" {
		label += " · " + idTxt
	}
	return label
}

// ---- #1198 run identity: model + digests visible on the lens ----

// statsJSONIdentity is one distinct run-identity tuple in the window:
// the requested model plus the digests that were on record for it,
// with how often the tuple appeared and when last. A model change, a
// model-digest fill or a prompt-template edit each mint a new tuple,
// so two recorded runs compare by reading the tuples — visible, not
// guessable.
type statsJSONIdentity struct {
	Model        string  `json:"model"`
	ModelDigest  *string `json:"model_digest"`
	PromptDigest *string `json:"prompt_digest"`
	Sessions     int     `json:"sessions"`
	Last         *string `json:"last"`
}

// statsIdentityCell renders one entry's inline identity for the text
// lens: only the pieces the record carries, empty when it carries
// none (pre-#1198 lines keep their old row shape).
func statsIdentityCell(en costEntry) string {
	parts := []string{}
	if m := strings.TrimSpace(en.Model); m != "" {
		parts = append(parts, "model "+m)
	}
	if d := strings.TrimSpace(en.ModelDigest); d != "" {
		parts = append(parts, "mdig "+d)
	}
	if d := strings.TrimSpace(en.PromptDigest); d != "" {
		parts = append(parts, "prompt "+d)
	}
	return strings.Join(parts, " · ")
}

// statsIdentities folds the window's records into distinct identity
// tuples, newest-recorded first so the recent session's tuple leads.
func statsIdentities(d *statsData) []statsJSONIdentity {
	type idKey struct{ model, mdig, prompt string }
	type idRow struct {
		statsJSONIdentity
		last time.Time
		key  idKey
	}
	rows := make([]idRow, 0, 2)
	for i := range d.kept {
		en := d.kept[i]
		k := idKey{
			strings.TrimSpace(en.Model),
			strings.TrimSpace(en.ModelDigest),
			strings.TrimSpace(en.PromptDigest),
		}
		found := -1
		for j := range rows {
			if rows[j].key == k {
				found = j
				break
			}
		}
		if found < 0 {
			rows = append(rows, idRow{
				statsJSONIdentity{
					Model:        k.model,
					ModelDigest:  statsStrPtr(k.mdig),
					PromptDigest: statsStrPtr(k.prompt),
				},
				time.Time{},
				k,
			})
			found = len(rows) - 1
		}
		rows[found].Sessions++
		if t, ok := statsTime(en.Time); ok && t.After(rows[found].last) {
			rows[found].last = t
		}
	}
	out := make([]statsJSONIdentity, 0, len(rows))
	sort.SliceStable(rows, func(i, j int) bool {
		if !rows[i].last.Equal(rows[j].last) {
			return rows[i].last.After(rows[j].last)
		}
		return rows[i].key.model < rows[j].key.model
	})
	for _, r := range rows {
		id := r.statsJSONIdentity
		if !r.last.IsZero() {
			s := r.last.Local().Format(time.RFC3339)
			id.Last = &s
		}
		out = append(out, id)
	}
	return out
}

// statsIdentitiesText renders the window's identity tuples under the
// distributions: one line each, newest first — the at-a-glance answer
// to "did these two runs run the same model on the same prompt?".
func statsIdentitiesText(b *strings.Builder, d *statsData) {
	ids := statsIdentities(d)
	if len(ids) == 0 {
		return
	}
	fmt.Fprintf(b, "\n  run identities (distinct model · digests · prompt over the window; any two runs compare by reading these):\n")
	for _, id := range ids {
		lastTxt := "?"
		if id.Last != nil {
			if t, err := time.Parse(time.RFC3339, *id.Last); err == nil {
				lastTxt = t.Local().Format("2006-01-02 15:04")
			} else {
				lastTxt = *id.Last
			}
		}
		md, pd := "-", "-"
		if id.ModelDigest != nil {
			md = *id.ModelDigest
		}
		if id.PromptDigest != nil {
			pd = *id.PromptDigest
		}
		modelTxt := id.Model
		if modelTxt == "" {
			modelTxt = "(no model)"
		}
		fmt.Fprintf(b, "    · %s · mdig %s · prompt %s · %d session(s) · last %s\n",
			modelTxt, md, pd, id.Sessions, lastTxt)
	}
}

// statsIssueText renders the --issue total: every session kind for the
// issue (pass, conflicts, ci, review) folded into one block, plus the
// costliest sessions. d arrives with exactly one group — the issue's —
// because --by refuses to combine with --issue.
func statsIssueText(d *statsData) string {
	g := d.groups[0]
	b := &strings.Builder{}
	fmt.Fprintf(b, "factory stats · issue %s · %s → %s\n",
		d.opts.issue,
		d.opts.since.Local().Format("2006-01-02"), d.opts.until.Local().Format("2006-01-02"))
	fmt.Fprintf(b, "  sessions    %d\n", g.session)
	fmt.Fprintf(b, "  outcomes    %s\n", statsOutcomesTxt(g))
	fmt.Fprintf(b, "  rates       succ %s (of %d pass) · nh %s (of %d pass) · t/o %s (of %d session(s))\n",
		statsRateOrNa(g.prs, g.pass), g.pass,
		statsRateOrNa(g.needsH, g.pass), g.pass,
		statsRateOrNa(g.timeout, g.session), g.session)
	medTxt, p95Txt := "n/a", "n/a"
	if med, ok := StatsMedian(g.durs); ok {
		medTxt = rollupDur(med)
	}
	if p95, ok := statsP95(g.durs); ok {
		p95Txt = rollupDur(p95)
	}
	fmt.Fprintf(b, "  duration    med %s · p95 %s (of %d with duration)\n", medTxt, p95Txt, len(g.durs))
	fmt.Fprintf(b, "  tokens      in %s · out %s · per PR %s (value(known sessions))\n",
		statsTokCell(g.tokIn, g.tokInN), statsTokCell(g.tokOut, g.tokOutN),
		statsTokCell(g.prTok, g.prTokN))
	if line := statsIssueCostLine(d); line != "" {
		fmt.Fprintf(b, "  cost        %s\n", line)
	}
	if rows := statsCostliest(d); len(rows) > 0 {
		fmt.Fprintf(b, "\n  costliest sessions (tokens known first, top %d):\n", statsTopSessions)
		for _, en := range rows {
			fmt.Fprintf(b, "    · %s\n", statsSessionLabel(d, en))
		}
	}
	statsFoot(b, d)
	return b.String()
}

// ---- per-job view (stats <n>) -----------------------------------------

// StatsJobFrame is one rendered per-job frame. Every cell arrives
// pre-formatted so the live path (the #809 usage reader over the
// session log) and the recorded path (the costs.jsonl terminal
// record) cannot drift apart in output shape — parity is by
// construction here, and stats_test.go renders both paths through the
// same text.
type StatsJobFrame struct {
	state   string // "running", "recorded", or the no-session marker
	tokIn   string // rollupTok cells; n/a when that side is unknown
	tokOut  string
	model   string // n/a when nothing carries a model — never invented
	session string // "running · elapsed 3m" or "passed · dur 14m"
	note    string // empty = no note row
}

const (
	statsJobRunningState  = "running"
	statsJobRecordedState = "recorded"
	StatsJobNoneState     = "no session on record"
)

// StatsJobText renders the per-job frame: plain text, row-for-row the
// same shape on both paths. The no-session case is the header line
// alone — nothing else is known, and n/a rows would fake a session
// that exists.
func StatsJobText(label string, f StatsJobFrame) string {
	b := &strings.Builder{}
	fmt.Fprintf(b, "factory stats · job %s · %s\n", label, f.state)
	if f.state == StatsJobNoneState {
		return b.String()
	}
	fmt.Fprintf(b, "  tokens      in %s · out %s\n", f.tokIn, f.tokOut)
	if f.model == "" {
		fmt.Fprintf(b, "  model       n/a\n")
	} else {
		fmt.Fprintf(b, "  model       %s\n", f.model)
	}
	fmt.Fprintf(b, "  session     %s\n", f.session)
	if f.note != "" {
		fmt.Fprintf(b, "  note        %s\n", f.note)
	}
	return b.String()
}

// statsJobUsageCell rolls one usage pointer into its display cell:
// nil means that side (reader or record) carried no usable number —
// unknown, never zero.
func statsJobUsageCell(p *int64) string {
	if p == nil {
		return "n/a"
	}
	return rollupTok(*p)
}

// statsJobModel infers the model cell for a running session from the
// job's own records — the newest non-empty Model on file, the "run
// state carries it" side. No record names one, the cell is empty.
func statsJobModel(recs []costRecord) string {
	if m, ok := modelFromRecords(recs); ok {
		return m
	}
	return ""
}

// statsJobRecordedSession formats the recorded frame's session row:
// the record's outcome and its reason — `passed · dur 14m`,
// `failed — exit 1 · dur 3m` — with a zero duration reading n/a: a
// record that never measured the run says so.
func statsJobRecordedSession(rec costRecord) string {
	s := rec.Outcome
	if rec.Reason != "" {
		if s != "" {
			s += " — "
		}
		s += rec.Reason
	}
	durTxt := "dur " + rollupDur(rec.DurationS)
	if rec.DurationS <= 0 {
		durTxt = "dur n/a"
	}
	if s != "" {
		s += " · "
	}
	return s + durTxt
}

// StatsTerminalRecord is latestTerminalRecord's newest-wins and
// start-gate over a records slice the caller already read — the
// issue's records: the newest record whose Time is at-or-after the
// session's start is that session's ending. Records before the start
// are prior-session history; a record with an unreadable stamp counts
// as terminal (conservative, and the final frame shows its outcome or
// its raw fields). A zero start (no session log — nothing to gate on)
// passes every record, which is exactly how a watch started before
// the job runs still catches its ending.
func StatsTerminalRecord(recs []costRecord, start time.Time) (costRecord, bool) {
	found := false
	var best costRecord
	var bestT time.Time
	for _, rec := range recs {
		t, err := time.Parse(time.RFC3339, rec.Time)
		if err != nil {
			t = start
		}
		if t.Before(start) {
			continue
		}
		if !found || t.After(bestT) {
			best, bestT, found = rec, t, true
		}
	}
	return best, found
}

// StatsCostIndex buckets every record the costs sources carry by
// (repo, issue): one pass over the sources feeds both the per-job view
// and the running-jobs list, so the list never re-reads a costs file
// per candidate. Bucket order is per-source, per-line — the same order
// StatsCostRecordsFrom hands back for the model side.
type StatsCostIndex map[string][]costRecord

func statsCostKey(repo, digits string) string {
	return repo + "#" + digits
}

func StatsCostRecordsIndex(srcs []StatsSource) StatsCostIndex {
	idx := StatsCostIndex{}
	for _, src := range srcs {
		raw, err := os.ReadFile(src.Path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			var rec costRecord
			if json.Unmarshal([]byte(line), &rec) != nil || rec.Kind == "" {
				continue
			}
			if rec.Repo == "" {
				rec.Repo = slugToRepo(src.Dir)
			}
			key := statsCostKey(rec.Repo, rec.Issue)
			idx[key] = append(idx[key], rec)
		}
	}
	return idx
}

func (idx StatsCostIndex) Records(repo, digits string) []costRecord {
	return idx[statsCostKey(repo, digits)]
}

// StatsCostRecordsFrom reads every costs.jsonl in srcs and hands back
// the records that name this repo and job: a record's blank repo
// field falls back to the slug its state-root directory encodes (the
// same fallback statsParse applies), malformed and kindless lines are
// skipped exactly as ReadCostRecords skips them, and other issues'
// records never leave this file.
func StatsCostRecordsFrom(srcs []StatsSource, repo, digits string) []costRecord {
	return StatsCostRecordsIndex(srcs).Records(repo, digits)
}

// StatsJobRepo resolves the repo gate for the per-job view — the
// explicit e.Repo wins, else the working checkout's slug. Neither
// resolves and the job column is ambiguous, so the view refuses.
func StatsJobRepo(e *Env) (string, error) {
	if repo := strings.TrimSpace(e.Repo); repo != "" {
		return repo, nil
	}
	slug, ok := config.RepoSlug(e)
	if !ok {
		return "", ArgError("stats", "stats: the job view needs a repo — point it at one with --repo or QUEUE_REPO")
	}
	return slug, nil
}

// StatsJobStart resolves the job's session-start gate and its log:
// the newest session log's name stamp (the live view's stamp rules),
// or zero when no log is on disk — and when a stamp is unreadable —
// leaving nothing to gate on, so every record counts conservatively.
func StatsJobStart(e *Env, digits string) (string, time.Time) {
	path := config.NewestLogInDir(e, digits)
	if path == "" {
		return "", time.Time{}
	}
	stamp := config.LogStamp(path)
	if !StampPattern.MatchString(stamp) {
		return path, time.Time{}
	}
	start, err := time.ParseInLocation("20060102-150405", stamp, StampZone())
	if err != nil {
		return path, time.Time{}
	}
	return path, start
}

// StatsJobRecordedFrame is the finished-job frame: the terminal
// record's own cells. A running reader's accumulated tail is
// reconciled against the record when one is on hand (the watch's
// final frame) — a mismatch names itself in the note row; a one-shot
// render passes no reader and never reconciles.
func StatsJobRecordedFrame(rec costRecord, rd *UsageReader) StatsJobFrame {
	frame := StatsJobFrame{
		state:   statsJobRecordedState,
		tokIn:   statsJobUsageCell(rec.TokensIn),
		tokOut:  statsJobUsageCell(rec.TokensOut),
		model:   rec.Model,
		session: statsJobRecordedSession(rec),
	}
	if rd != nil {
		if r := rd.reconcile(rec); !r.Match {
			frame.note = r.Note
		}
	}
	return frame
}

// StatsJobLiveFrame is the running-session frame: tokens and elapsed
// off the usage reader's latest tail, the model only when the job's
// own records carry one.
func StatsJobLiveFrame(rd *UsageReader, recs []costRecord) StatsJobFrame {
	u := rd.usage()
	elapsedTxt := "n/a"
	if d, ok := rd.elapsed(StatusNow()); ok {
		elapsedTxt = LiveDur(d)
	}
	return StatsJobFrame{
		state:   statsJobRunningState,
		tokIn:   statsJobUsageCell(u.TokensIn),
		tokOut:  statsJobUsageCell(u.TokensOut),
		model:   statsJobModel(recs),
		session: "running · elapsed " + elapsedTxt,
	}
}

// statsJobView renders one job's consumption frame: the session still
// running on top of the usage reader (#809) — live tokens, elapsed
// since the log's start stamp, the model only when the job's records
// carry one — otherwise the recorded view over the terminal record,
// gated to the session log's start so prior-session history never
// reads as a new ending. Tokens are the whole measure: no rate is
// configured anywhere, so there is no cost row on either path
// (unknown is never priced).
func statsJobView(e *Env, digits string, explicit bool) (string, error) {
	repo, err := StatsJobRepo(e)
	if err != nil {
		return "", err
	}
	label := "#" + digits
	path, start := StatsJobStart(e, digits)
	recs := StatsCostRecordsFrom(StatsSources(e, explicit), repo, digits)
	rec, done := StatsTerminalRecord(recs, start)
	if done {
		return StatsJobText(label, StatsJobRecordedFrame(rec, nil)), nil
	}
	// Still unrecorded: live tail, or nothing at all on record.
	if path == "" {
		return StatsJobText(label, StatsJobFrame{state: StatsJobNoneState}), nil
	}
	reader := NewUsageReader(path)
	reader.Refresh()
	return StatsJobText(label, StatsJobLiveFrame(reader, recs)), nil
}

// ---- running jobs (#811) ------------------------------------------------

// statsRunningJob is one still-running session in the aggregate view:
// the per-job live frame (#810) folded into a list row, plus the
// coordinates the scan found it under. Tokens come only off the
// usage reader's (#809) incremental tail — nothing here reparses the
// session log by hand.
type statsRunningJob struct {
	repo    string
	digits  string
	logPath string
	start   time.Time
	frame   StatsJobFrame
}

// StatsSessionLogs lists the pass-session logs in one logs dir, the
// queue's own name shape — review and resume tails never read as
// sessions, the same gate the per-job view keeps.
func StatsSessionLogs(dir string) []string {
	if dir == "" {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "issue-*.log"))
	var out []string
	for _, f := range matches {
		if config.PassLogName.MatchString(filepath.Base(f)) {
			out = append(out, f)
		}
	}
	return out
}

// statsRunningScan walks every source's session-log dir: the newest
// log per (repo, issue) is that job's live candidate, its start gated
// off the name stamp exactly as the per-job view gates. A candidate
// with a terminal record on the costs files has already ended — the
// recorded path of #810 covers it — so the scan drops it. A candidate
// whose log has not been written for longer than the quiet window
// (e.statsQuietSeconds) has too — a dead session is not "running
// now" (#992) — and is dropped before any usage read. The rest,
// ordered repo-then-issue, each with a live frame off a fresh usage
// reader.
func statsRunningScan(srcs []StatsSource, idx StatsCostIndex, quiet time.Duration) []statsRunningJob {
	cands := map[string]statsRunningJob{}
	for _, src := range srcs {
		for _, path := range StatsSessionLogs(src.Logs) {
			n, ok := config.LogIssueNumber(filepath.Base(path))
			if !ok {
				continue
			}
			digits := strconv.Itoa(n)
			job := statsRunningJob{repo: slugToRepo(src.Dir), digits: digits, logPath: path}
			if stamp := config.LogStamp(path); StampPattern.MatchString(stamp) {
				if t, err := time.ParseInLocation("20060102-150405", stamp, StampZone()); err == nil {
					job.start = t
				}
			}
			key := statsCostKey(job.repo, digits)
			if prev, seen := cands[key]; seen && config.LogStamp(path) <= config.LogStamp(prev.logPath) {
				continue // a newer session log already carries this job
			}
			cands[key] = job
		}
	}
	var out []statsRunningJob
	for _, job := range cands {
		recs := idx.Records(job.repo, job.digits)
		if _, done := StatsTerminalRecord(recs, job.start); done {
			continue // the session ended — never read as running
		}
		if statsLogQuiet(job.logPath, quiet) {
			continue // the log stopped moving — a dead session is not running
		}
		reader := NewUsageReader(job.logPath)
		reader.Refresh()
		job.frame = StatsJobLiveFrame(reader, recs)
		out = append(out, job)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].repo != out[j].repo {
			return out[i].repo < out[j].repo
		}
		a, _ := strconv.Atoi(out[i].digits)
		b, _ := strconv.Atoi(out[j].digits)
		return a < b
	})
	return out
}

// statsRunningText folds the live frame back into one line per running
// session — tokens, model, session, in the same order the job view
// prints them — under a count header. The repo is named only when
// several source dirs are in play; unknown cells read n/a; tokens are
// the whole measure, no cost anywhere (no rate is known). Zero running
// jobs render nothing: the silence is the answer, and the recorded
// aggregate stands on its own.
func statsRunningText(jobs []statsRunningJob, multi bool) string {
	if len(jobs) == 0 {
		return ""
	}
	noun := "job"
	if len(jobs) > 1 {
		noun = "jobs"
	}
	b := &strings.Builder{}
	fmt.Fprintf(b, "\n  running now · %d %s\n", len(jobs), noun)
	for _, r := range jobs {
		who := "#" + r.digits
		if multi {
			who = r.repo + "  " + who
		}
		model := r.frame.model
		if model == "" {
			model = "n/a"
		}
		fmt.Fprintf(b, "  %s · in %s · out %s · model %s · %s\n",
			who, r.frame.tokIn, r.frame.tokOut, model, r.frame.session)
	}
	return b.String()
}

// statsRunningSection is the #811 block on the aggregate text paths:
// the live rows under their count header, empty when nothing runs.
// The index re-reads the costs sources — a second pass after
// statsCollect, deliberate: the aggregate holds entries, not records,
// and nothing running means one cheap read of a small log. The quiet
// window rides e so the knob (QUEUE_STATS_QUIET_MINUTES, #992) is one
// wiring away.
func statsRunningSection(d *statsData, e *Env) string {
	jobs := statsRunningScan(d.sources, StatsCostRecordsIndex(d.sources), time.Duration(e.GetStatsQuietSeconds())*time.Second)
	return statsRunningText(jobs, len(d.sources) > 1)
}

// statsLogQuiet reports whether path's last write is older than quiet
// behind the pinned clock — a regular file only; an unreadable,
// missing or directory path is never judged stale (the usage reader
// still gets its say).
func statsLogQuiet(path string, quiet time.Duration) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	return StatusNow().Sub(info.ModTime()) > quiet
}

// ---- JSON ------------------------------------------------------------

type statsJSONWindow struct {
	Since string `json:"since"`
	Until string `json:"until"`
}

// statsJSONTokens shows a token aggregate with its coverage: total is
// null when no session in the bucket carried token data — null means
// unknown, never zero.
type statsJSONTokens struct {
	Total *int64 `json:"total"`
	Known int    `json:"known"`
}

// statsJSONDrain is the newest drain sentinel in the window: null
// until a wedge is on record (#942).
type statsJSONDrain struct {
	Time   string `json:"time"`
	Reason string `json:"reason"`
}

type statsJSONGroup struct {
	Key      string   `json:"key"`
	Sessions int      `json:"sessions"`
	Pass     int      `json:"pass_sessions"`
	PR       int      `json:"pr"`
	Succ     *float64 `json:"success_rate"`
	NH       *float64 `json:"needs_human_rate"`
	TO       *float64 `json:"timeout_rate"`
	Dur      struct {
		Median *float64 `json:"median_s"`
		P95    *float64 `json:"p95_s"`
	} `json:"duration_s"`
	In  statsJSONTokens `json:"tokens_in"`
	Out statsJSONTokens `json:"tokens_out"`
	PRs statsJSONTokens `json:"tokens_per_pr"`
}

// statsJSONReason and statsJSONClass are one #1175 distribution row;
// the arrays carry the count-descending ranking a marshaled map would
// lose, and are empty (not null) when nothing counted.
type statsJSONReason struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

type statsJSONClass struct {
	Class string `json:"class"`
	Count int    `json:"count"`
}

// statsJSONWeek is one trend cell: null marks an unmeasured week —
// unknown, never zero (weeks the log never covered).
type statsJSONWeek struct {
	Week     string          `json:"week"`
	Sessions *int64          `json:"sessions"`
	Tokens   statsJSONTokens `json:"tokens"`
	Passes   *int64          `json:"pass_sessions"`
	PRs      *int64          `json:"pr"`
}

type statsJSONTrend struct {
	Weeks    []statsJSONWeek `json:"weeks"`
	Baseline []statsJSONWeek `json:"baseline"`
	Delta    struct {
		Sessions *float64 `json:"sessions"`
		Tokens   *float64 `json:"tokens"`
		Success  *float64 `json:"success"`
	} `json:"delta"`
}

type statsJSONSession struct {
	Time         string       `json:"time"`
	Repo         *string      `json:"repo"`
	Issue        *string      `json:"issue"`
	Kind         *string      `json:"kind"`
	Model        *string      `json:"model"`
	ModelDigest  *string      `json:"model_digest"`
	PromptDigest *string      `json:"prompt_digest"`
	Outcome      *string      `json:"outcome"`
	TokensIn     *json.Number `json:"tokens_in"`
	TokensOut    *json.Number `json:"tokens_out"`
	DurationS    *float64     `json:"duration_s"`
}

func statsF64(f float64) *float64 { return &f }

func statsI64(n int64) *int64 { return &n }

func statsStrPtr(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func statsJSONTok(total int64, known int) statsJSONTokens {
	t := statsJSONTokens{Known: known}
	if known > 0 {
		t.Total = statsI64(total)
	}
	return t
}

func statsRateF64(part, whole int) *float64 {
	if whole == 0 {
		return nil
	}
	return statsF64(float64(part) / float64(whole))
}

// statsTrendDeltaF64 pairs with statsTrendDeltaTxt in percent units:
// nil when either half is unmeasured or the baseline is empty (the
// text's "+new" case) — a percent is only defined against a non-zero
// prior reading.
func statsTrendDeltaF64(cur, base float64, curKnown, baseKnown bool) *float64 {
	if !curKnown || !baseKnown || base <= 0 {
		return nil
	}
	return statsF64(math.Round((cur-base)/base*1000) / 10)
}

func statsTrendJSON(d *statsData) statsJSONTrend {
	var t statsJSONTrend
	t.Weeks = statsTrendJSONWeeks(d, statsTrendBase, len(d.trend))
	t.Baseline = statsTrendJSONWeeks(d, 0, statsTrendBase)
	t.Delta.Sessions = statsTrendDeltaF64(
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.sessn) }, false),
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.sessn) }, true),
		d.trendHalfKnown(false), d.trendHalfKnown(true))
	t.Delta.Tokens = statsTrendDeltaF64(
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.tok) }, false),
		d.trendSum(func(c statsTrendCell) float64 { return float64(c.tok) }, true),
		d.trendHalfKnown(false), d.trendHalfKnown(true))
	tPass := d.trendSum(func(c statsTrendCell) float64 { return float64(c.pass) }, false)
	bPass := d.trendSum(func(c statsTrendCell) float64 { return float64(c.pass) }, true)
	if tPass > 0 && bPass > 0 {
		rateT := 100 / tPass * d.trendSum(func(c statsTrendCell) float64 { return float64(c.prs) }, false)
		rateB := 100 / bPass * d.trendSum(func(c statsTrendCell) float64 { return float64(c.prs) }, true)
		t.Delta.Success = statsTrendDeltaF64(rateT, rateB, true, true)
	}
	return t
}

// statsTrendJSONWeeks walks one half of the cells oldest first; a cell
// the log never covered keeps its counts null and its token pair
// follows the known-coverage convention.
func statsTrendJSONWeeks(d *statsData, lo, hi int) []statsJSONWeek {
	ws := make([]statsJSONWeek, 0, hi-lo)
	for i := lo; i < hi; i++ {
		c := d.trend[i]
		w := statsJSONWeek{
			Week:   c.monday.Local().Format("2006-01-02"),
			Tokens: statsJSONTok(c.tok, c.tokN),
		}
		if d.trendCellKnown(i) {
			w.Sessions = statsI64(int64(c.sessn))
			w.Passes = statsI64(int64(c.pass))
			w.PRs = statsI64(int64(c.prs))
		}
		ws = append(ws, w)
	}
	return ws
}

func statsJSONDurs(durs []float64) (med, p95 *float64) {
	if m, ok := StatsMedian(durs); ok {
		med = statsF64(m)
	}
	if p, ok := statsP95(durs); ok {
		p95 = statsF64(p)
	}
	return med, p95
}

func statsJSONSessionOf(en *costEntry) statsJSONSession {
	var s statsJSONSession
	s.Time = strings.TrimSpace(en.Time)
	s.Repo = statsStrPtr(strings.TrimSpace(en.Repo))
	if lab := statsIssueLabel(*en); lab != "" {
		s.Issue = &lab
	}
	s.Kind = statsStrPtr(strings.TrimSpace(en.Kind))
	s.Model = statsStrPtr(strings.TrimSpace(en.Model))
	s.ModelDigest = statsStrPtr(strings.TrimSpace(en.ModelDigest))
	s.PromptDigest = statsStrPtr(strings.TrimSpace(en.PromptDigest))
	s.Outcome = statsStrPtr(strings.TrimSpace(en.Outcome))
	s.TokensIn = en.TokensIn
	s.TokensOut = en.TokensOut
	if dur, ok := rollupDuration(en); ok {
		s.DurationS = statsF64(dur)
	}
	return s
}

func statsGroupsJSON(d *statsData) (string, error) {
	doc := struct {
		Window     statsJSONWindow   `json:"window"`
		By         string            `json:"by"`
		Sources    []string          `json:"sources"`
		LinesRead  int               `json:"lines_read"`
		Malformed  int               `json:"malformed_skipped"`
		Undated    int               `json:"undated_skipped"`
		TokKnown   *statsJSONTokens  `json:"tokens_known"`
		DrainFails int               `json:"drain_failures"`
		LastDrain  *statsJSONDrain   `json:"last_drain"`
		LogStart   *string           `json:"log_start"`
		Groups     []statsJSONGroup  `json:"groups"`
		Trend      *statsJSONTrend   `json:"trend"`
		Reasons    []statsJSONReason `json:"reasons"`
		Classes    []statsJSONClass  `json:"classes"`
		// #1198: the window's distinct run identities — comparable, visible
		Identities []statsJSONIdentity `json:"identities"`
		// #1176: omitted until a rate is in play (or the table warned)
		Cost *statsJSONCost `json:"cost,omitempty"`
	}{
		Window: statsJSONWindow{
			Since: d.opts.since.Local().Format(time.RFC3339),
			Until: d.opts.until.Local().Format(time.RFC3339),
		},
		By:        d.opts.group,
		Sources:   statsSourcePaths(d),
		LinesRead: d.read,
		Malformed: d.skipped,
		Undated:   d.undated,
		Groups:    []statsJSONGroup{},  // nil would marshal "null"
		Reasons:   []statsJSONReason{}, // nil would marshal "null"
		Classes:   []statsJSONClass{},  // nil would marshal "null"
	}
	if len(d.kept) > 0 {
		doc.TokKnown = &statsJSONTokens{Total: statsI64(int64(len(d.kept))), Known: d.tokAnyN}
	}
	doc.DrainFails = d.drainFails
	if d.lastDrain != nil {
		doc.LastDrain = &statsJSONDrain{
			Time:   d.lastDrainT.Local().Format(time.RFC3339),
			Reason: d.lastDrain.Reason,
		}
	}
	if !d.logStart.IsZero() {
		s := d.logStart.Local().Format(time.RFC3339)
		doc.LogStart = &s
	}
	if !d.trendAnchor.IsZero() {
		t := statsTrendJSON(d)
		doc.Trend = &t
	}
	for _, g := range d.groups {
		var gr statsJSONGroup
		gr.Key = g.key
		gr.Sessions = g.session
		gr.Pass = g.pass
		gr.PR = g.prs
		gr.Succ = statsRateF64(g.prs, g.pass)
		gr.NH = statsRateF64(g.needsH, g.pass)
		gr.TO = statsRateF64(g.timeout, g.session)
		gr.Dur.Median, gr.Dur.P95 = statsJSONDurs(g.durs)
		gr.In = statsJSONTok(g.tokIn, g.tokInN)
		gr.Out = statsJSONTok(g.tokOut, g.tokOutN)
		gr.PRs = statsJSONTok(g.prTok, g.prTokN)
		doc.Groups = append(doc.Groups, gr)
	}
	// #1175: the distributions ride the group document, ranked
	// count-descending by the same order the text rows use.
	for _, k := range statsDistKeys(d.reasons) {
		doc.Reasons = append(doc.Reasons, statsJSONReason{Reason: k, Count: d.reasons[k]})
	}
	for _, k := range statsDistKeys(d.classes) {
		doc.Classes = append(doc.Classes, statsJSONClass{Class: k, Count: d.classes[k]})
	}
	// #1198: the window's distinct (model, digests, prompt) tuples, newest first.
	doc.Identities = statsIdentities(d)
	doc.Cost = statsCostJSON(d)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out) + "\n", nil
}

func statsIssueJSON(d *statsData) (string, error) {
	// The issue view can be reached with no kept sessions (missing log,
	// empty window): aggregate a zero-value group so the document stays
	// a JSON answer with sessions:0, not a panic.
	g := &statsAgg{}
	if len(d.groups) > 0 {
		g = d.groups[0]
	}
	outcomes := map[string]int{}
	add := func(n int, k string) {
		if n > 0 {
			outcomes[k] = n
		}
	}
	add(g.prs, "pr")
	add(g.needsH, "needs-human")
	add(g.timeout, "timeout")
	add(g.errors, "error")
	add(g.done, "done")
	add(g.session-g.prs-g.needsH-g.timeout-g.errors-g.done, "other")
	med, p95 := statsJSONDurs(g.durs)
	doc := struct {
		Window   statsJSONWindow `json:"window"`
		Issue    string          `json:"issue"`
		Sessions int             `json:"sessions"`
		Pass     int             `json:"pass_sessions"`
		Outcomes map[string]int  `json:"outcomes"`
		Succ     *float64        `json:"success_rate"`
		NH       *float64        `json:"needs_human_rate"`
		TO       *float64        `json:"timeout_rate"`
		Dur      struct {
			Median *float64 `json:"median_s"`
			P95    *float64 `json:"p95_s"`
		} `json:"duration_s"`
		In        statsJSONTokens    `json:"tokens_in"`
		Out       statsJSONTokens    `json:"tokens_out"`
		PRs       statsJSONTokens    `json:"tokens_per_pr"`
		LinesRead int                `json:"lines_read"`
		Malformed int                `json:"malformed_skipped"`
		Undated   int                `json:"undated_skipped"`
		LogStart  *string            `json:"log_start"`
		Costliest []statsJSONSession `json:"costliest_sessions"`
		// #1176: the issue's own priced tally; omitted until a rate is in play
		Cost *statsJSONCost `json:"cost,omitempty"`
	}{
		Window: statsJSONWindow{
			Since: d.opts.since.Local().Format(time.RFC3339),
			Until: d.opts.until.Local().Format(time.RFC3339),
		},
		Issue:     d.opts.issue,
		Sessions:  g.session,
		Pass:      g.pass,
		Outcomes:  outcomes,
		Succ:      statsRateF64(g.prs, g.pass),
		NH:        statsRateF64(g.needsH, g.pass),
		TO:        statsRateF64(g.timeout, g.session),
		In:        statsJSONTok(g.tokIn, g.tokInN),
		Out:       statsJSONTok(g.tokOut, g.tokOutN),
		PRs:       statsJSONTok(g.prTok, g.prTokN),
		LinesRead: d.read,
		Malformed: d.skipped,
		Undated:   d.undated,
		Costliest: []statsJSONSession{}, // nil would marshal "null"
	}
	doc.Dur.Median, doc.Dur.P95 = med, p95
	if !d.logStart.IsZero() {
		s := d.logStart.Local().Format(time.RFC3339)
		doc.LogStart = &s
	}
	for _, en := range statsCostliest(d) {
		doc.Costliest = append(doc.Costliest, statsJSONSessionOf(en))
	}
	doc.Cost = statsCostJSON(d)
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	return string(out) + "\n", nil
}

// DrainKind names the costs.jsonl sentinel recorded for a drain
// failure: a pass that died before its session could run (spawn
// failure) or a pass killed before it reached the normal outcome
// record — the wedge the timer chain reports as success (#942).
const DrainKind = "drain"

// StatsJobNoneFrame is the no-session frame: the job cell carries the
// none marker and every other cell stays empty. Package-internal code
// needs no constructor (the frame builders set fields directly); the
// queue's watch borrows this one because the frame fields stay
// unexported.
func StatsJobNoneFrame() StatsJobFrame {
	return StatsJobFrame{state: StatsJobNoneState}
}
