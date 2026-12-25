package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #1132: the team-mode opt-in marker routes a marked issue to the
// read-only scout pass. These tests drain issue #42 through the gh and
// opencode stubs under the four arms the route can take — unmarked
// (ordinary PR drain, no team ledger read), eligible draft, ineligible
// draft, no draft at all — and pin the fixture contracts the route
// rides:
//
//   - the claim read is `gh issue view <n> --json body,title`, so the
//     body fixture carries both keys: a bare {"body": ...} fixture
//     reads as the whole issue in the body slot and a one-line body
//     cannot hold the marker line;
//   - the team ledger is `gh api .../comments?per_page=100&page=1`,
//     served from issuecomments-42 — exactly two reads per marked pass
//     (the route read before the session, the episode read after it)
//     and zero for an unmarked issue;
//   - the labels fixture is transactional: the claim edit and the
//     episode relabel both apply to it, so its final content is the
//     episode's relabel verdict — tracker parked, ready requeued,
//     needs-human blocked.
//
// The record payloads are asserted by their JSON, not just by the
// fence name: the next pass's route read machine-parses the newest
// record off the ledger, so a typo in the judgment payload is not
// cosmetic — it is a routing bug.

// teamMarkedBodyFixture is the claim read's body,title fixture for a
// marked issue: the marker as its own body line (the \n is the JSON
// escape, rendered by the jq read), the title carrying the summary the
// body/title jq join must not fuse into the marker line.
const teamMarkedBodyFixture = `{"body":"Do the thing.\nteam-mode: opt-in","title":"Do the thing."}`

// teamLabelsSeed primes the transactional labels fixture with the state
// the issue is claimed from: the ready label the claim edit removes.
const teamLabelsSeed = `{"labels":[{"name":"agent-ready"}]}`

// teamDraftComments serves the comments ledger the route read and the
// episode read see: one comment carrying the draft in a teamplan fence.
// A draft alone routes no verdict — teamRouteOf only reads records — so
// the same fixture serves both reads around the (stubbed, comment-free)
// scout session. The body is %q-escaped like reconSeedComments: the
// plan is itself JSON, so a hand-concatenated fixture embeds its raw
// quotes inside the body string and jq silently serves no comments at
// all.
func teamDraftComments(plan string) string {
	body := "Scout draft.\n\n```teamplan\n" + plan + "\n```\n"
	return fmt.Sprintf(`[{"body":%q}]`, body)
}

func teamReadLabels(t *testing.T, data string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(data, "labels-42"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func teamReadCost(t *testing.T, e *Env) string {
	t.Helper()
	b, err := os.ReadFile(e.CostFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// teamDrainMarked seeds a marked issue #42 with the claim fixtures, the
// labels fixture and the given comments ledger, then drains it once.
// err is asserted here: every arm's pass must end clean or the arm's
// verdict is unreadable.
func teamDrainMarked(t *testing.T, comments string) (string, *Env, string) {
	t.Helper()
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	writeStubData(t, data, "body-42", teamMarkedBodyFixture)
	writeStubData(t, data, "labels-42", teamLabelsSeed)
	writeStubData(t, data, "issuecomments-42", comments)
	e := drainEnv(t, pathDir)
	e.CostFile = filepath.Join(t.TempDir(), "costs.jsonl")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	return data, e, out
}

// teamLedgerReads fetches the gh invocation log and asserts the exact
// number of team ledger reads on the pass.
func teamLedgerReads(t *testing.T, want int) string {
	t.Helper()
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	const teamLedgerRead = "issues/42/comments?per_page=100&page=1"
	if got := strings.Count(ghLog, teamLedgerRead); got != want {
		t.Fatalf("want %d team ledger reads (route + episode), got %d:\n%s", want, got, ghLog)
	}
	return ghLog
}

// TestDrainTeamModeUnmarkedUnchanged is the regression arm: an issue
// without the marker drains the ordinary single-agent path — a session,
// the PR scan, the done line — and the team machinery never engages.
func TestDrainTeamModeUnmarkedUnchanged(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("want the ordinary drain's done line, got:\n%s", out)
	}
	if strings.Contains(out, "team-mode") {
		t.Fatalf("did not want team-mode speech on an unmarked issue, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	// The team ledger is a marked-issue read: neither the route read
	// nor the episode read ever runs on the unmarked path.
	if strings.Contains(ghLog, "issues/42/comments?per_page=100") {
		t.Fatalf("did not want a team ledger read on the unmarked path, got:\n%s", ghLog)
	}
	// And the pass really drained — the PR scan the scout route
	// preempts ran to the end.
	if !strings.Contains(ghLog, "pr list") {
		t.Fatalf("want the PR scan of the ordinary path, got:\n%s", ghLog)
	}
	if got := sessionCount(t); got != 1 {
		t.Fatalf("want exactly one session, got %d", got)
	}
}

// TestBuildScoutPrompt renders the scout's briefing: the issue, the
// repo, the body, the session logbook path and the fenced teamplan
// contract — with every placeholder consumed. The BT escape is the
// backtick the raw template cannot carry.
func TestBuildScoutPrompt(t *testing.T) {
	prompt := buildScoutPrompt(&Env{}, "mlhamel/factory", "42", "Fix the\nwidget.", "20260102-150405")
	for _, want := range []string{
		"issue #42",
		"mlhamel/factory",
		"Fix the\nwidget.",
		".opencode/STATE-42-20260102-150405.md",
		"```teamplan",
		"no commits",
		"Honesty outranks eligibility",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("scout prompt wants %q, got:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "{{") {
		t.Fatalf("every placeholder must render, got a leftover in:\n%s", prompt)
	}
}

// TestDrainTeamModeEligible: an eligible draft parks the issue. The
// session runs once, the episode records the team-verdict judgment
// naming the slices, the relabel moves the claim to tracker and the
// pass records the scout-eligible outcome — no PR work, no reason on
// the record.
func TestDrainTeamModeEligible(t *testing.T) {
	data, e, out := teamDrainMarked(t, teamDraftComments(plan2SlicesJSON))
	if !containsWholeLine(out, "queue: issue #42: team-mode opt-in — routing the read-only team-plan scout") {
		t.Fatalf("want the scout routing line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42: team plan eligible — 2 genuinely disjoint slice(s) — recording the verdict and parking for the team expansion") {
		t.Fatalf("want the eligible line, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("the scout pass preempts the PR flow, got:\n%s", out)
	}
	ghLog := teamLedgerReads(t, 2)
	// The drainer's judgment is the record comment the next pass's
	// route read machine-parses: the eligible judgment under the
	// team-verdict fence, naming the gate's slices.
	for _, want := range []string{"```team-verdict", `"judgment":"eligible"`, `"slices":["s1","s2"]`} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("want the verdict record carrying %q, got:\n%s", want, ghLog)
		}
	}
	// Record before relabel: a refused label write still leaves the
	// verdict on the ledger for the next pass's route read.
	iRecord := strings.Index(ghLog, `"judgment":"eligible"`)
	iRelabel := strings.LastIndex(ghLog, "issue edit 42")
	if iRelabel < 0 || iRecord > iRelabel {
		t.Fatalf("want the verdict record before the last relabel (record %d, edit %d):\n%s", iRecord, iRelabel, ghLog)
	}
	// The episode returns before the PR scan: no PR work happened.
	if strings.Contains(ghLog, "pr create") {
		t.Fatalf("did not want PR work in the scout pass, got:\n%s", ghLog)
	}
	claimed, err := os.ReadFile(filepath.Join(data, "claimed"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(claimed), "42") != 1 {
		t.Fatalf("want exactly one claim of the marked issue, got %q", claimed)
	}
	// The parking relabel lands on tracker alone: the claim's
	// working label came off, the ready seed stays gone.
	if labels := teamReadLabels(t, data); !strings.Contains(labels, `"tracker"`) ||
		strings.Contains(labels, "agent-ready") || strings.Contains(labels, "agent-working") {
		t.Fatalf("want the issue parked on tracker alone, got %s", labels)
	}
	// The episode's one cost record carries the scout-eligible
	// outcome and no fallback reason.
	cost := teamReadCost(t, e)
	if !strings.Contains(cost, `"issue":"42"`) || !strings.Contains(cost, `"kind":"pass"`) ||
		!strings.Contains(cost, `"outcome":"scout-eligible"`) {
		t.Fatalf("want the episode's cost record, got:\n%s", cost)
	}
	if strings.Contains(cost, `"reason"`) {
		t.Fatalf("the eligible record omits the reason, got:\n%s", cost)
	}
	if lines := strings.Count(strings.TrimSuffix(cost, "\n"), "\n") + 1; lines != 1 {
		t.Fatalf("want exactly one cost record, got %d:\n%s", lines, cost)
	}
	if got := sessionCount(t); got != 1 {
		t.Fatalf("want exactly one scout session, got %d", got)
	}
}

// TestDrainTeamModeFallback: a valid plan with one slice is honest
// single-agent work in a team-plan costume. The drainer records the
// team-fallback decision with the gate's reason, requeues the issue on
// the ready label — the next pass drains it single-agent — and the
// outcome names the fallback.
func TestDrainTeamModeFallback(t *testing.T) {
	data, e, out := teamDrainMarked(t, teamDraftComments(plan1SliceJSON))
	if !containsWholeLine(out, "queue: issue #42: team plan not eligible — recording the fallback decision, the issue drains single-agent: team plan carries 1 slice(s); team mode needs at least two genuinely disjoint slices") {
		t.Fatalf("want the fallback line, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("the scout pass preempts the PR flow, got:\n%s", out)
	}
	ghLog := teamLedgerReads(t, 2)
	// The fallback record names the reason and the single-agent path
	// the decision commits to — under the team-fallback fence.
	for _, want := range []string{
		"```team-fallback",
		`"reason":"team plan carries 1 slice(s); team mode needs at least two genuinely disjoint slices"`,
		`"single_agent_path":"normal single-agent drain"`,
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("want the fallback record carrying %q, got:\n%s", want, ghLog)
		}
	}
	if strings.Contains(ghLog, `"judgment":"eligible"`) {
		t.Fatalf("did not want an eligible judgment on a declined gate, got:\n%s", ghLog)
	}
	iRecord := strings.Index(ghLog, "```team-fallback")
	iRelabel := strings.LastIndex(ghLog, "issue edit 42")
	if iRelabel < 0 || iRecord > iRelabel {
		t.Fatalf("want the fallback record before the last relabel (record %d, edit %d):\n%s", iRecord, iRelabel, ghLog)
	}
	if strings.Contains(ghLog, "pr create") {
		t.Fatalf("did not want PR work in the scout pass, got:\n%s", ghLog)
	}
	// The fallback keeps the marker in the body — recorded decision,
	// not an edit — and requeues on the ready label for the single-
	// agent path.
	if labels := teamReadLabels(t, data); !strings.Contains(labels, "agent-ready") ||
		strings.Contains(labels, "agent-working") || strings.Contains(labels, `"tracker"`) {
		t.Fatalf("want the issue requeued on agent-ready, got %s", labels)
	}
	cost := teamReadCost(t, e)
	if !strings.Contains(cost, `"issue":"42"`) || !strings.Contains(cost, `"outcome":"scout-fallback"`) ||
		!strings.Contains(cost, `"reason":"team plan carries 1 slice(s); team mode needs at least two genuinely disjoint slices"`) {
		t.Fatalf("want the fallback cost record with its reason, got:\n%s", cost)
	}
	if lines := strings.Count(strings.TrimSuffix(cost, "\n"), "\n") + 1; lines != 1 {
		t.Fatalf("want exactly one cost record, got %d:\n%s", lines, cost)
	}
	if got := sessionCount(t); got != 1 {
		t.Fatalf("want exactly one scout session, got %d", got)
	}
}

// TestDrainTeamModeNoPlanBlocks: a scout that posts no teamplan fence
// at all cannot be judged — the drainer parks the issue for a human
// with the block comment saying what a human must do, takes the
// needs-human label, and records the scout-empty outcome. No verdict
// record goes up: parking is not a judgment.
func TestDrainTeamModeNoPlanBlocks(t *testing.T) {
	data, e, out := teamDrainMarked(t, "[]")
	if !strings.Contains(out, "queue: issue #42: team-mode scout posted no plan — parking for a human (log: ") {
		t.Fatalf("want the no-plan parking line, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) {
		t.Fatalf("the scout pass preempts the PR flow, got:\n%s", out)
	}
	ghLog := teamLedgerReads(t, 2)
	// The block comment is the episode's one judgment surface, with
	// the two outs a human holds: decompose, or drop the opt-in.
	for _, want := range []string{
		"team-mode scout posted no teamplan draft — a human must either decompose the issue or drop the team-mode opt-in",
	} {
		if !strings.Contains(ghLog, want) {
			t.Fatalf("want the block comment carrying %q, got:\n%s", want, ghLog)
		}
	}
	if strings.Contains(ghLog, "team-verdict") || strings.Contains(ghLog, "team-fallback") {
		t.Fatalf("parking is not a judgment — did not want a record comment, got:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "pr create") {
		t.Fatalf("did not want PR work in the scout pass, got:\n%s", ghLog)
	}
	// The block takes the needs-human label: the claim's working
	// label came off with it.
	if labels := teamReadLabels(t, data); !strings.Contains(labels, "needs-human") ||
		strings.Contains(labels, "agent-working") || strings.Contains(labels, "agent-ready") {
		t.Fatalf("want the issue parked on needs-human, got %s", labels)
	}
	cost := teamReadCost(t, e)
	if !strings.Contains(cost, `"issue":"42"`) || !strings.Contains(cost, `"kind":"pass"`) ||
		!strings.Contains(cost, `"outcome":"scout-empty"`) {
		t.Fatalf("want the scout-empty cost record, got:\n%s", cost)
	}
	if lines := strings.Count(strings.TrimSuffix(cost, "\n"), "\n") + 1; lines != 1 {
		t.Fatalf("want exactly one cost record, got %d:\n%s", lines, cost)
	}
	if got := sessionCount(t); got != 1 {
		t.Fatalf("want exactly one scout session, got %d", got)
	}
}
