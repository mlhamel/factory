package queue

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue/team"
)

// advisorEqFloat reports whether two floats agree to within a
// relative 1e-9 tolerance (the btEqFloat pattern — folded USD sums
// acquire float dust the decimal literal never has).
func advisorEqFloat(a, b float64) bool {
	return math.Abs(a-b) <= 1e-9*(math.Abs(a)+math.Abs(b)+1)
}

// advisorFixtures builds corpus files the way the queue writes them:
// cost lines marshalled from the writer's CostRecord (string issues,
// plain in/out token and duration fields reading into the nullable
// either-JSON lens fields), sidecars hand-written JSON. Pricing is
// explicit, never the empty default: worker-x in 1 / out 2, strong-y
// 9 / 9, advisor-m 9 / 9 USD per Mtok. advisor-raw carries no rate,
// so the corpus exercises the unpriced-model naming.

func advisorPricing() *pricingTable {
	return &pricingTable{
		Currency: "USD",
		Models: map[string]pricingEntry{
			"worker-x":  {In: 1, Out: 2},
			"strong-y":  {In: 9, Out: 9},
			"advisor-m": {In: 9, Out: 9},
		},
	}
}

func advisorCostLine(t *testing.T, rec team.CostRecord) string {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal cost record: %v", err)
	}
	return string(raw)
}

type advisorFixture struct {
	CostFile string
	LogDir   string
}

func advisorWriteSidecar(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// advisorWriteMain builds the full three-arm corpus. Physical lines:
// 10 decodable records, one malformed line, one kind-less line. The
// records span every fold path:
//   - #11  worker pass/pr + ci/done (ever-reached, priced 1/2)
//   - #12  worker pass/pr + ci/error (retry) + two consults (one
//     priced under advisor-m, one carrying no tokens — nothing to
//     price, never an unpriced model); sidecars 1 applied / 1 failed
//   - #13  consult-only issue priced under advisor-raw — no rate:
//     named unpriced, USD partial; sidecars 1 applied + 1 undecodable
//     (surplus: two sidecars, one consult row — pairing gap named)
//   - #14  strong-model record (the measured basis)
//   - #15  worker-shaped record under a model matching no arm (named)
//   - #16  worker pass row with no token data (not priced, never named)
func advisorWriteMain(t *testing.T) advisorFixture {
	t.Helper()
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	lines := []string{
		advisorCostLine(t, team.CostRecord{Time: "t1", Issue: "11", Kind: "pass", Model: "worker-x", TokensIn: ip(1000), TokensOut: ip(2000), DurationS: 30, Outcome: "pr"}),
		advisorCostLine(t, team.CostRecord{Time: "t2", Issue: "11", Kind: "ci", Model: "worker-x", TokensIn: ip(500), TokensOut: ip(500), DurationS: 10, Outcome: "done"}),
		advisorCostLine(t, team.CostRecord{Time: "t3", Issue: "12", Kind: "pass", Model: "worker-x", TokensIn: ip(4000), TokensOut: ip(4000), DurationS: 120, Outcome: "pr"}),
		advisorCostLine(t, team.CostRecord{Time: "t4", Issue: "12", Kind: "ci", Model: "worker-x", TokensIn: ip(100), TokensOut: ip(100), DurationS: 20, Outcome: "error"}),
		advisorCostLine(t, team.CostRecord{Time: "t5", Issue: "12", Kind: "consult", Model: "advisor-m", TokensIn: ip(3000), TokensOut: ip(1000), DurationS: 15, Outcome: "applied", Reason: "budget"}),
		advisorCostLine(t, team.CostRecord{Time: "t6", Issue: "12", Kind: "consult", Model: "advisor-m", DurationS: 5, Outcome: "applied", Reason: "budget"}),
		advisorCostLine(t, team.CostRecord{Time: "t7", Issue: "13", Kind: "consult", Model: "advisor-raw", TokensIn: ip(2000), TokensOut: ip(500), DurationS: 5, Outcome: "applied", Reason: "budget"}),
		advisorCostLine(t, team.CostRecord{Time: "t8", Issue: "14", Kind: "pass", Model: "strong-y", TokensIn: ip(1000), TokensOut: ip(1000), DurationS: 60, Outcome: "pr"}),
		advisorCostLine(t, team.CostRecord{Time: "t9", Issue: "15", Kind: "pass", Model: "unknown-z", TokensIn: ip(100), TokensOut: ip(100), DurationS: 30, Outcome: "pr"}),
		advisorCostLine(t, team.CostRecord{Time: "t10", Issue: "16", Kind: "pass", Model: "worker-x", DurationS: 25, Outcome: "pr"}),
		"not-json",
		`{"issue":"17","model":"worker-x","outcome":"pr"}`,
	}
	costFile := filepath.Join(dir, "costs.jsonl")
	if err := os.WriteFile(costFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write costs.jsonl: %v", err)
	}
	advisorWriteSidecar(t, logDir, "issue-12-20261230-101500-budget-consult.json", `{"outcome":"applied"}`)
	advisorWriteSidecar(t, logDir, "issue-12-20261230-101600-budget-consult.json", `{"outcome":"failed"}`)
	advisorWriteSidecar(t, logDir, "issue-13-20261230-110000-budget-consult.json", `{"outcome":"applied"}`)
	advisorWriteSidecar(t, logDir, "issue-13-20261230-110100-budget-consult.json", "not-valid-json")
	return advisorFixture{CostFile: costFile, LogDir: logDir}
}

func ip(v int64) *int64 { return &v }

func advisorIn(t *testing.T, fx advisorFixture, arms []string) advisorMeasureInput {
	t.Helper()
	return advisorMeasureInput{
		CostFile: fx.CostFile, LogDir: fx.LogDir,
		WorkerModel: "worker-x", StrongModel: "strong-y",
		Arms: arms, Pricing: advisorPricing(),
	}
}

func advisorArm(t *testing.T, rep advisorMeasureReport, name string) advisorArmReport {
	t.Helper()
	for _, arm := range rep.Arms {
		if arm.Name == name {
			return arm
		}
	}
	t.Fatalf("arm %q not in report %v", name, armNames(rep))
	return advisorArmReport{}
}

func armNames(rep advisorMeasureReport) []string {
	out := make([]string, len(rep.Arms))
	for i, arm := range rep.Arms {
		out[i] = arm.Name
	}
	return out
}

func advisorIssue(t *testing.T, row advisorArmReport, issue string) advisorArmIssue {
	t.Helper()
	for _, iss := range row.Issues {
		if iss.Issue == issue {
			return iss
		}
	}
	t.Fatalf("issue %q missing from arm %q", issue, row.Name)
	return advisorArmIssue{}
}

// TestAdvisorMeasureThreeArms covers the full corpus across all three
// arms with exact per-issue metrics and aggregates, the arms subset
// (canonical order kept), and the unknown-arm rejection.
func TestAdvisorMeasureThreeArms(t *testing.T) {
	fx := advisorWriteMain(t)

	rep, err := advisorMeasure(advisorIn(t, fx, nil))
	if err != nil {
		t.Fatalf("advisorMeasure: %v", err)
	}
	if got := armNames(rep); len(got) != 3 || got[0] != "worker" || got[1] != "advisor" || got[2] != "strong" {
		t.Fatalf("arm order = %v, want [worker advisor strong]", got)
	}

	worker := advisorArm(t, rep, "worker")
	// Ever-reached: pass/pr (PR) and ci/done (CI) on #11; the ci/error
	// row counts as a retry, pr rows without ci never claim CI.
	iss11 := advisorIssue(t, worker, "11")
	if !iss11.PR || !iss11.CI || iss11.Retries != 0 || iss11.Human != 0 {
		t.Fatalf("#11 ever-reached/retries/human = %v/%v/%d/%d, want true/true/0/0", iss11.PR, iss11.CI, iss11.Retries, iss11.Human)
	}
	if iss11.WallS != 40 || iss11.TokensIn != 1500 || iss11.TokensOut != 2500 {
		t.Fatalf("#11 wall/tokens = %v/%d/%d, want 40/1500/2500", iss11.WallS, iss11.TokensIn, iss11.TokensOut)
	}
	// (1000*1 + 2000*2 + 500*1 + 500*2) / 1e6 = 6500/1e6.
	if !advisorEqFloat(iss11.USD, 0.0065) || !iss11.USDPriced {
		t.Fatalf("#11 USD = %v priced=%v, want 0.0065 true", iss11.USD, iss11.USDPriced)
	}

	iss12 := advisorIssue(t, worker, "12")
	if !iss12.PR || iss12.CI || iss12.Retries != 1 {
		t.Fatalf("#12 PR/CI/retries = %v/%v/%d, want true/false/1 (the ci/error row)", iss12.PR, iss12.CI, iss12.Retries)
	}
	if iss12.WallS != 140 || iss12.TokensIn != 4100 || iss12.TokensOut != 4100 || !advisorEqFloat(iss12.USD, 0.0123) {
		t.Fatalf("#12 wall/tokens/USD = %v/%d/%d/%v, want 140/4100/4100/0.0123", iss12.WallS, iss12.TokensIn, iss12.TokensOut, iss12.USD)
	}
	if iss12.Records != 2 || iss12.ConsultApplied != 0 {
		t.Fatalf("#12 records/consult sidecars = %d/%d, want 2/0 (no consult rows in the worker arm)", iss12.Records, iss12.ConsultApplied)
	}

	// The no-token row is never priced and never named unpriced.
	iss16 := advisorIssue(t, worker, "16")
	if iss16.WallS != 25 || iss16.TokensIn != 0 || iss16.USDPriced || iss16.USDPartial {
		t.Fatalf("#16 = %+v, want wall 25, no token data, no pricing claim", iss16)
	}
	// Consult-only #13 and unmatched #15 are not part of the worker
	// arm; #13 joins only through the advisor arm.
	for _, issue := range []string{"13", "15"} {
		for _, iss := range worker.Issues {
			if iss.Issue == issue {
				t.Fatalf("worker arm carries issue %q — want only attributed worker records", issue)
			}
		}
	}
	if worker.Records != 5 || worker.PR != 3 || worker.CI != 1 || worker.Retries != 1 || worker.Human != 0 {
		t.Fatalf("worker aggregates = %+v, want records 5, PR 3, CI 1, retries 1", worker)
	}
	if worker.WallS != 205 || worker.TokensIn != 5600 || worker.TokensOut != 6600 || !advisorEqFloat(worker.USD, 0.0188) {
		t.Fatalf("worker totals = %v/%d/%d/%v, want 205/5600/6600/0.0188", worker.WallS, worker.TokensIn, worker.TokensOut, worker.USD)
	}
	if !worker.USDAnyPriced || worker.USDPartial || len(worker.Unpriced) != 0 {
		t.Fatalf("worker USD flags = priced=%v partial=%v unpriced=%v, want true/false/none", worker.USDAnyPriced, worker.USDPartial, worker.Unpriced)
	}

	adv := advisorArm(t, rep, "advisor")
	// The advisor arm carries #13's consult rows: unpriced under
	// advisor-raw (no rate) — partial, named — plus its sidecar split
	// (one applied, one undecodable sidecar counted failed).
	iss13 := advisorIssue(t, adv, "13")
	if iss13.Records != 1 || iss13.WallS != 5 || iss13.TokensIn != 2000 || iss13.TokensOut != 500 {
		t.Fatalf("#13 records/wall/tokens = %d/%v/%d/%d, want 1/5/2000/500", iss13.Records, iss13.WallS, iss13.TokensIn, iss13.TokensOut)
	}
	if iss13.USDPriced || (!iss13.USDPartial) {
		t.Fatalf("#13 USD flags = priced=%v partial=%v, want false/true (no advisor-raw rate)", iss13.USDPriced, iss13.USDPartial)
	}
	if iss13.ConsultApplied != 1 || iss13.ConsultFailed != 1 {
		t.Fatalf("#13 sidecar split = %d/%d, want 1/1", iss13.ConsultApplied, iss13.ConsultFailed)
	}
	// #11 has only worker rows: the advisor arm matches the worker
	// arm row for row minus the consult columns staying zero.
	aiss11 := advisorIssue(t, adv, "11")
	if aiss11 != iss11 {
		t.Fatalf("advisor #11 = %+v, want %+v (no consult delta on #11)", aiss11, iss11)
	}
	// #12 carries the priced consult: (3000*9 + 1000*9)/1e6 = 0.036.
	aiss12 := advisorIssue(t, adv, "12")
	if aiss12.WallS != 160 || aiss12.TokensIn != 7100 || aiss12.TokensOut != 5100 || !advisorEqFloat(aiss12.USD, 0.0483) {
		t.Fatalf("advisor #12 = %v/%d/%d/%v, want 160/7100/5100/0.0483", aiss12.WallS, aiss12.TokensIn, aiss12.TokensOut, aiss12.USD)
	}
	if aiss12.ConsultApplied != 1 || aiss12.ConsultFailed != 1 || aiss12.Retries != 1 {
		t.Fatalf("advisor #12 split/retries = %d/%d/%d, want 1/1/1", aiss12.ConsultApplied, aiss12.ConsultFailed, aiss12.Retries)
	}
	if adv.Records != 8 || adv.PR != 3 || adv.CI != 1 || adv.Retries != 1 || adv.WallS != 230 || adv.TokensIn != 10600 || adv.TokensOut != 8100 {
		t.Fatalf("advisor aggregates = %+v, want records 8, PR 3, CI 1, retries 1, wall 230, 10600/8100", adv)
	}
	if !advisorEqFloat(adv.USD, 0.0548) || !adv.USDAnyPriced || !adv.USDPartial || len(adv.Unpriced) != 1 || adv.Unpriced[0] != "advisor-raw" {
		t.Fatalf("advisor USD = %v priced=%v partial=%v unpriced=%v, want 0.0548/true/true/[advisor-raw]", adv.USD, adv.USDAnyPriced, adv.USDPartial, adv.Unpriced)
	}
	if adv.ConsultApplied != 2 || adv.ConsultFailed != 2 || rep.ConsultApplied != 2 || rep.ConsultFailed != 2 {
		t.Fatalf("consult totals arm/report = %d/%d / %d/%d, want 2/2 / 2/2", adv.ConsultApplied, adv.ConsultFailed, rep.ConsultApplied, rep.ConsultFailed)
	}

	strong := advisorArm(t, rep, "strong")
	// #14 is measured off the strong-model record; the other issues
	// replay the worker session path re-priced under strong-y.
	if got := advisorIssue(t, strong, "14"); got.Basis != "measured" || got.Records != 1 || !advisorEqFloat(got.USD, 0.018) || got.PR != true {
		t.Fatalf("strong #14 = %+v, want measured basis, 0.018, PR reached", got)
	}
	// Projection carries the session path: same tokens/wall/outcomes,
	// re-priced (1500+2500)*9/1e6 = 0.036.
	p11 := advisorIssue(t, strong, "11")
	if p11.Basis != "projected" || p11.TokensIn != 1500 || p11.TokensOut != 2500 || p11.WallS != 40 || p11.PR != true || p11.CI != true || !advisorEqFloat(p11.USD, 0.036) {
		t.Fatalf("strong #11 = %+v, want projected, tokens/wall/PR/CI carried, USD 0.036", p11)
	}
	if rep.StrongBasis != "mixed" || strong.Basis != "mixed" {
		t.Fatalf("strong basis = %v/%v, want mixed", strong.Basis, rep.StrongBasis)
	}
	for _, issue := range []string{"13"} {
		for _, iss := range strong.Issues {
			if iss.Issue == issue {
				t.Fatalf("strong arm carries consult-only issue %q", issue)
			}
		}
	}
	if len(strong.Issues) != 4 || strong.Records != 6 || strong.PR != 4 || strong.Retries != 1 || strong.WallS != 265 || strong.TokensIn != 6600 || strong.TokensOut != 7600 {
		t.Fatalf("strong aggregates = %+v, want 4 issues, records 6, PR 4, retries 1, wall 265, 6600/7600", strong)
	}
	if !advisorEqFloat(strong.USD, 0.1278) || !strong.USDAnyPriced || strong.USDPartial {
		t.Fatalf("strong USD = %v flags = %v/%v, want 0.1278/true/false", strong.USD, strong.USDAnyPriced, strong.USDPartial)
	}

	// Corpus counts: 10 decodable records, 2 bad lines, 1 unmatched
	// (the unknown-z record — nothing else is dropped silently).
	if rep.CostRecords != 10 || rep.Malformed != 2 || rep.Unmatched != 1 {
		t.Fatalf("counts = %d/%d/%d records/malformed/unmatched, want 10/2/1", rep.CostRecords, rep.Malformed, rep.Unmatched)
	}

	// Subset selection: only the strong arm, canonical input order
	// irrelevant.
	sub, err := advisorMeasure(advisorIn(t, fx, []string{"strong"}))
	if err != nil {
		t.Fatalf("subset advisorMeasure: %v", err)
	}
	if got := armNames(sub); len(got) != 1 || got[0] != "strong" || sub.StrongBasis != "mixed" {
		t.Fatalf("subset arms/basis = %v/%v, want [strong]/mixed", got, sub.StrongBasis)
	}
	// Unknown arm name is an error, never an invented column.
	if _, err := advisorMeasure(advisorIn(t, fx, []string{"swarm"})); err == nil || !strings.Contains(err.Error(), "swarm") {
		t.Fatalf("unknown arm error = %v, want a rejection naming swarm", err)
	}
	// An empty tier model cannot bucket records — the refusal names
	// the empty tier, never an invented empty-model column.
	in := advisorIn(t, fx, nil)
	in.WorkerModel = ""
	if _, err := advisorMeasure(in); err == nil || !strings.Contains(err.Error(), `worker ""`) {
		t.Fatalf("empty worker model error = %v, want a rejection naming the empty worker tier", err)
	}
}

// TestAdvisorMeasureStrongBasis pins AC2: the strong arm reads the
// same session path — a measured basis off strong-model records where
// they exist, a projection off the worker's recorded session rows
// (same outcomes, wall, tokens; re-priced under the strong model)
// where they do not. Consult-only issues do not project: the worker
// session path carries no worker records for them.
func TestAdvisorMeasureStrongBasis(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	lines := []string{
		// #21: worker pass row + strong pass row — the measured basis.
		advisorCostLine(t, team.CostRecord{Time: "t1", Issue: "21", Kind: "pass", Model: "worker-x", TokensIn: ip(1000), TokensOut: ip(500), DurationS: 30, Outcome: "pr"}),
		advisorCostLine(t, team.CostRecord{Time: "t2", Issue: "21", Kind: "ci", Model: "strong-y", TokensIn: ip(2000), TokensOut: ip(1000), DurationS: 45, Outcome: "done"}),
		// #22: worker-only — projected (retried session: ci/error).
		advisorCostLine(t, team.CostRecord{Time: "t3", Issue: "22", Kind: "ci", Model: "worker-x", TokensIn: ip(100), TokensOut: ip(400), DurationS: 60, Outcome: "error"}),
		// #23: consult-only — outside the strong arm.
		advisorCostLine(t, team.CostRecord{Time: "t4", Issue: "23", Kind: "consult", Model: "advisor-m", TokensIn: ip(100), TokensOut: ip(100), DurationS: 5, Outcome: "applied", Reason: "budget"}),
	}
	costFile := filepath.Join(dir, "costs.jsonl")
	if err := os.WriteFile(costFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write costs.jsonl: %v", err)
	}
	advisorWriteSidecar(t, logDir, "issue-23-20261230-120000-budget-consult.json", `{"outcome":"applied"}`)

	rep, err := advisorMeasure(advisorMeasureInput{
		CostFile: costFile, LogDir: logDir,
		WorkerModel: "worker-x", StrongModel: "strong-y",
		Arms: []string{"strong"}, Pricing: advisorPricing(),
	})
	if err != nil {
		t.Fatalf("advisorMeasure: %v", err)
	}
	strong := advisorArm(t, rep, "strong")
	if rep.StrongBasis != "mixed" || strong.Basis != "mixed" {
		t.Fatalf("strong basis = %v/%v, want mixed", strong.Basis, rep.StrongBasis)
	}
	m := advisorIssue(t, strong, "21")
	if m.Basis != "measured" || m.Records != 1 || m.PR || !m.CI {
		t.Fatalf("#21 basis/PR/CI = %s/%v/%v, want measured, the strong record's own path (ci/done → CI only)", m.Basis, m.PR, m.CI)
	}
	if !advisorEqFloat(m.USD, 2000*9/1e6+1000*9/1e6) {
		t.Fatalf("#21 USD = %v, want %.4f", m.USD, (2000*9+1000*9)/1e6)
	}
	p := advisorIssue(t, strong, "22")
	if p.Basis != "projected" || p.Retries != 1 || p.WallS != 60 || p.TokensIn != 100 || p.TokensOut != 400 {
		t.Fatalf("#22 = %+v, want projected, outcome/wall/tokens carried", p)
	}
	if !advisorEqFloat(p.USD, (100*9+400*9)/1e6) {
		t.Fatalf("#22 USD = %v, want %.4f (re-priced under strong-y)", p.USD, float64(500*9)/1e6)
	}
	for _, iss := range strong.Issues {
		if iss.Issue == "23" {
			t.Fatalf("strong arm projects the consult-only #23")
		}
	}
	if strong.Records != 2 {
		t.Fatalf("strong records = %d, want 2 (not a consult-only projection)", strong.Records)
	}
	// One projection note names the projected count; nothing else.
	if rep.NoteCount != 1 || len(rep.Notes) != 1 || !strings.Contains(rep.Notes[0], "1 issue(s) projected — no strong-model record on file") {
		t.Fatalf("notes = %d %q, want the single projection note", rep.NoteCount, rep.Notes)
	}
}

// TestAdvisorMeasureNaming covers the naming and reconciliation
// contract: every record the arms cannot attribute is named in the
// notes and counted in the totals — read == attributed + unmatched,
// physical lines == read + malformed — with pairing notes in both
// directions and the priced-via-canonical-fallback worker row.
func TestAdvisorMeasureNaming(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(dir, "logs")
	lines := []string{
		"not json here", // malformed line
		`{"issue":"33","model":"worker-x","outcome":"pr"}`,                                                                        // kind-less line
		advisorCostLine(t, team.CostRecord{Time: "t1", Issue: "", Kind: "pass", Model: "worker-x", DurationS: 10, Outcome: "pr"}), // issue-less
		advisorCostLine(t, team.CostRecord{Time: "t2", Issue: "33", Kind: "pass", Model: "", DurationS: 20, Outcome: "pr"}),       // model-less
		advisorCostLine(t, team.CostRecord{Time: "t3", Issue: "30", Kind: "pass", Model: "worker-x", TokensIn: ip(500), TokensOut: ip(500), DurationS: 30, Outcome: "pr"}),
		// The provider-prefixed spelling buckets as the worker model and
		// prices through the canonical fallback when the raw name misses.
		advisorCostLine(t, team.CostRecord{Time: "t4", Issue: "30", Kind: "ci", Model: "prov/worker-x:t2", TokensIn: ip(1000), TokensOut: ip(0), DurationS: 60, Outcome: "done"}),
		advisorCostLine(t, team.CostRecord{Time: "t5", Issue: "31", Kind: "consult", Model: "advisor-m", DurationS: 5, Outcome: "applied", Reason: "budget"}),
		advisorCostLine(t, team.CostRecord{Time: "t6", Issue: "32", Kind: "consult", Model: "advisor-m", DurationS: 5, Outcome: "failed", Reason: "budget"}),
	}
	costFile := filepath.Join(dir, "costs.jsonl")
	if err := os.WriteFile(costFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatalf("write costs.jsonl: %v", err)
	}
	// Direction A: two sidecars for one consult cost row on #31.
	advisorWriteSidecar(t, logDir, "issue-31-20261230-130000-budget-consult.json", `{"outcome":"applied"}`)
	advisorWriteSidecar(t, logDir, "issue-31-20261230-130100-budget-consult.json", `{"outcome":"applied"}`)
	// Direction B: #32's consult cost row carries no sidecar at all.

	rep, err := advisorMeasure(advisorMeasureInput{
		CostFile: costFile, LogDir: logDir,
		WorkerModel: "worker-x", StrongModel: "strong-y",
		Arms: []string{"worker"}, Pricing: advisorPricing(),
	})
	if err != nil {
		t.Fatalf("advisorMeasure: %v", err)
	}

	// Reconciliation: the file's 8 non-blank lines are the 6 read
	// records plus the 2 named bad lines; the 6 records are the 4
	// attributed (2 worker, 2 consult) plus the 2 named unmatched.
	if rep.CostRecords != 6 || rep.Malformed != 2 || rep.Unmatched != 2 {
		t.Fatalf("counts = %d/%d/%d, want 6/2/2", rep.CostRecords, rep.Malformed, rep.Unmatched)
	}
	worker := advisorArm(t, rep, "worker")
	attributed := 0
	for _, iss := range worker.Issues {
		attributed += iss.Records
	}
	if worker.Records != 2 || attributed != 2 {
		t.Fatalf("worker records/attributed = %d/%d, want 2/2 (consult rows never ride the worker arm)", worker.Records, attributed)
	}
	// The canonical fallback row priced: 1000*1/1e6.
	iss30 := advisorIssue(t, worker, "30")
	if iss30.Records != 2 || iss30.WallS != 90 || iss30.TokensIn != 1500 || !advisorEqFloat(iss30.USD, 0.0025) || !iss30.USDPriced {
		t.Fatalf("#30 = %+v, want 2 records, wall 90, 1500 in, USD 0.0025 (0.0015 worker-x rate + 0.001 via canonical fallback)", iss30)
	}

	got := rep.Notes
	if rep.NoteCount != len(got) || len(got) != 6 {
		t.Fatalf("notes = %d (name count %d), want 6 named, 6 total", rep.NoteCount, len(got))
	}
	want := []string{
		"costs.jsonl:1: malformed record line — named, not silently dropped",
		"costs.jsonl:2: record without a kind — named, not silently dropped",
		"record without an issue (kind pass) — counted, not attributed",
		"issue #33: record without a model — named, not attributed",
		"issue #31: 1 consult sidecar(s) without a consult cost row — pairing gap named",
		"issue #32: 1 consult cost row(s) without a sidecar — pairing gap named",
	}
	for _, w := range want {
		found := false
		for _, n := range got {
			if strings.Contains(n, w) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("notes %q do not name %q", got, w)
		}
	}
}

// TestAdvisorMeasureRender pins the render contract: byte-for-byte
// identical for an identical corpus, a one-line summary with the
// true-note tail, a capped note book still naming its count, and a
// zero-arm report summary.
func TestAdvisorMeasureRender(t *testing.T) {
	fx := advisorWriteMain(t)
	in := advisorIn(t, fx, nil)

	rep1, err := advisorMeasure(in)
	if err != nil {
		t.Fatalf("advisorMeasure: %v", err)
	}
	rep2, err := advisorMeasure(in)
	if err != nil {
		t.Fatalf("advisorMeasure 2: %v", err)
	}
	if render1, render2 := advisorMeasureRender(rep1), advisorMeasureRender(rep2); render1 != render2 {
		t.Fatalf("render is not deterministic:\n%q\nvs\n%q", render1, render2)
	}
	if len(rep1.Arms) > 0 {
		a, b := rep1.Arms, rep2.Arms
		for i := range a {
			if !reflect.DeepEqual(a[i], b[i]) {
				t.Fatalf("arm %d not stable across runs:\n%+v\nvs\n%+v", i, a[i], b[i])
			}
		}
	}

	// The summary is one line, carries one segment per arm in
	// canonical order, and tails with the true note count.
	summary := advisorMeasureSummary(rep1)
	if strings.Contains(summary, "\n") {
		t.Fatalf("summary carries a newline: %q", summary)
	}
	wantSegs := []string{
		"worker — PR 3/3",
		"advisor —",
		"consults 2 applied, 2 failed",
		"strong [mixed] — PR 4/4",
		"note(s) 6 — named in the report file",
	}
	for _, w := range wantSegs {
		if !strings.Contains(summary, w) {
			t.Fatalf("summary %q misses %q", summary, w)
		}
	}
	if !strings.Contains(advisorMeasureRender(rep1), "advisor measurement") {
		t.Fatalf("render misses its title")
	}

	// No arms selected: an empty report renders and summarizes.
	empty := advisorMeasureSummary(advisorMeasureReport{})
	if empty != "no arms selected" {
		t.Fatalf("empty summary = %q", empty)
	}

	// The note book holds the cap: 16 named, the rest counted — the
	// summary tail reads the true count, never 16.
	nb := newAdvisorNoteBook()
	for i := 0; i < 20; i++ {
		nb.add(fmt.Sprintf("note %d", i))
	}
	list := nb.list()
	if len(list) != 17 || !strings.Contains(list[len(list)-1], "4 more note(s) suppressed — counted, not named") {
		t.Fatalf("capped list = %d entries, tail %q", len(list), list[len(list)-1])
	}
	if nb.count() != 20 {
		t.Fatalf("count = %d, want the true 20", nb.count())
	}
}

// TestAdvisorMeasureWriteAndRun pins the output contract: the file
// body equals the render, the atomic write leaves no temp file, and
// Run reports exactly one stdout line — the summary — while a failed
// measure says nothing.
func TestAdvisorMeasureWriteAndRun(t *testing.T) {
	fx := advisorWriteMain(t)
	in := advisorIn(t, fx, nil)
	rep, err := advisorMeasure(in)
	if err != nil {
		t.Fatalf("advisorMeasure: %v", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "advisor-report.md")
	if err := advisorMeasureWrite(path, rep); err != nil {
		t.Fatalf("advisorMeasureWrite: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if string(body) != advisorMeasureRender(rep) {
		t.Fatalf("report file differs from the render")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("readdir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("write left %d files behind, want exactly the report", len(entries))
	}

	var said []string
	runPath := filepath.Join(dir, "nested", "run-report.md")
	if err := os.MkdirAll(filepath.Dir(runPath), 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := advisorMeasureRun(in, runPath, func(s string) { said = append(said, s) }); err != nil {
		t.Fatalf("advisorMeasureRun: %v", err)
	}
	if len(said) != 1 {
		t.Fatalf("Run said %d line(s), want exactly the one summary", len(said))
	}
	if said[0] != advisorMeasureSummary(rep)+"\n" {
		t.Fatalf("said %q, want the summary plus the trailing newline", said[0])
	}
	runBody, err := os.ReadFile(runPath)
	if err != nil {
		t.Fatalf("read run report: %v", err)
	}
	if string(runBody) != advisorMeasureRender(rep) {
		t.Fatalf("run report differs from the render")
	}
	nested, err := os.ReadDir(filepath.Dir(runPath))
	if err != nil {
		t.Fatalf("readdir nested: %v", err)
	}
	if len(nested) != 1 {
		t.Fatalf("run left %d files behind", len(nested))
	}

	// A failing measure writes nothing and says nothing.
	var quiet int
	bad := advisorMeasureInput{CostFile: filepath.Join(dir, "missing.jsonl"), WorkerModel: "worker-x", StrongModel: "strong-y", Pricing: advisorPricing()}
	// os.ReadFile of a missing corpus is an error; the report path and
	// the say channel both see nothing.
	if err := advisorMeasureRun(bad, path, func(string) { quiet++ }); err == nil {
		t.Fatalf("missing corpus run = nil error, want a named failure")
	}
	if quiet != 0 {
		t.Fatalf("failed run said %d line(s), want 0", quiet)
	}
}
