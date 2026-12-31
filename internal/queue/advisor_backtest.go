package queue

// advisor_backtest.go — the #1243 same-issue advisor comparison
// harness, the contract backtest's (#1035) sibling: it measures the
// three arms — worker-only, worker+advisor, strong-only — per issue out
// of the recorded corpora, without re-running the queue. The corpora
// are the ones the drainer already writes: costs.jsonl session rows
// (pass / review / conflicts / ci) and consult rows (one per advisor
// call, #1176), plus the consult record sidecars
// (`issue-<n>-<stamp>-<trigger>consult.json`, #1240).
//
// The arms measure the same issues on the same evidence:
//
//   - worker-only: the worker's session rows — the worker session
//     path with the advisor priced off.
//   - worker+advisor: the same worker session rows plus the issue's
//     consult ledger — the cost delta is the consult rows, the
//     benefit column is the consult applied/failed split.
//   - strong-only: strong-model session rows from the corpus where the
//     record has any (escalation redemptions, the trial run) — basis
//     "measured"; otherwise a projection of the worker's recorded
//     session path with the tokens re-priced under the strong model —
//     basis "projected". The projection carries the session path's
//     outcomes, wall time and tokens across untouched, so the fixture
//     asserts the same-session-path contract and the render names the
//     per-issue basis.
//
// Missing or malformed evidence is named, never dropped silently: a
// malformed costs.jsonl line names its file:line, an undecodable
// sidecar names its path, consult/cost pairing mismatches name the
// issue, and a record whose model matches no configured arm names the
// model. Each named class is excluded from the arm totals, so the
// note lines are exactly what the totals leave out.
//
// The harness is pure and deterministic: advisorMeasure measures,
// advisorMeasureRender renders the full report (the file body),
// advisorMeasureSummary renders the one-line stdout summary,
// advisorMeasureWrite writes the report atomically (temp beside the
// file, rename in place), and advisorMeasureRun chains the four for
// the trial slice. No new advisor machinery lives here — the arm
// selection is the input struct's Arms field and the trial slice owns
// wiring real config into it.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// advisorArm names the three comparison arms. The canonical order is
// worker → advisor → strong; every report renders arms in that order
// regardless of the input's subset.
const (
	advisorArmWorker  = "worker"
	advisorArmAdvisor = "advisor"
	advisorArmStrong  = "strong"
)

// advisorArmNames is the canonical arm order.
var advisorArmNames = []string{advisorArmWorker, advisorArmAdvisor, advisorArmStrong}

// advisorMeasureInput selects the corpus and the arms. WorkerModel and
// StrongModel are canonicalized the way the provenance labels are
// (CanonicalizeProvenanceModel) before cost rows are bucketed. Arms
// holds arm names — an empty slice means all three, an unknown name is
// an error. Pricing is optional: nil means pricingDefaults(), the
// token-only determinism table — never the env-driven loadPricing().
type advisorMeasureInput struct {
	CostFile    string
	LogDir      string
	WorkerModel string
	StrongModel string
	Arms        []string
	Pricing     *pricingTable
}

// advisorArmIssue is one arm's row for one issue. PR and CI are
// ever-reached booleans (a pass row ending "pr", a ci row ending
// "done"); retries counts failure rows by the shared failure rule
// (contractFailureOutcome); human interventions counts the needs-human
// rows; wall, tokens and USD sum the rows — USD only over records
// carrying token data and a rate, both flags set, never hidden; the
// consult columns are the advisor arm's sidecar split; Basis names the
// strong arm's evidence per issue ("" on the other arms).
type advisorArmIssue struct {
	Issue                         string
	PR, CI                        bool
	Retries                       int
	Human                         int
	WallS                         float64
	TokensIn, TokensOut           int64
	USD                           float64
	USDPriced                     bool
	USDPartial                    bool
	Records                       int
	ConsultApplied, ConsultFailed int
	Basis                         string // strong arm only: measured | projected
}

// advisorArmReport is one arm: the per-issue rows sorted by issue plus
// the aggregates the summary line reads.
type advisorArmReport struct {
	Name   string
	Basis  string // strong arm: measured | projected | mixed
	Issues []advisorArmIssue

	// aggregates
	Records, PR, CI, Retries, Human int
	WallS, USD                      float64
	TokensIn, TokensOut             int64
	USDAnyPriced                    bool
	USDPartial                      bool
	ConsultApplied, ConsultFailed   int
	Unpriced                        []string // models with no rate, sorted
}

// advisorMeasureReport is the whole measurement: one row per arm plus
// the named, not-attributed evidence. The counts reconcile the read
// against the arms: the cost lines read are the attributed records
// plus Unmatched (named below), and the file's physical non-blank
// lines are CostRecords plus Malformed (named below too — neither
// class enters any arm total).
type advisorMeasureReport struct {
	Arms           []advisorArmReport
	CostRecords    int    // costs.jsonl records read (decodable, kinded)
	Malformed      int    // malformed / kind-less lines — named, not read
	Unmatched      int    // issue-less or arm-model-less records — named, not attributed
	StrongBasis    string // measured | projected | mixed ("" when the arm is off)
	ConsultApplied int
	ConsultFailed  int
	NoteCount      int // true note tally, the cap undercounts Notes
	Notes          []string
}

// advisorNoteBook accumulates the named evidence, capped so a
// pathological corpus cannot flood the report. Every suppressed name
// is counted and surfaced once at the end, so the naming rule holds at
// counts even where individual names give up.
type advisorNoteBook struct {
	notes []string
	cap   int
	extra int
}

func newAdvisorNoteBook() *advisorNoteBook {
	return &advisorNoteBook{cap: 16}
}

func (n *advisorNoteBook) add(msg string) {
	if n == nil {
		return
	}
	if len(n.notes) < n.cap {
		n.notes = append(n.notes, msg)
		return
	}
	n.extra++
}

// count is the total named-evidence tally: the retained names plus the
// suppressed tail, so a capped report still states the true count.
func (n *advisorNoteBook) count() int {
	if n == nil {
		return 0
	}
	return len(n.notes) + n.extra
}

func (n *advisorNoteBook) list() []string {
	if n == nil {
		return nil
	}
	out := append([]string(nil), n.notes...)
	if n.extra > 0 {
		out = append(out, fmt.Sprintf("… %d more note(s) suppressed — counted, not named", n.extra))
	}
	return out
}

// advisorArmSelect validates the arm subset and returns it in the
// canonical order.
func advisorArmSelect(arms []string) ([]string, error) {
	if len(arms) == 0 {
		return append([]string(nil), advisorArmNames...), nil
	}
	want := make(map[string]bool, len(arms))
	for _, arm := range arms {
		switch arm {
		case advisorArmWorker, advisorArmAdvisor, advisorArmStrong:
			want[arm] = true
		default:
			return nil, fmt.Errorf("unknown advisor-measure arm %q (want worker, advisor, strong)", arm)
		}
	}
	out := make([]string, 0, len(want))
	for _, name := range advisorArmNames {
		if want[name] {
			out = append(out, name)
		}
	}
	return out, nil
}

// advisorReadCosts reads a costs.jsonl named line by line: one
// costEntry per decodable record, one note per malformed or kind-less
// line — the production readers skip and count, the harness names,
// and the returned count is the same skip class so the report's
// totals can reconcile without knowing the note wording. A missing
// cost file is an error: it is the whole corpus and nothing else can
// fill it.
func advisorReadCosts(path string, notes *advisorNoteBook) ([]costEntry, int, error) {
	if path == "" {
		return nil, 0, fmt.Errorf("advisor measurement: no cost file given")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, fmt.Errorf("advisor measurement: read %s: %w", path, err)
	}
	base := filepath.Base(path)
	out := []costEntry{}
	bad := 0
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var ent costEntry
		if json.Unmarshal([]byte(line), &ent) != nil {
			notes.add(fmt.Sprintf("%s:%d: malformed record line — named, not silently dropped", base, i+1))
			bad++
			continue
		}
		if ent.Kind == "" {
			notes.add(fmt.Sprintf("%s:%d: record without a kind — named, not silently dropped", base, i+1))
			bad++
			continue
		}
		out = append(out, ent)
	}
	return out, bad, nil
}

// advisorConsultSidecars reads one issue's consult record ledger the
// way consultIssueRecords does — the `issue-<issue>-*consult*.json`
// glob over the log dir — and splits the outcomes: "applied" counts
// applied, parse-failed and failed count failed, an empty outcome is
// named and counted failed. An undecodable sidecar is named by path
// and still counts toward the pairing, mirroring
// consultIssueRecords' corrupted-record budget behavior.
func advisorConsultSidecars(dir, issue string, notes *advisorNoteBook) (applied, failed, count int) {
	if dir == "" {
		return 0, 0, 0
	}
	hits, err := filepath.Glob(filepath.Join(dir, "issue-"+issue+"-*consult*.json"))
	if err != nil {
		notes.add(fmt.Sprintf("issue #%s: consult sidecar glob failed: %v", issue, err))
		return 0, 0, 0
	}
	for _, hit := range hits {
		count++
		body, err := os.ReadFile(hit)
		if err != nil {
			notes.add(fmt.Sprintf("%s: unreadable consult sidecar — named: %v", filepath.Base(hit), err))
			continue
		}
		var rec consultRecord
		if json.Unmarshal(body, &rec) != nil {
			notes.add(fmt.Sprintf("%s: malformed consult sidecar — named, not silently dropped", filepath.Base(hit)))
			failed++
			continue
		}
		switch rec.Outcome {
		case consultOutcomeApplied:
			applied++
		case "":
			notes.add(fmt.Sprintf("%s: consult sidecar without an outcome — counted failed", filepath.Base(hit)))
			failed++
		default:
			failed++
		}
	}
	return applied, failed, count
}

// advisorMeasure measures the corpus for the input's arms. Everything
// it cannot attribute it names (see the package comment); nothing is
// dropped silently. The report and every rendered byte are
// deterministic: canonical arm order, issue rows sorted by issue
// number, notes in corpus order.
func advisorMeasure(in advisorMeasureInput) (advisorMeasureReport, error) {
	arms, err := advisorArmSelect(in.Arms)
	if err != nil {
		return advisorMeasureReport{}, err
	}
	// The bucketing keys off the canonicalized models; an empty tier
	// would silently absorb every model-less record, so both tiers
	// must be named before the corpus is read at all.
	workerCanon, strongCanon := CanonicalizeProvenanceModel(in.WorkerModel), CanonicalizeProvenanceModel(in.StrongModel)
	if workerCanon == "" || strongCanon == "" {
		return advisorMeasureReport{}, fmt.Errorf("advisor measure: no models to bucket by (worker %q, strong %q) — both tiers must be named",
			in.WorkerModel, in.StrongModel)
	}
	notes := newAdvisorNoteBook()
	entries, lineBad, err := advisorReadCosts(in.CostFile, notes)
	if err != nil {
		return advisorMeasureReport{}, err
	}

	// Bucket by arm: kind=consult rows are the advisor ledger
	// (#1176); every other record buckets by its canonicalized model;
	// a record matching no configured arm is named with its model.
	workerRows := map[string][]costEntry{}
	consultRows := map[string][]costEntry{}
	strongRows := map[string][]costEntry{}
	unmatched := 0
	for _, ent := range entries {
		issue := strings.TrimSpace(costIssueText(ent.Issue))
		if issue == "" {
			unmatched++
			notes.add(fmt.Sprintf("costs.jsonl: record without an issue (kind %s) — counted, not attributed", ent.Kind))
			continue
		}
		if ent.Kind == consultCostKind {
			consultRows[issue] = append(consultRows[issue], ent)
			continue
		}
		switch CanonicalizeProvenanceModel(ent.Model) {
		case workerCanon:
			workerRows[issue] = append(workerRows[issue], ent)
		case strongCanon:
			strongRows[issue] = append(strongRows[issue], ent)
		default:
			unmatched++
			if ent.Model == "" {
				notes.add(fmt.Sprintf("costs.jsonl issue #%s: record without a model — named, not attributed", issue))
				continue
			}
			notes.add(fmt.Sprintf("costs.jsonl issue #%s: model %q matches no configured arm (worker %q, strong %q) — named, not attributed",
				issue, ent.Model, in.WorkerModel, in.StrongModel))
		}
	}

	// The consult ↔ cost pairing, both directions, plus the sidecar
	// applied/failed split the advisor arm reports.
	sideApplied := map[string]int{}
	sideFailed := map[string]int{}
	consultApplied, consultFailed := 0, 0
	// Deterministic issue order: two issues both carrying pairing
	// notes must render in the same order on every run — the map
	// alone does not promise that.
	pairIssues := make([]string, 0, len(consultRows))
	for issue := range consultRows {
		pairIssues = append(pairIssues, issue)
	}
	sort.Slice(pairIssues, func(i, j int) bool { return contractIssueLess(pairIssues[i], pairIssues[j]) })
	for _, issue := range pairIssues {
		applied, failed, count := advisorConsultSidecars(in.LogDir, issue, notes)
		sideApplied[issue], sideFailed[issue] = applied, failed
		switch {
		case count == 0:
			notes.add(fmt.Sprintf("issue #%s: %d consult cost row(s) without a sidecar — pairing gap named", issue, len(consultRows[issue])))
		case count > len(consultRows[issue]):
			notes.add(fmt.Sprintf("issue #%s: %d consult sidecar(s) without a consult cost row — pairing gap named", issue, count-len(consultRows[issue])))
		case len(consultRows[issue]) > count:
			notes.add(fmt.Sprintf("issue #%s: %d consult cost row(s) without a sidecar — pairing gap named", issue, len(consultRows[issue])-count))
		}
		consultApplied, consultFailed = consultApplied+applied, consultFailed+failed
	}

	pricing := in.Pricing
	if pricing == nil {
		pricing = pricingDefaults()
	}

	sortedIssues := func(sets ...map[string][]costEntry) []string {
		merged := map[string]bool{}
		for _, set := range sets {
			for issue := range set {
				merged[issue] = true
			}
		}
		issues := make([]string, 0, len(merged))
		for issue := range merged {
			issues = append(issues, issue)
		}
		sort.Slice(issues, func(i, j int) bool { return contractIssueLess(issues[i], issues[j]) })
		return issues
	}

	var rep advisorMeasureReport
	rep.CostRecords = len(entries)
	rep.Malformed, rep.Unmatched = lineBad, unmatched
	rep.ConsultApplied, rep.ConsultFailed = consultApplied, consultFailed

	sawStrong := len(strongRows) > 0
	armUnpriced := func(names map[string]bool) []string {
		out := make([]string, 0, len(names))
		for name := range names {
			out = append(out, name)
		}
		sort.Strings(out)
		return out
	}

	for _, arm := range arms {
		switch arm {
		case advisorArmWorker, advisorArmAdvisor:
			// The worker arm reads the worker's recorded session
			// rows; the advisor arm reads the same rows plus the
			// issue's consult rows (cost delta) and names the
			// sidecar split (benefit column).
			unpriced := map[string]bool{}
			row := advisorArmReport{Name: arm}
			issues := sortedIssues(workerRows)
			if arm == advisorArmAdvisor {
				issues = sortedIssues(workerRows, consultRows)
			}
			for _, issue := range issues {
				ents := append([]costEntry(nil), workerRows[issue]...)
				if arm == advisorArmAdvisor {
					ents = append(ents, consultRows[issue]...)
				}
				if len(ents) == 0 {
					continue
				}
				iss := advisorFold(ents, pricing, "", unpriced)
				iss.Issue, iss.Records = issue, len(ents)
				if arm == advisorArmAdvisor {
					iss.ConsultApplied, iss.ConsultFailed = sideApplied[issue], sideFailed[issue]
				}
				row.Issues = append(row.Issues, iss)
			}
			row.Unpriced = armUnpriced(unpriced)
			rep.Arms = append(rep.Arms, row)

		case advisorArmStrong:
			// Measured where strong-model records exist; projected
			// elsewhere off the worker's recorded session path with
			// the tokens re-priced under the strong model. The
			// projection keeps the session path's outcomes, wall
			// time and tokens — the same-session-path contract the
			// fixture asserts.
			unpriced := map[string]bool{}
			row := advisorArmReport{Name: arm}
			var nMeasured, nProjected int
			for _, issue := range sortedIssues(workerRows, strongRows) {
				var iss advisorArmIssue
				if n := strongRows[issue]; len(n) > 0 {
					iss = advisorFold(n, pricing, "", unpriced)
					iss.Basis, iss.Records = "measured", len(n)
					nMeasured++
				} else {
					workerPath := workerRows[issue]
					iss = advisorFold(workerPath, pricing, in.StrongModel, unpriced)
					iss.Basis, iss.Records = "projected", len(workerPath)
					nProjected++
				}
				iss.Issue = issue
				row.Issues = append(row.Issues, iss)
			}
			row.Unpriced = armUnpriced(unpriced)
			switch {
			case !sawStrong:
				row.Basis = "projected"
			case nMeasured > 0 && nProjected > 0:
				row.Basis = "mixed"
			case nMeasured > 0:
				row.Basis = "measured"
			default:
				row.Basis = "projected"
			}
			rep.StrongBasis = row.Basis
			if nProjected > 0 {
				notes.add(fmt.Sprintf("strong arm: %d issue(s) projected — no strong-model record on file, the worker session path replayed under the strong model", nProjected))
			}
			rep.Arms = append(rep.Arms, row)
		}
	}
	for i := range rep.Arms {
		advisorAggregate(&rep.Arms[i])
	}
	rep.NoteCount = notes.count()
	rep.Notes = notes.list()
	return rep, nil
}

// advisorAggregate folds an arm's issue rows into its aggregates,
// after assembly (USD carries only priced rows through, mirroring the
// per-issue flags).
func advisorAggregate(row *advisorArmReport) {
	for _, iss := range row.Issues {
		row.Records += iss.Records
		if iss.PR {
			row.PR++
		}
		if iss.CI {
			row.CI++
		}
		row.Retries += iss.Retries
		row.Human += iss.Human
		row.WallS += iss.WallS
		row.TokensIn += iss.TokensIn
		row.TokensOut += iss.TokensOut
		if iss.USDPriced {
			row.USD += iss.USD
			row.USDAnyPriced = true
		}
		if iss.USDPartial {
			row.USDPartial = true
		}
		row.ConsultApplied += iss.ConsultApplied
		row.ConsultFailed += iss.ConsultFailed
	}
}

// advisorFold folds one issue's records into its arm row. The
// success/need metrics read only session rows — consult rows never
// count as pass retries — while every row contributes wall time,
// tokens and USD. priceModel is non-empty for the strong projection:
// pricing then rides that model (raw ref, then its canonical form).
// Model names priced under no rate fold into unpriced, so the caller
// can name them instead of rounding them away.
func advisorFold(ents []costEntry, pricing *pricingTable, priceModel string, unpriced map[string]bool) advisorArmIssue {
	var iss advisorArmIssue
	for _, ent := range ents {
		// Success / need columns: session rows only.
		if ent.Kind != consultCostKind {
			if ent.Kind == "pass" && ent.Outcome == "pr" {
				iss.PR = true
			}
			if ent.Kind == "ci" && ent.Outcome == "done" {
				iss.CI = true
			}
			if ent.Outcome == "needs-human" {
				iss.Human++
			}
			if contractFailureOutcome(ent.Outcome, ent.Kind) {
				iss.Retries++
			}
		}
		if ent.DurationS != nil {
			iss.WallS += rollupParseNum(stringOrEmpty(ent.DurationS))
		}
		ti, to := rollupParseInt(stringOrEmpty(ent.TokensIn)), rollupParseInt(stringOrEmpty(ent.TokensOut))
		iss.TokensIn += ti
		iss.TokensOut += to
		if ent.TokensIn != nil || ent.TokensOut != nil {
			// Records without token data are not an unpriced
			// model — nothing to price, like costRecordUSD.
			model := priceModel
			if model == "" {
				model = ent.Model
			}
			usd, priced := pricing.pricedUsd(model, ti, to)
			if !priced {
				canon := CanonicalizeProvenanceModel(model)
				usd, priced = pricing.pricedUsd(canon, ti, to)
			}
			if priced {
				iss.USD += usd
				iss.USDPriced = true
			} else {
				iss.USDPartial = true
				if unpriced != nil {
					name := priceModel
					if name == "" {
						name = ent.Model
					}
					unpriced[CanonicalizeProvenanceModel(name)] = true
				}
			}
		}
	}
	return iss
}

// advisorMeasureRender renders the full report — the body written to
// the report file. Deterministic byte for byte for an identical
// corpus.
func advisorMeasureRender(rep advisorMeasureReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "advisor measurement — %d cost record(s) read, consults %d applied, %d failed\n",
		rep.CostRecords, rep.ConsultApplied, rep.ConsultFailed)
	for _, arm := range rep.Arms {
		fmt.Fprintf(&b, "  %s arm", arm.Name)
		if arm.Basis != "" {
			fmt.Fprintf(&b, " (basis: %s)", arm.Basis)
		}
		fmt.Fprintf(&b, " — %d record(s) over %d issue(s): PR %d/%d, CI %d/%d, retries %d, human interventions %d, wall %s",
			arm.Records, len(arm.Issues), arm.PR, len(arm.Issues), arm.CI, len(arm.Issues), arm.Retries, arm.Human,
			strconv.FormatFloat(arm.WallS, 'f', 1, 64)+"s")
		fmt.Fprintf(&b, ", %s\n", advisorUSDLabel(arm))
		for _, iss := range arm.Issues {
			fmt.Fprintf(&b, "    #%s", iss.Issue)
			if iss.Basis != "" {
				fmt.Fprintf(&b, " (%s)", iss.Basis)
			}
			fmt.Fprintf(&b, ": PR %s, CI %s, retries %d, human interventions %d, wall %s, tokens in %d out %d, %s",
				advisorYesNo(iss.PR), advisorYesNo(iss.CI), iss.Retries, iss.Human,
				strconv.FormatFloat(iss.WallS, 'f', 1, 64)+"s", iss.TokensIn, iss.TokensOut, advisorIssueUSD(iss))
			if arm.Name == advisorArmAdvisor && iss.ConsultApplied+iss.ConsultFailed > 0 {
				fmt.Fprintf(&b, ", consults %d applied, %d failed", iss.ConsultApplied, iss.ConsultFailed)
			}
			fmt.Fprintf(&b, "\n")
		}
		if len(arm.Issues) == 0 {
			b.WriteString("    no issue rows\n")
		}
	}
	if len(rep.Notes) == 0 {
		b.WriteString("  notes: none\n")
	} else {
		b.WriteString("  notes:\n")
		for _, note := range rep.Notes {
			fmt.Fprintf(&b, "    %s\n", note)
		}
	}
	return b.String()
}

// advisorUSDLabel renders an arm header's cost column: the priced
// total when records carried a rate (flagging a partial when some
// priced-under-nothing), or the tokens-only spelling named by model.
func advisorUSDLabel(arm advisorArmReport) string {
	switch {
	case arm.USDAnyPriced && arm.USDPartial:
		return fmt.Sprintf("$%.2f (partial: %s)", arm.USD, advisorModelList(arm.Unpriced))
	case arm.USDAnyPriced:
		return fmt.Sprintf("$%.2f", arm.USD)
	case arm.USDPartial:
		return fmt.Sprintf("tokens only (unpriced: %s)", advisorModelList(arm.Unpriced))
	default:
		return "tokens only (no priced record)"
	}
}

// advisorIssueUSD renders one issue row's cost column.
func advisorIssueUSD(iss advisorArmIssue) string {
	switch {
	case iss.USDPriced && iss.USDPartial:
		return fmt.Sprintf("$%.2f (partial)", iss.USD)
	case iss.USDPriced:
		return fmt.Sprintf("$%.2f", iss.USD)
	case iss.USDPartial:
		return "tokens only (unpriced model)"
	default:
		return "tokens only"
	}
}

// advisorModelList renders sorted model names for an unpriced note.
// The empty branch is defensive: every USDPartial row adds a name
// upstream, but a caller folding rows without the unpriced map could
// arrive here empty — the note stays truthful either way.
func advisorModelList(models []string) string {
	if len(models) == 0 {
		return "names unavailable"
	}
	return strings.Join(models, ", ")
}

// advisorYesNo renders an ever-reached metric.
func advisorYesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

// advisorMeasureSummary renders the single stdout summary line — the
// report written to the file, exactly one summary to stdout. It never
// carries a newline.
func advisorMeasureSummary(rep advisorMeasureReport) string {
	parts := make([]string, 0, len(rep.Arms)+1)
	for _, arm := range rep.Arms {
		var sb strings.Builder
		fmt.Fprintf(&sb, "%s —", advisorArmLabel(arm))
		fmt.Fprintf(&sb, " PR %d/%d, CI %d/%d, retries %d, human %d, wall %s, %s",
			arm.PR, len(arm.Issues), arm.CI, len(arm.Issues), arm.Retries, arm.Human,
			strconv.FormatFloat(arm.WallS, 'f', 1, 64)+"s", advisorUSDLabel(arm))
		if arm.Name == advisorArmAdvisor {
			fmt.Fprintf(&sb, ", consults %d applied, %d failed", arm.ConsultApplied, arm.ConsultFailed)
		}
		parts = append(parts, sb.String())
	}
	if len(parts) == 0 {
		parts = append(parts, "no arms selected")
	}
	if n := rep.NoteCount; n > 0 {
		parts = append(parts, fmt.Sprintf("note(s) %d — named in the report file", n))
	}
	return strings.Join(parts, " | ")
}

// advisorArmLabel prefixes an arm's name with its basis when one is
// named (the strong arm).
func advisorArmLabel(arm advisorArmReport) string {
	if arm.Basis != "" {
		return fmt.Sprintf("%s [%s]", arm.Name, arm.Basis)
	}
	return arm.Name
}

// advisorMeasureWrite writes the report file atomically, the temp
// beside the target and renamed in place (writeConsultRecord's
// pattern).
func advisorMeasureWrite(path string, rep advisorMeasureReport) error {
	body := advisorMeasureRender(rep)
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	tmp, err := os.CreateTemp(dir, base+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // a failed rename reaps; a successful one finds nothing
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, path)
}

// advisorMeasureRun measures, writes the report file and says the one
// stdout summary. say is optional; nil means the summary goes nowhere.
func advisorMeasureRun(in advisorMeasureInput, path string, say func(string)) error {
	rep, err := advisorMeasure(in)
	if err != nil {
		return err
	}
	if err := advisorMeasureWrite(path, rep); err != nil {
		return err
	}
	if say != nil {
		say(advisorMeasureSummary(rep) + "\n")
	}
	return nil
}
