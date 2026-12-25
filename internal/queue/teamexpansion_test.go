package queue

// The #1133 team-plan expansion and tracker-guard tests. They drive the
// pickup walk with parent #42 riding the ready collection beside the
// tracker one — the #1041 transient shape whose label churn the read
// models — with the comment ledger standing in for the scout draft and
// the drainer's verdict, and the sub_issues POST leg seeded with the
// created-issue objects the stub answers in order. The stub copy of
// every POST payload (subissue-create-payload-<parent>-<slot>) is what
// the body/title/label assertions read: the child's shape is the
// expansion's contract, not the say-lines.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// teamCommentsLedger renders one comments fixture from the bodies the
// ledger carries, %q-escaped like every comments seeding: the plans are
// themselves JSON, so a hand-concatenated fixture embeds raw quotes and
// jq silently serves no comments at all.
func teamCommentsLedger(bodies ...string) string {
	parts := make([]string, len(bodies))
	for i, b := range bodies {
		parts[i] = fmt.Sprintf(`{"body":%q}`, b)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// teamPlanFenceComment is one ledger comment holding a teamplan fence.
func teamPlanFenceComment(plan string) string {
	return "Scout draft.\n\n```teamplan\n" + plan + "\n```\n"
}

// teamVerdictFenceComment is one ledger comment holding a team-verdict
// fence in the canonical key order.
func teamVerdictFenceComment(judgment string, slices ...string) string {
	quoted := make([]string, len(slices))
	for i, s := range slices {
		quoted[i] = strconv.Quote(s)
	}
	return fmt.Sprintf("Drainer verdict.\n\n```team-verdict\n{\"judgment\":%q,\"slices\":[%s]}\n```\n", judgment, strings.Join(quoted, ","))
}

// teamExpansionFenceComment is one ledger comment carrying the minted
// child numbers, the record a later pass reads instead of re-filing.
func teamExpansionFenceComment(children ...int) string {
	nums := make([]string, len(children))
	for i, n := range children {
		nums[i] = strconv.Itoa(n)
	}
	return fmt.Sprintf("Expansion.\n\n```team-expansion\n{\"children\":[%s]}\n```\n", strings.Join(nums, ","))
}

// teamRefusalFenceComment is one ledger comment carrying the refusal
// record whose presence stops the next pass from re-refusing.
func teamRefusalFenceComment(reason string) string {
	return fmt.Sprintf("Refusal.\n\n```team-refusal\n{\"reason\":%q}\n```\n", reason)
}

// teamFallbackFenceComment is one ledger comment carrying the fallback
// decision the real episode posts — the shape a not-eligible parent
// actually wears.
func teamFallbackFenceComment(reason string) string {
	return fmt.Sprintf("Fallback.\n\n```team-fallback\n{\"reason\":%q,\"single_agent_path\":\"normal single-agent drain\"}\n```\n", reason)
}

// teamTrackerWalk primes the pickup walk with parent #42 carrying the
// tracker label beside the ready one (the #1041 transient), its ledger
// seeded with the given comments, then drains one pass. The pass must
// end clean or the arm's verdict is unreadable. Returns the stub data
// dir, the pass's say-lines and the gh invocation log.
func teamTrackerWalk(t *testing.T, ledger string) (string, string, string) {
	t.Helper()
	return teamTrackerWalkCfg(t, ledger, nil)
}

// teamTrackerWalkCfg is the primed walk with one optional hook run
// before the pass: extra fixture seeding (the sub-issue filing and
// listing fixtures the arms read) or env levers (the GH_STUB_*
// failure levers the fail-safe reads exercise).
func teamTrackerWalkCfg(t *testing.T, ledger string, beforeRun func(t *testing.T, data string)) (string, string, string) {
	t.Helper()
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "rows-tracker", "42\n")
	writeStubData(t, data, "body-42", `{"body":"Team mode parent."}`)
	writeStubData(t, data, "issuecomments-42", ledger)
	if beforeRun != nil {
		beforeRun(t, data)
	}
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	return data, out, ghLog
}

// teamSubIssuePosts counts the pass's POST legs on the parent's
// sub_issues endpoint: every expansion files one slice per leg.
func teamSubIssuePosts(t *testing.T, ghLog string) int {
	t.Helper()
	return strings.Count(ghLog, "issues/42/sub_issues --input")
}

// teamAssertNoExpansion fails the test when the pass POSTed a
// sub-issue: the guard's skip arms must never expand.
func teamAssertNoExpansion(t *testing.T, ghLog string) {
	t.Helper()
	if n := teamSubIssuePosts(t, ghLog); n != 0 {
		t.Fatalf("the pass must never POST a sub-issue, %d POST(s) logged:\n%s", n, ghLog)
	}
}

// teamAssertNoClaim fails the test when the pass claimed anything: the
// tracked parent is not work and no fresh child is claimable — the
// children surface only after triage relabels them.
func teamAssertNoClaim(t *testing.T, data string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(data, "claimed")); !os.IsNotExist(err) {
		t.Fatalf("the tracked parent is not work and the fresh children are not — nothing may claim (err %v)", err)
	}
}

// teamChildPayload parses one recorded POST payload: the exact request
// the walk handed the sub-issues API.
func teamChildPayload(t *testing.T, data, name string) (title, body string, labels []string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, name))
	if err != nil {
		t.Fatalf("the recorded payload %s is missing: %v", name, err)
	}
	var payload struct {
		Title  string   `json:"title"`
		Body   string   `json:"body"`
		Labels []string `json:"labels"`
	}
	if err := json.Unmarshal(b, &payload); err != nil {
		t.Fatalf("payload %s does not parse: %v\n%s", name, err, b)
	}
	return payload.Title, payload.Body, payload.Labels
}

// teamAssertNotWorked is the expanding guard arm's shared tail: no
// claim, no park relabel, no arm-back — a tracked row is never queue
// work. The expansion pass legitimately POSTs sub-issues (filing, not
// work); arms that must stay silent about filing assert
// teamAssertNoExpansion separately.
func teamAssertNotWorked(t *testing.T, data, out string) {
	t.Helper()
	teamAssertNoClaim(t, data)
	if containsFragment(out, "queue: draining issue #42") {
		t.Fatalf("the tracked parent must never claim, got:\n%s", out)
	}
	if containsFragment(out, "held — relabeled") || containsFragment(out, "unblocked — relabeled") {
		t.Fatalf("a tracked row is never parked and never armed back, got:\n%s", out)
	}
}

// The AC1 headline: a parked team plan with an eligible verdict expands
// into one needs-triage sub-issue per slice the first pass the tracker
// guard reaches it — children filed in integration order so every DAG
// edge resolves to an already-minted number, the agent-task template in
// each body, ownership owned and the other slices' paths out of scope,
// and nothing claims: not the parent (tracked) and not the fresh
// children (none are ready — they surface after triage).
func TestRunExpandsValidatedTeamPlanIntoSubIssues(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamVerdictFenceComment("eligible", "s1", "s2"),
	)
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		// The created-issue objects the stub answers in order: the
		// s1 POST mints #11, the s2 POST mints #12.
		writeStubData(t, data, "subissue-create-42", `[{"number":11},{"number":12}]`)
	})

	if !containsWholeLine(out, "queue: issue #42: team expansion: file slice `s1` as sub-issue #11") {
		t.Fatalf("want the s1 file line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42: team expansion: file slice `s2` as sub-issue #12") {
		t.Fatalf("want the s2 file line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42: team plan expanded — 2 slice(s) filed as sub-issue(s) #11, #12 — the parent stays a tracker until they land") {
		t.Fatalf("want the expansion summary line, got:\n%s", out)
	}

	title, body, labels := teamChildPayload(t, data, "subissue-create-payload-42-0")
	if title != "team slice s1: Front" {
		t.Fatalf("want the s1 child title, got %q", title)
	}
	if !reflect.DeepEqual(labels, []string{"needs-triage"}) {
		t.Fatalf("the fresh child carries only the triage label, got %v", labels)
	}
	for _, want := range []string{
		"Team slice `s1` of the validated team plan recorded on #42",
		"## Task",
		"Front.",
		"None.", // s1 has no blockers
		"- [ ] a",
		"the only files or modules in scope: `internal/front`",
		"`internal/back` (slice `s2`)", // the other slice's ownership
	} {
		if !containsFragment(body, want) {
			t.Fatalf("the s1 body must carry %q, got:\n%s", want, body)
		}
	}

	title, body, labels = teamChildPayload(t, data, "subissue-create-payload-42-1")
	if title != "team slice s2: Back" {
		t.Fatalf("want the s2 child title, got %q", title)
	}
	if !reflect.DeepEqual(labels, []string{"needs-triage"}) {
		t.Fatalf("the fresh child carries only the triage label, got %v", labels)
	}
	for _, want := range []string{
		"- Blocked by #11 (slice `s1` lands first — team plan DAG.)",
		"the only files or modules in scope: `internal/back`",
		"`internal/front` (slice `s1`)",
	} {
		if !containsFragment(body, want) {
			t.Fatalf("the s2 body must carry %q, got:\n%s", want, body)
		}
	}

	// The children are filed in integration order — s1 first, so the
	// s2 edge could resolve to a minted number.
	if n := teamSubIssuePosts(t, ghLog); n != 2 {
		t.Fatalf("want exactly 2 sub-issue POSTs, got %d:\n%s", n, ghLog)
	}
	// One comment: the expansion record. Nothing else speaks on the
	// parent — no refusal fence, no block comment.
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 1 {
		t.Fatalf("want exactly 1 comment post (the expansion record), got %d:\n%s", n, ghLog)
	}
	if !containsFragment(ghLog, "team-expansion") {
		t.Fatalf("the expansion record must be posted in its fence, got:\n%s", ghLog)
	}

	// The filed children were the work: the pass still claims nothing
	// and the minted s2 body's DAG edge resolves its own parent #11.
	teamAssertNotWorked(t, data, out)
}

// AC3's tracker guard on a second pass: the expansion fence vouches
// for the minted children and the listing still shows one open — the
// parent is spoken as a team tracker and the pass goes quiet. This is
// also the idempotency proof: the recorded mint is never re-filed.
func TestRunGuardSkipsOpenTeamSlices(t *testing.T) {
	ledger := teamCommentsLedger(teamExpansionFenceComment(11, 12))
	_, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"open"},{"number":12,"state":"closed"}]`)
	})

	if !containsWholeLine(out, "queue: issue #42 skipped — team tracker with open slice sub-issue(s): #11") {
		t.Fatalf("want the open-slices skip line naming only the open child, got:\n%s", out)
	}
	teamAssertNoExpansion(t, ghLog)
}

// AC3's converged parent: every slice landed, the tracker has nothing
// left to gate but still is one — the say-line says so, and the pass
// goes quiet.
func TestRunGuardSkipsTeamSlicesAllLanded(t *testing.T) {
	ledger := teamCommentsLedger(teamExpansionFenceComment(11, 12))
	_, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"closed"},{"number":12,"state":"closed"}]`)
	})

	if !containsWholeLine(out, "queue: issue #42 skipped — team tracker slice sub-issue(s) all landed") {
		t.Fatalf("want the all-landed skip line, got:\n%s", out)
	}
	teamAssertNoExpansion(t, ghLog)
}

// The recovery lane for a mid-expansion failure: children were filed
// (and have since all landed) but no team-expansion fence was ever
// posted, so the plan's never-filed slices are stranded — the guard
// names the gap and defers to a human instead of claiming all landed.
// Re-filing blindly could double-file a slice.
func TestRunGuardSkipsAllLandedWithoutExpansionRecord(t *testing.T) {
	ledger := teamCommentsLedger(teamPlanFenceComment(plan2SlicesJSON))
	_, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "subissues-42",
			`[{"number":11,"state":"closed"}]`)
	})

	if !containsWholeLine(out, "queue: issue #42 skipped — team tracker slice sub-issue(s) all landed, but no team expansion record exists — the plan's remaining slices are stranded (needs a human)") {
		t.Fatalf("want the stranded-slices recovery line, got:\n%s", out)
	}
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 0 {
		t.Fatalf("the recovery lane must stay quiet — no writes, got %d post(s):\n%s", n, ghLog)
	}
	teamAssertNoExpansion(t, ghLog)
}

// An expansion was recorded but the listing is empty: a human detached
// the children — the recorded mint is never re-expanded on top of.
func TestRunGuardSkipsRecordedExpansionWithNoChildren(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamVerdictFenceComment("eligible", "s1", "s2"),
		teamExpansionFenceComment(11, 12),
	)
	_, out, ghLog := teamTrackerWalk(t, ledger)

	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team expansion already recorded, no sub-issue children remain)") {
		t.Fatalf("want the recorded-mint skip line, got:\n%s", out)
	}
	teamAssertNoExpansion(t, ghLog)
}

// AC2's re-validation, leg one: the newest teamplan fence must still
// parse — a degraded or truncated edit refuses the whole expansion and
// parks the parent for a human, with the reason recorded both in the
// refusal fence (the next pass's never-refuse marker) and in the
// blockIssue comment (the human-readable duplicate).
func TestRunRefusesTeamPlanThatDoesNotParse(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment("this is not a plan {"),
		teamVerdictFenceComment("eligible", "s1", "s2"),
	)
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		// The relabel's transactional shape: the parent wears the
		// tracker label beside the ready one, so the park read
		// strips the ready label and adds needs-human in one edit.
		writeStubData(t, data, "labels-42",
			`{"labels":[{"name":"tracker"},{"name":"agent-ready"}]}`)
	})

	if !containsFragment(out, "queue: issue #42: team plan expansion refused — latest team plan fence does not parse") {
		t.Fatalf("want the refusal say-line, got:\n%s", out)
	}
	// The fence posts first, then the block comment: exactly two
	// comment posts on the parent.
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 2 {
		t.Fatalf("want exactly 2 comment posts (refusal fence, block comment), got %d:\n%s", n, ghLog)
	}
	if !containsFragment(ghLog, "team-refusal") {
		t.Fatalf("the refusal record must be posted in its fence, got:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "Queue drainer: blocked — team plan expansion refused") {
		t.Fatalf("the blockIssue park comment must carry the refusal reason, got:\n%s", ghLog)
	}
	// The park relabel: needs-human on, the ready label off, one edit.
	if !containsFragment(ghLog, "issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label needs-human") {
		t.Fatalf("the refused parent must be parked for a human (needs-human relabel), got:\n%s", ghLog)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// AC2's re-validation, leg two: the fence parses but the gate declines
// it — a validator-clean single-slice plan in a team costume refuses
// with the gate's reason, and the parent parks for a human.
func TestRunRefusesTeamPlanTheGateRejects(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan1SliceJSON),
		teamVerdictFenceComment("eligible", "s1"),
	)
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		writeStubData(t, data, "labels-42",
			`{"labels":[{"name":"tracker"},{"name":"agent-ready"}]}`)
	})

	if !containsWholeLine(out, "queue: issue #42: team plan expansion refused — team plan carries 1 slice(s); team mode needs at least two genuinely disjoint slices") {
		t.Fatalf("want the gate refusal say-line, got:\n%s", out)
	}
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 2 {
		t.Fatalf("want exactly 2 comment posts (refusal fence, block comment), got %d:\n%s", n, ghLog)
	}
	if !containsFragment(ghLog, "team-refusal") {
		t.Fatalf("the refusal record must be posted in its fence, got:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "issue edit 42 --repo mlhamel/factory --remove-label agent-ready --add-label needs-human") {
		t.Fatalf("the refused parent must be parked for a human (needs-human relabel), got:\n%s", ghLog)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// A verdict that is not "eligible" never expands: the drainer sent the
// parent single-agent — the plain fail-safe skip, no refusal, no
// expansion, no comment of any kind.
func TestRunSkipsTeamVerdictNotEligible(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamVerdictFenceComment("fallback", "s1", "s2"),
	)
	data, out, ghLog := teamTrackerWalk(t, ledger)

	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team verdict not eligible)") {
		t.Fatalf("want the not-eligible skip line, got:\n%s", out)
	}
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 0 {
		t.Fatalf("a not-eligible parent must not be commented on, got %d post(s):\n%s", n, ghLog)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// A verdict fence that does not parse is no verdict: the fail-safe
// skip keeps the parent to the next pass.
func TestRunSkipsUnparsableTeamVerdict(t *testing.T) {
	// A verdict fence that does not parse is no verdict: the fail-safe
	// skip keeps the parent to the next pass.
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		"Drainer verdict.\n\n```team-verdict\nthis is not a verdict\n```\n",
	)
	data, out, ghLog := teamTrackerWalk(t, ledger)

	if !containsFragment(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team verdict does not parse:") {
		t.Fatalf("want the unparsable-verdict skip line, got:\n%s", out)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// The real fallback-routed shape: a teamplan fence with a fallback
// decision — the parent never carries a team verdict to expand on, so
// the guard's fail-safe read holds it to the next pass.
func TestRunSkipsTeamPlanWithoutVerdict(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamFallbackFenceComment("the gate declined the plan; single-agent path taken"),
	)
	data, out, ghLog := teamTrackerWalk(t, ledger)

	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work (no team verdict recorded)") {
		t.Fatalf("want the no-verdict skip line, got:\n%s", out)
	}
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 0 {
		t.Fatalf("a parent without a verdict must not be commented on, got %d post(s):\n%s", n, ghLog)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// A refused plan is parked by the refusal: the refusal fence's presence
// stops the next pass from re-refusing — the guard speaks only the
// refusal-held line.
func TestRunGuardSkipsRefusedPlan(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment("this is not a plan {"),
		teamVerdictFenceComment("eligible", "s1", "s2"),
		teamRefusalFenceComment("latest team plan fence does not parse: boom"),
	)
	data, out, ghLog := teamTrackerWalk(t, ledger)

	if !containsWholeLine(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team plan expansion was refused; the reason is recorded on the issue)") {
		t.Fatalf("want the refusal-held skip line, got:\n%s", out)
	}
	if n := strings.Count(ghLog, "comment 42 --repo mlhamel/factory"); n != 0 {
		t.Fatalf("a held refusal must never double, got %d post(s):\n%s", n, ghLog)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// An unread comment ledger never gates a decision: the guard speaks the
// fail-safe skip — refusing to decide on unknown ledger state — and the
// next pass re-walks the row.
func TestRunSkipFailsSafeOnLedgerRead(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamVerdictFenceComment("eligible", "s1", "s2"),
	)
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		t.Setenv("GH_STUB_COMMENTS_RC", "1")
	})

	if !containsFragment(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team ledger read failed:") {
		t.Fatalf("want the ledger-read fail-safe skip line, got:\n%s", out)
	}
	if !containsFragment(out, "rate limit exceeded") {
		t.Fatalf("want gh's own failure phrasing carried, got:\n%s", out)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}

// An unread sub-issue listing never gates a decision either: an
// expansion into an unknown child set could double-file a slice, so the
// guard speaks the fail-safe skip and leaves the filing to the next
// pass.
func TestRunSkipFailsSafeOnSubListingRead(t *testing.T) {
	ledger := teamCommentsLedger(
		teamPlanFenceComment(plan2SlicesJSON),
		teamVerdictFenceComment("eligible", "s1", "s2"),
	)
	data, out, ghLog := teamTrackerWalkCfg(t, ledger, func(t *testing.T, data string) {
		t.Setenv("GH_STUB_SUBISSUES_RC", "1")
	})

	if !containsFragment(out, "queue: issue #42 skipped — tracker-labeled, not queue work (team sub-issue read failed:") {
		t.Fatalf("want the listing-read fail-safe skip line, got:\n%s", out)
	}
	if !containsFragment(out, "rate limit exceeded") {
		t.Fatalf("want gh's own failure phrasing carried, got:\n%s", out)
	}
	teamAssertNotWorked(t, data, out)
	teamAssertNoExpansion(t, ghLog)
}
