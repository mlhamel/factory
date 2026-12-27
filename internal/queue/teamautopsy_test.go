package queue

import (
	"strings"
	"testing"
	"time"
)

// #1136: a failed team-slice worker's park records an autopsy on the
// parent tracker — the failure class plus exactly one bounded next
// action — and the third park records the single-agent fallback. This
// file pins the ladder, the marker parse, the ledger read, the pure
// planner and the comment shape; the display annotations and renders
// live in teamstatus_test.go.

// teamAutopsyWrapped wraps a record payload the way fenceRecord
// renders it, inside a comment body.
func teamAutopsyWrapped(t *testing.T, payload string) string {
	t.Helper()
	return fenceRecord(teamAutopsyFence, []byte(payload))
}

// TestTeamAutopsyLadder pins the bounded next-action ladder: one
// record names a different-approach retry, two name a shrink, and the
// third and later rungs name the single-agent fallback — and the
// fallback rung repeats: no later park invents a fourth action.
func TestTeamAutopsyLadder(t *testing.T) {
	cases := []struct {
		prior int
		next  string
	}{
		{0, teamAutopsyNextRetry},
		{1, teamAutopsyNextShrink},
		{2, teamAutopsyNextFallback},
		{3, teamAutopsyNextFallback},
		{7, teamAutopsyNextFallback},
	}
	for _, tc := range cases {
		next, guidance := teamAutopsyDecide(tc.prior)
		if next != tc.next {
			t.Fatalf("prior %d: got next %q, want %q", tc.prior, next, tc.next)
		}
		if guidance == "" {
			t.Fatalf("prior %d: empty guidance", tc.prior)
		}
	}
}

// TestTeamAutopsyMarkerOf pins the slice-body marker parse: a real
// teamSliceBody's first section names the slice id and the parent
// tracker; garbage, a non-slice body and a non-parent marker all fail
// the parse — the autopsy stays a no-op off the team path.
func TestTeamAutopsyMarkerOf(t *testing.T) {
	body := "## Context\n\nTeam slice `slice-1` of the validated team plan recorded on #1039: the scout draft and the drainer's eligibility verdict are in the parent's comment ledger.\n\n## Task\n\nDo the thing.\n"
	slice, parent, ok := teamAutopsyMarkerOf(body)
	if !ok || slice != "slice-1" || parent != 1039 {
		t.Fatalf("real body: got (%q, %d, %v)", slice, parent, ok)
	}
	for _, tc := range []struct {
		name string
		body string
	}{
		{"plain issue body", "An ordinary issue body without team slices.\n"},
		{"empty", ""},
		{"unterminated quote", "Team slice `slice-1 of something else\n"},
		{"no parent", "Team slice `slice-1` of the validated team plan: no tracker here\n"},
		{"non-numeric parent", "Team slice `slice-1` of the validated team plan recorded on #parent:\n"},
		{"zero parent", "Team slice `slice-1` of the validated team plan recorded on #0:\n"},
		{"empty slice", "Team slice `` of the validated team plan recorded on #1039:\n"},
		{"spaced slice", "Team slice `slice 1` of the validated team plan recorded on #1039:\n"},
	} {
		if _, _, ok := teamAutopsyMarkerOf(tc.body); ok {
			t.Fatalf("%s: parse succeeded, want failure", tc.name)
		}
	}
}

// TestFencedAll pins the all-occurrence fence scan: every fence with
// the given info in order, other fences ignored, an unterminated block
// skipped — the per-slice counts need the whole ledger, not the newest
// record.
func TestFencedAll(t *testing.T) {
	body := "a\n```team-autopsy\n{\"slice\":\"slice-1\"}\n```\n```team-verdict\n{other}\n```\n```team-autopsy\n{\"slice\":\"slice-2\"}\n```\n```team-autopsy\n{\"broken\"\n"
	got := fencedAll(body, teamAutopsyFence)
	want := []string{"{\"slice\":\"slice-1\"}", "{\"slice\":\"slice-2\"}"}
	if len(got) != len(want) {
		t.Fatalf("got %d fences, want %d: %#v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("fence %d: got %q, want %q", i, got[i], want[i])
		}
	}
	if rows := fencedAll("no fences at all\n", teamAutopsyFence); len(rows) != 0 {
		t.Fatalf("empty body: got %#v", rows)
	}
}

// TestTeamAutopsyRecordsPriors pins the ledger read: records across
// comments and across multiple fences per comment, oldest first,
// unparseable and slice-less fences skipped, and priors counted per
// slice id.
func TestTeamAutopsyRecordsPriors(t *testing.T) {
	r1 := `{"slice":"slice-1","issue":"1039","class":"implementation","next":"retry-differently","guidance":"g","detail":"d","time":"2026-12-25T00:00:00Z"}`
	r2 := `{"slice":"slice-1","issue":"1039","class":"oversize","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T01:00:00Z"}`
	r3 := `{"slice":"slice-2","issue":"1039","class":"provider-stall","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T02:00:00Z"}`
	comments := []reconComment{
		{Body: "first park\n\n" + teamAutopsyWrapped(t, r1)},
		{Body: "two in one comment\n\n" + teamAutopsyWrapped(t, r2) + "\n" + teamAutopsyWrapped(t, r3)},
		{Body: teamAutopsyWrapped(t, "{broken")},
		{Body: teamAutopsyWrapped(t, `{"class":"no slice field"}`)},
	}
	records := teamAutopsyRecords(comments)
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3: %#v", len(records), records)
	}
	if records[0].Class != "implementation" || records[1].Class != "oversize" || records[2].Slice != "slice-2" {
		t.Fatalf("order or content wrong: %#v", records)
	}
	if n := teamAutopsyPriors(comments, "slice-1"); n != 2 {
		t.Fatalf("slice-1 priors: got %d, want 2", n)
	}
	if n := teamAutopsyPriors(comments, "slice-2"); n != 1 {
		t.Fatalf("slice-2 priors: got %d, want 1", n)
	}
	if n := teamAutopsyPriors(comments, "slice-9"); n != 0 {
		t.Fatalf("unknown slice priors: got %d, want 0", n)
	}
}

// TestTeamAutopsyPlan pins the pure planner: an eligible ledger is
// required; the record carries the clamped class, the ladder's next
// and the park count; the fallback rung returns the single-agent
// decision with the one path — and the record's park count is the
// priors plus this failure.
func TestTeamAutopsyPlan(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	verdict := []reconComment{{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))}}

	// First park: a retry record, no fallback decision.
	rec, decision, failures, ok := teamAutopsyPlan(verdict, "slice-1", "1041", autopsyClassImplementation, "the evidence line", now)
	if !ok {
		t.Fatalf("first park: plan refused")
	}
	if decision != nil {
		t.Fatalf("first park: unexpected fallback decision %+v", decision)
	}
	if failures != 1 {
		t.Fatalf("first park: failures %d, want 1", failures)
	}
	if rec.Slice != "slice-1" || rec.Issue != "1041" || rec.Next != teamAutopsyNextRetry || rec.Class != autopsyClassImplementation {
		t.Fatalf("first park record: %+v", rec)
	}
	if rec.Time != "2026-12-25T12:00:00Z" {
		t.Fatalf("record time %q", rec.Time)
	}

	// Third park (two prior records): the fallback decision names the
	// single-agent path.
	prior := []reconComment{{Body: teamAutopsyWrapped(t, `{"slice":"slice-1","issue":"1041","class":"implementation","next":"retry-differently","guidance":"g","detail":"d","time":"2026-12-25T00:00:00Z"}`)}}
	prior = append(prior, []reconComment{{Body: teamAutopsyWrapped(t, `{"slice":"slice-1","issue":"1041","class":"oversize","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T01:00:00Z"}`)}}...)
	prior = append(prior, verdict...)
	rec, decision, failures, ok = teamAutopsyPlan(prior, "slice-1", "1041", autopsyClassOversize, "more evidence", now)
	if !ok {
		t.Fatalf("third park: plan refused")
	}
	if failures != 3 || rec.Next != teamAutopsyNextFallback {
		t.Fatalf("third park: failures %d next %q", failures, rec.Next)
	}
	if decision == nil || decision.SingleAgentPath != teamSingleAgentPath {
		t.Fatalf("third park decision: %+v", decision)
	}
	if !strings.Contains(decision.Reason, "slice-1") || !strings.Contains(decision.Reason, "3 times") {
		t.Fatalf("decision reason: %q", decision.Reason)
	}

	// An ineligible ledger records nothing.
	if _, _, _, ok := teamAutopsyPlan(nil, "slice-1", "1041", autopsyClassOversize, "e", now); ok {
		t.Fatalf("ineligible ledger: plan succeeded, want refusal")
	}
}

// TestTeamAutopsyPlanClamp pins the clamp contract the planner relies
// on: a long evidence line lands in Detail clamped, not truncated to a
// paragraph — the autopsy comment stays one HUD line wide per clause.
func TestTeamAutopsyPlanClamp(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	verdict := []reconComment{{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))}}
	long := strings.Repeat("x", 500)
	rec, _, _, ok := teamAutopsyPlan(verdict, "slice-1", "1041", autopsyClassImplementation, long, now)
	if !ok {
		t.Fatal("plan refused")
	}
	if len(rec.Detail) != 200+3 || !strings.HasSuffix(rec.Detail, "...") {
		t.Fatalf("detail not clamped: len %d tail %q", len(rec.Detail), rec.Detail[max(0, len(rec.Detail)-20):])
	}
}

// TestTeamAutopsyComment pins the comment shape: ONE comment carrying
// the readable verdict line, the team-autopsy fence and — only on the
// fallback rung — the team-fallback fence.
func TestTeamAutopsyComment(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	verdict := []reconComment{{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))}}
	rec, decision, failures, ok := teamAutopsyPlan(verdict, "slice-1", "1041", autopsyClassImplementation, "evidence", now)
	if !ok {
		t.Fatal("plan refused")
	}

	first := teamAutopsyComment(rec, decision, failures)
	want := "queue: slice autopsy — `slice-1` (issue #1041) failed as `" + autopsyClassImplementation + "`; next action: " + teamAutopsyNextRetry + ". "
	if !strings.HasPrefix(first, want) {
		t.Fatalf("intro line:\nwant prefix %q\ngot  %q", want, first)
	}
	if got := strings.Count(first, "```"+teamAutopsyFence+"\n"); got != 1 {
		t.Fatalf("autopsy fences: %d, want 1", got)
	}
	if strings.Contains(first, teamfallbackFence) {
		t.Fatalf("first rung must not name the fallback:\n%s", first)
	}

	// Third park (two prior records): both fences land in the ONE
	// comment — the autopsy record plus the fallback decision.
	prior := []reconComment{
		{Body: teamAutopsyWrapped(t, `{"slice":"slice-1","issue":"1041","class":"oversize","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T01:00:00Z"}`)},
		{Body: teamAutopsyWrapped(t, `{"slice":"slice-1","issue":"1041","class":"oversize","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T02:00:00Z"}`)},
		{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))},
	}
	rec, decision, failures, ok = teamAutopsyPlan(prior, "slice-1", "1041", autopsyClassOversize, "e", now)
	if !ok || failures != 3 || decision == nil {
		t.Fatalf("third park: ok %v failures %d decision %+v", ok, failures, decision)
	}
	third := teamAutopsyComment(rec, decision, failures)
	if got := strings.Count(third, "```"+teamfallbackFence+"\n"); got != 1 {
		t.Fatalf("fallback fences on third park: %d, want 1", got)
	}
	if got := strings.Count(third, "```"+teamAutopsyFence+"\n"); got != 1 {
		t.Fatalf("autopsy fences on third park: %d, want 1", got)
	}
	if !strings.Contains(third, "3 failures") {
		t.Fatalf("fallback note missing:\n%s", third)
	}
}

// TestTeamAutopsyRecordMarshal pins the record's canonical key order —
// the fence payload is the ledger format later passes re-read.
func TestTeamAutopsyRecordMarshal(t *testing.T) {
	rec := teamautopsyRecord{
		Slice: "slice-1", Issue: "1041", Class: autopsyClassOversize,
		Next: teamAutopsyNextShrink, Guidance: "narrow it",
		Detail: "the evidence", Time: "2026-12-25T12:00:00Z",
	}
	payload, err := rec.marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	want := `{"slice":"slice-1","issue":"1041","class":"oversize","next":"shrink","guidance":"narrow it","detail":"the evidence","time":"2026-12-25T12:00:00Z"}`
	if string(payload) != want {
		t.Fatalf("payload:\nwant %s\ngot  %s", want, payload)
	}
}

// TestTeamAutopsyMarkerMatchesExpansionBody ties the parser to the
// body teamSliceBody actually renders, end to end: extract the slice
// id and parent the way the park hook will, and confirm the parent the
// parser returns is the parent the expansion wrote.
func TestTeamAutopsyMarkerMatchesExpansionBody(t *testing.T) {
	plan := teamStatusPlan(t, teamStatusPlanJSON)
	body := teamSliceBody(1039, plan.Slices[0], plan, nil)
	slice, parent, ok := teamAutopsyMarkerOf(body)
	if !ok || slice != "slice-1" || parent != 1039 {
		t.Fatalf("expansion body: got (%q, %d, %v)", slice, parent, ok)
	}
}
