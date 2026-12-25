package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/teamplan"
)

// #1134: a tracker whose comments carry an eligible team verdict plus a
// parseable team plan renders as a team tracker — the roles, who acts
// next, one line per slice with the state its matched sub-issue sits
// in. This file pins the state mapping, the next-actor precedence, the
// degrade-to-plain-tracker contract (any detection miss renders the
// plain #1109 marker) and the exact bytes both surfaces print.

// teamStatusPlanJSON is the plan fixture the detection consumes: two
// slices, a scout, a planner-integrator and a worker, integration
// order slice-1 then slice-2 — the teamplan validPlan shape, wrapped as
// the fence payload the scout drafts on the ledger.
const teamStatusPlanJSON = `{"roles":[{"role":"scout","agent":"scout-1","note":""},` +
	`{"role":"planner-integrator","agent":"integrator-1","note":""},` +
	`{"role":"worker","agent":"worker-1","note":""}],` +
	`"slices":[{"id":"slice-1","title":"Queue drain slice","owns":["internal/one"],` +
	`"acceptance":["make test-go PKG=./internal/one is green"],"blocked_by":[]},` +
	`{"id":"slice-2","title":"Status display slice","owns":["internal/two"],` +
	`"acceptance":["make test-go PKG=./internal/two is green"],"blocked_by":["slice-1"]}],` +
	`"frozen_interfaces":[],"integration_order":["slice-1","slice-2"],` +
	`"stop_conditions":["a second conflict on the same file","wall time past the single-agent baseline"]}`

// teamStatusVerdictEligible is the drainer's posted judgment fence.
const teamStatusVerdictEligible = `{"judgment":"eligible","slices":["slice-1","slice-2"]}`

// teamStatusComments builds an issues-comments fixture from one
// teamplan fence body and one team-verdict fence body — the ledger the
// detection reads, %q-escaped per teamDraftComments (a hand-built
// fixture must embed the raw JSON fence inside the body string).
func teamStatusComments(plan, verdict string) string {
	draft := "Scout draft.\n\n```teamplan\n" + plan + "\n```\n"
	record := "Team verdict.\n\n```team-verdict\n" + verdict + "\n```\n"
	return fmt.Sprintf(`[{"body":%q},{"body":%q}]`, draft, record)
}

// teamStatusPlan parses the plan fixture or fails the test.
func teamStatusPlan(t *testing.T, raw string) teamplan.Plan {
	t.Helper()
	plan, err := teamplan.ParsePlan([]byte(raw))
	if err != nil {
		t.Fatalf("fixture plan does not parse: %v", err)
	}
	return plan
}

// teamStatusLabels is the resolved-queue-label view of the env the
// state map reads — the default label names, as defaultLabels spells
// them.
func teamStatusLabels(e *Env) teamLabelNames { return teamLabelNamesOf(e) }

func teamStatusEnv() *Env {
	return &Env{Repo: "mlhamel/factory", LogDir: os.TempDir(), Labels: defaultLabels}
}

// TestTeamTrackerViewDegrades: every detection miss — no ledger, no
// fences, an ineligible or unparseable verdict, a missing or
// unparseable plan, an unterminated fence — degrades to the plain
// tracker render.
func TestTeamTrackerViewDegrades(t *testing.T) {
	labels := teamStatusLabels(teamStatusEnv())
	children := trackerChildren{total: 2, nodes: []ghSubState{
		teamStatusChild(1041, "slice-1 drain", "OPEN", "", "agent-ready"),
	}}
	fenced := func(info, payload string) string { return "```" + info + "\n" + payload + "\n```\n" }
	cases := []struct {
		name     string
		comments []reconComment
	}{
		{"no comments", nil},
		{"comment without fences", []reconComment{{Body: "plain words only\n"}}},
		{"plan without verdict", []reconComment{{Body: fenced("teamplan", teamStatusPlanJSON)}}},
		{"ineligible verdict", []reconComment{
			{Body: fenced("teamplan", teamStatusPlanJSON)},
			{Body: fenced("team-verdict", `{"judgment":"ineligible","slices":[]}`)},
		}},
		{"unparseable verdict", []reconComment{
			{Body: fenced("teamverdict-ignored", teamStatusPlanJSON)},
			{Body: fenced("team-verdict", "{broken")},
			{Body: fenced("teamplan", teamStatusPlanJSON)},
		}},
		{"unparseable plan", []reconComment{
			{Body: fenced("team-verdict", teamStatusVerdictEligible)},
			{Body: fenced("teamplan", "{broken")},
		}},
		{"unterminated plan fence", []reconComment{
			{Body: fenced("team-verdict", teamStatusVerdictEligible)},
			{Body: "```teamplan\n" + teamStatusPlanJSON + "\n"},
		}},
	}
	for _, c := range cases {
		if _, ok := teamTrackerView(c.comments, children, labels); ok {
			t.Fatalf("%s: must degrade to plain tracker", c.name)
		}
	}
}

// TestTeamSliceStates pins the label→state map: needs-human outranks
// working, working outranks the parked states, a body naming
// blocked-by parks the child like the blocked label, done and CLOSED
// both land done, and an open child with none of the queue labels
// renders ready (pending is only for slices no child matches).
func TestTeamSliceStates(t *testing.T) {
	labels := teamStatusLabels(teamStatusEnv())
	cases := []struct {
		name  string
		child ghSubState
		want  string
	}{
		{"needs-human outranks working", teamStatusChild(1, "s", "OPEN", "", "agent-working", "needs-human"), teamSliceFailed},
		{"working claim", teamStatusChild(1, "s", "OPEN", "", "agent-working"), teamSliceRunning},
		{"blocked label", teamStatusChild(1, "s", "OPEN", "", "agent-blocked"), teamSliceBlocked},
		{"body blocked-by edge", teamStatusChild(1, "s", "OPEN", "Blocked by #1000\n", "agent-ready"), teamSliceBlocked},
		{"done label", teamStatusChild(1, "s", "OPEN", "", "agent-done"), teamSliceDone},
		{"closed child", teamStatusChild(1, "s", "CLOSED", "", "agent-ready"), teamSliceDone},
		{"ready label", teamStatusChild(1, "s", "OPEN", "", "agent-ready"), teamSliceReady},
		{"open unlabeled child", teamStatusChild(1, "s", "OPEN", ""), teamSliceReady},
	}
	for _, c := range cases {
		if got := teamChildState(c.child, labels); got != c.want {
			t.Fatalf("%s: want %s got %s", c.name, c.want, got)
		}
	}
}

// TestTeamTrackerViewOf pins the view derivation: children match by
// slice-id-in-title then exact slice title, a matched child is out for
// the later slices, and the next actor follows the display precedence.
func TestTeamTrackerViewOf(t *testing.T) {
	labels := teamStatusLabels(teamStatusEnv())

	readyChild := teamStatusChild(1041, "slice-1 drain", "OPEN", "", "agent-ready")
	runningChild := teamStatusChild(1042, "status: slice-2 in flight", "OPEN", "", "agent-working")

	// Running beats every other state in this ledger: the worker of the
	// running slice acts next, plain action.
	st := teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{total: 2, nodes: []ghSubState{readyChild, runningChild}}, labels)
	if want := "worker slice-2 (#1042)"; st.actor != want {
		t.Fatalf("running actor: want %q got %q", want, st.actor)
	}
	if st.action != "" {
		t.Fatalf("running action: want empty got %q", st.action)
	}
	if got, want := st.countsText(), "1 running · 1 ready"; got != want {
		t.Fatalf("running counts: want %q got %q", want, got)
	}

	// A failed child outranks a running one and names the repair.
	failed := teamStatusChild(1043, "slice-1 drain", "OPEN", "", "agent-working", "needs-human")
	st = teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{total: 2, nodes: []ghSubState{failed, runningChild}}, labels)
	if st.actor != "worker slice-1 (#1043)" || st.action != "repair" {
		t.Fatalf("failed actor/action: got %q / %q", st.actor, st.action)
	}
	if got, want := st.countsText(), "1 running · 1 failed"; got != want {
		t.Fatalf("failed counts: want %q got %q", want, got)
	}

	// Everything done: the planner-integrator assembles.
	done1 := teamStatusChild(1041, "slice-1 drain", "CLOSED", "", "agent-done")
	done2 := teamStatusChild(1042, "status: slice-2 in flight", "CLOSED", "", "agent-done")
	st = teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{closed: 2, total: 2, nodes: []ghSubState{done1, done2}}, labels)
	if st.actor != "planner-integrator" || st.action != "assemble" {
		t.Fatalf("done actor/action: got %q / %q", st.actor, st.action)
	}
	if got, want := st.countsText(), "2 done"; got != want {
		t.Fatalf("done counts: want %q got %q", want, got)
	}

	// A blocked child with a body edge: the wait names the edge and its
	// worker waits on it — the actor keeps the matched number like the
	// ready and running branches.
	blocked := teamStatusChild(1044, "slice-2 parked", "OPEN", "Blocked by #1041\n", "agent-blocked")
	only := teamStatusPlan(t, strings.Replace(teamStatusPlanJSON,
		`"integration_order":["slice-1","slice-2"]`, `"integration_order":["slice-2","slice-1"]`, 1))
	st = teamTrackerViewOf(only, trackerChildren{total: 1, nodes: []ghSubState{blocked}}, labels)
	if st.actor != "worker slice-2 (#1044)" || st.action != "waiting on #1041" {
		t.Fatalf("blocked actor/action: got %q / %q", st.actor, st.action)
	}

	// A blocked child without a body edge waits on the plan's own
	// blocked_by ids.
	planBlocked := teamStatusChild(1045, "slice-2 parked", "OPEN", "", "agent-blocked")
	st = teamTrackerViewOf(only, trackerChildren{total: 1, nodes: []ghSubState{planBlocked}}, labels)
	if st.action != "waiting on slice-1" {
		t.Fatalf("plan-edge wait: got %q", st.action)
	}

	// Nothing expanded under the plan: the planner-integrator expands.
	st = teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON), trackerChildren{}, labels)
	if st.actor != "planner-integrator" || st.action != "expand plan into worker slices" {
		t.Fatalf("empty actor/action: got %q / %q", st.actor, st.action)
	}
	if got, want := st.countsText(), "2 pending"; got != want {
		t.Fatalf("empty counts: want %q got %q", want, got)
	}

	// Children exist but none matches: pending leftovers await the
	// planner's remaining expansion (a total > 0 skips the expand
	// branch).
	st = teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{total: 1, nodes: []ghSubState{teamStatusChild(1099, "an unrelated child", "OPEN", "")}}, labels)
	if st.actor != "planner-integrator" || st.action != "expand remaining slices" {
		t.Fatalf("pending actor/action: got %q / %q", st.actor, st.action)
	}
	if got, want := st.countsText(), "2 pending"; got != want {
		t.Fatalf("pending counts: want %q got %q", want, got)
	}
}

// TestTeamMatchChildUsedSet: a child matched by an earlier slice is out
// for the later ones, so two slices never render the same child; a
// second pass matches the exact slice title.
func TestTeamMatchChildUsedSet(t *testing.T) {
	labels := teamStatusLabels(teamStatusEnv())
	plan := teamStatusPlan(t, teamStatusPlanJSON)
	// One child only: slice-1 claims the id match, slice-2 goes pending
	// even though the child title also carries "slice-2" — first come,
	// first served.
	child := teamStatusChild(1050, "slice-1 covers slice-2", "OPEN", "", "agent-ready")
	st := teamTrackerViewOf(plan, trackerChildren{total: 1, nodes: []ghSubState{child}}, labels)
	if st.slices[0].number != 1050 || st.slices[0].state != teamSliceReady {
		t.Fatalf("first slice: got %+v", st.slices[0])
	}
	if st.slices[1].number != 0 || st.slices[1].state != teamSlicePending {
		t.Fatalf("second slice: got %+v", st.slices[1])
	}

	// The exact-title second pass: a child titled exactly "Status
	// display slice" matches slice-2 when the id pass misses.
	titled := teamStatusChild(1051, "Status display slice", "OPEN", "", "agent-ready")
	st = teamTrackerViewOf(plan, trackerChildren{total: 1, nodes: []ghSubState{titled}}, labels)
	if st.slices[0].number != 0 || st.slices[1].number != 1051 {
		t.Fatalf("title match: got %+v / %+v", st.slices[0], st.slices[1])
	}
}

// TestTeamStatusListDetail pins the list surface's team blocks in the
// zero palette (codes off — bytes plain) and under the full HUD.
func TestTeamStatusListDetail(t *testing.T) {
	e := teamStatusEnv()
	readyChild := teamStatusChild(1041, "slice-1 drain", "OPEN", "", "agent-ready")
	blockedChild := teamStatusChild(1044, "slice-2 parked", "OPEN", "Blocked by #1041\n", "agent-blocked")
	st := teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{total: 2, nodes: []ghSubState{readyChild, blockedChild}}, teamStatusLabels(e))

	want := "    🧩 tracker · team · next: worker slice-1 (#1041) · 1 ready · 1 blocked\n" +
		"      roles: scout scout-1 · planner-integrator integrator-1 · worker worker-1\n" +
		"      #1041 slice-1 — ready\n" +
		"      #1044 slice-2 — blocked · waiting on #1041\n"
	if got := st.listDetail(e, "🧩"); got != want {
		t.Fatalf("zero palette detail:\nwant:\n%s\ngot:\n%s", want, got)
	}

	// The full palette colors the same lines: the actor in the accent,
	// the blocked state in the cuivre, the meta dimmed.
	pe := teamStatusEnv()
	pe.HUD = fullHUD(t)
	got := st.listDetail(pe, "🧩")
	p := pe.HUD
	if !strings.Contains(got, p.Accent+"worker slice-1 (#1041)"+p.Reset) {
		t.Fatalf("accent actor missing:\n%s", got)
	}
	if !strings.Contains(got, p.Cuivre+"blocked"+p.Reset) {
		t.Fatalf("cuivre blocked state missing:\n%s", got)
	}
	if !strings.Contains(got, p.Fer+"· waiting on #1041"+p.Reset) {
		t.Fatalf("dim wait missing:\n%s", got)
	}
}

// TestTeamStatusLine pins the status surface's team line: the head
// dimmed, the actor in the accent, the action and counts dimmed after.
func TestTeamStatusLine(t *testing.T) {
	e := teamStatusEnv()
	done1 := teamStatusChild(1041, "slice-1 drain", "CLOSED", "", "agent-done")
	done2 := teamStatusChild(1042, "status: slice-2", "CLOSED", "", "agent-done")
	st := teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{closed: 2, total: 2, nodes: []ghSubState{done1, done2}}, teamStatusLabels(e))

	want := "queue: #1039 — team tracker · next: planner-integrator · assemble · 2 done"
	if got := st.statusLine(e, "1039"); got != want {
		t.Fatalf("zero palette status line:\nwant %q\ngot  %q", want, got)
	}

	pe := teamStatusEnv()
	pe.HUD = fullHUD(t)
	p := pe.HUD
	got := st.statusLine(pe, "1039")
	if !strings.Contains(got, p.Fer+"queue: #1039 — team tracker · next: "+p.Reset) {
		t.Fatalf("dim head missing:\n%s", got)
	}
	if !strings.Contains(got, p.Accent+"planner-integrator"+p.Reset) {
		t.Fatalf("accent actor missing:\n%s", got)
	}
	if !strings.Contains(got, p.Fer+" · assemble · 2 done"+p.Reset) {
		t.Fatalf("dim tail missing:\n%s", got)
	}
}

// TestTeamStatusListRowTracker pins the listRow tracker case: the team
// view renders the team block, the plain renders stay byte-identical.
func TestTeamStatusListRowTracker(t *testing.T) {
	e := teamStatusEnv()
	issue := ghIssue{Number: 1039, Title: "track"}
	readyChild := teamStatusChild(1041, "slice-1 drain", "OPEN", "", "agent-ready")
	st := teamTrackerViewOf(teamStatusPlan(t, teamStatusPlanJSON),
		trackerChildren{total: 1, nodes: []ghSubState{readyChild}}, teamStatusLabels(e))

	got := listRow(e, "tracker", "🧩", issue, labeledSinceIndex{}, nil, nil, nil,
		map[int]teamTrackerStatus{1039: st})
	want := "  #1039 track\n" +
		"    🧩 tracker · team · next: worker slice-1 (#1041) · 1 ready · 1 pending\n" +
		"      roles: scout scout-1 · planner-integrator integrator-1 · worker worker-1\n" +
		"      #1041 slice-1 — ready\n" +
		"      slice-2 — pending · awaits expansion\n"
	if got != want {
		t.Fatalf("team row:\nwant:\n%s\ngot:\n%s", want, got)
	}

	// No team entry: the #1109 wait line and the bare marker stay
	// exactly as before #1134.
	kids := map[int]trackerChildren{1039: {closed: 1, total: 2}}
	got = listRow(e, "tracker", "🧩", issue, labeledSinceIndex{}, nil, nil, kids, nil)
	want = "  #1039 track\n" +
		"    🧩 tracker · waiting on open children (1/2 closed)\n"
	if got != want {
		t.Fatalf("plain wait row:\nwant:\n%s\ngot:\n%s", want, got)
	}
	got = listRow(e, "tracker", "🧩", issue, labeledSinceIndex{}, nil, nil, nil, nil)
	if got != "  #1039 track\n    🧩 tracker\n" {
		t.Fatalf("bare marker changed: %q", got)
	}
}

// TestTeamStatusTrackerLines pins the status surface's tracker render:
// the tracker whose inline ledger + children page make it a team prints
// its team line, a tracker whose inline entry zero-decodes (no ledger,
// no children) and a tracker with no entry keep the plain marker. The
// batched snapshot hands the data over — the render runs no gh call.
func TestTeamStatusTrackerLines(t *testing.T) {
	e := teamStatusEnv()
	var ledger []reconComment
	if err := json.Unmarshal([]byte(teamStatusComments(teamStatusPlanJSON, teamStatusVerdictEligible)), &ledger); err != nil {
		t.Fatalf("fixture ledger does not decode: %v", err)
	}
	kids := map[int]trackerChildren{
		1039: {
			total:    1,
			nodes:    []ghSubState{teamStatusChild(1041, "slice-1 drain", "OPEN", "", "agent-working")},
			comments: ledger,
		},
		1040: {},
	}
	lines := teamStatusTrackerLines(e, []string{"1039", "1040", "1041"}, kids)
	want := []string{
		"queue: #1039 — team tracker · next: worker slice-1 (#1041) · 1 running · 1 pending",
		"queue: #1040 — tracker",
		"queue: #1041 — tracker",
	}
	if len(lines) != len(want) {
		t.Fatalf("line count: want %d got %d\n%s", len(want), len(lines), strings.Join(lines, "\n"))
	}
	for i, w := range want {
		if lines[i] != w {
			t.Fatalf("line %d:\nwant %q\ngot  %q", i, w, lines[i])
		}
	}
}

// TestTeamStatusCommentsFixtureJSON pins the e2e fixture builder: its
// fence bodies must survive the JSON round trip with the raw inner
// quotes intact, the way teamComments decodes them.
func TestTeamStatusCommentsFixtureJSON(t *testing.T) {
	out := teamStatusComments(teamStatusPlanJSON, teamStatusVerdictEligible)
	var ledger []reconComment
	if err := json.Unmarshal([]byte(out), &ledger); err != nil {
		t.Fatalf("comments fixture does not decode: %v", err)
	}
	if len(ledger) != 2 {
		t.Fatalf("want 2 comment bodies, got %d", len(ledger))
	}
	if !strings.Contains(ledger[0].Body, "```teamplan\n") {
		t.Fatalf("draft body lost the plan fence: %q", ledger[0].Body)
	}
	payload, ok := lastFenced(ledger, "teamplan")
	if !ok {
		t.Fatalf("round-tripped ledger lost the teamplan fence")
	}
	if _, err := teamplan.ParsePlan([]byte(payload)); err != nil {
		t.Fatalf("round-tripped plan does not parse: %v", err)
	}
}

// teamStatusChild builds one scanned sub-issue row with its labels.
func teamStatusChild(n int, title, state, body string, labels ...string) ghSubState {
	c := ghSubState{Number: n, Title: title, State: state, Body: body}
	for _, l := range labels {
		c.Labels.Nodes = append(c.Labels.Nodes, ghLabel{Name: l})
	}
	return c
}

// teamAutopsyLedger builds the comment fixture the annotation reads:
// the eligible ledger plus one autopsy record per line in payloads.
func teamAutopsyLedger(t *testing.T, payloads ...string) []reconComment {
	t.Helper()
	out := []reconComment{
		{Body: fenceRecord(teamplanFence, []byte(teamStatusPlanJSON))},
		{Body: fenceRecord(teamverdictFence, []byte(teamStatusVerdictEligible))},
	}
	for i, p := range payloads {
		out = append(out, reconComment{Body: fmt.Sprintf("autopsy %d\n\n", i+1) + fenceRecord(teamAutopsyFence, []byte(p))})
	}
	return out
}

// TestTeamAutopsyAnnotation pins the #1136 display post-processing: a
// failed slice whose ledger carries an autopsy record names the class
// and the one next action; a slice blocked on that failed slice's
// child names the blocking reason; a ledger without autopsy records
// annotates nothing.
func TestTeamAutopsyAnnotation(t *testing.T) {
	e := teamStatusEnv()
	labels := teamStatusLabels(e)
	ledger := teamAutopsyLedger(t,
		`{"slice":"slice-1","issue":"1041","class":"implementation","next":"shrink","guidance":"narrow this slice so one pass can land it","detail":"evidence","time":"2026-12-25T00:00:00Z"}`)
	plan := teamStatusPlan(t, teamStatusPlanJSON)

	failed := teamStatusChild(1041, "slice-1 drain", "OPEN", "", "needs-human")
	blocked := teamStatusChild(1044, "slice-2 parked", "OPEN", "Blocked by #1041\n", "agent-blocked")
	st := annotateTeamAutopsy(teamTrackerViewOf(plan,
		trackerChildren{total: 2, nodes: []ghSubState{failed, blocked}}, labels), ledger)

	if st.slices[0].note != "autopsy: class "+autopsyClassImplementation+" · next: "+teamAutopsyNextShrink {
		t.Fatalf("failed slice note: %q", st.slices[0].note)
	}
	if st.slices[1].note != "blocked by #1041 — failed with "+autopsyClassImplementation+" · next: "+teamAutopsyNextShrink {
		t.Fatalf("blocked slice note: %q", st.slices[1].note)
	}

	// The newest record per slice wins.
	newest := teamAutopsyLedger(t,
		`{"slice":"slice-1","issue":"1041","class":"implementation","next":"retry-differently","guidance":"g","detail":"d","time":"2026-12-25T00:00:00Z"}`,
		`{"slice":"slice-1","issue":"1041","class":"needs-human stop","next":"single-agent fallback","guidance":"g","detail":"d","time":"2026-12-25T01:00:00Z"}`)
	st = annotateTeamAutopsy(teamTrackerViewOf(plan,
		trackerChildren{total: 1, nodes: []ghSubState{failed}}, labels), newest)
	if st.slices[0].note != "autopsy: class "+autopsyClassNeedsHumanStop+" · next: "+teamAutopsyNextFallback {
		t.Fatalf("newest record must win: %q", st.slices[0].note)
	}

	// A ledger without autopsy records annotates nothing — and the
	// view is unchanged, bytes and all.
	bare := teamTrackerViewOf(plan, trackerChildren{total: 1, nodes: []ghSubState{failed}}, labels)
	same := annotateTeamAutopsy(teamTrackerViewOf(plan, trackerChildren{total: 1, nodes: []ghSubState{failed}}, labels), ledger[:2])
	if bare.slices[0].note != "" || same.slices[0].note != "" {
		t.Fatalf("no-record view annotated: %q / %q", bare.slices[0].note, same.slices[0].note)
	}

	// An eligible-but-failed slice the records don't name also stays
	// bare: annotations key on the record's slice id.
	other := teamAutopsyLedger(t, `{"slice":"slice-9","issue":"1041","class":"oversize","next":"shrink","guidance":"g","detail":"d","time":"2026-12-25T00:00:00Z"}`)
	st = annotateTeamAutopsy(teamTrackerViewOf(plan, trackerChildren{total: 1, nodes: []ghSubState{failed}}, labels), other)
	if st.slices[0].note != "" {
		t.Fatalf("unrelated record annotated: %q", st.slices[0].note)
	}
}

// TestTeamAutopsyListDetail pins the rendered bytes the annotation
// adds: the note clause appended to the failed slice's line and to the
// blocked slice's line, in the zero palette.
func TestTeamAutopsyListDetail(t *testing.T) {
	e := teamStatusEnv()
	labels := teamStatusLabels(e)
	ledger := teamAutopsyLedger(t,
		`{"slice":"slice-1","issue":"1041","class":"implementation","next":"shrink","guidance":"narrow this slice so one pass can land it","detail":"evidence","time":"2026-12-25T00:00:00Z"}`)
	plan := teamStatusPlan(t, teamStatusPlanJSON)
	failed := teamStatusChild(1041, "slice-1 drain", "OPEN", "", "needs-human")
	blocked := teamStatusChild(1044, "slice-2 parked", "OPEN", "Blocked by #1041\n", "agent-blocked")
	st := annotateTeamAutopsy(teamTrackerViewOf(plan,
		trackerChildren{total: 2, nodes: []ghSubState{failed, blocked}}, labels), ledger)

	want := "    🧩 tracker · team · next: worker slice-1 (#1041) · repair · 1 blocked · 1 failed\n" +
		"      roles: scout scout-1 · planner-integrator integrator-1 · worker worker-1\n" +
		"      #1041 slice-1 — failed · autopsy: class implementation · next: shrink\n" +
		"      #1044 slice-2 — blocked · waiting on #1041 · blocked by #1041 — failed with implementation · next: shrink\n"
	if got := st.listDetail(e, "🧩"); got != want {
		t.Fatalf("annotated detail:\nwant:\n%s\ngot:\n%s", want, got)
	}
}
