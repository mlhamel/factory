package queue

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
)

func TestListFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	writeStubData(t, data, "rows-agent-working", "#41 ship the thing\n")
	writeStubData(t, data, "rows-agent-ready", "#45 armed the thing\n")
	writeStubData(t, data, "rows-agent-done", "#42 landed the thing\n")
	writeStubData(t, data, "rows-needs-human", "#43 broken thing\n#44 very broken\n")
	// #1042: one tracker parent buckets only to the tracker section —
	// the row above carries no progress machinery, no timeline fetch.
	writeStubData(t, data, "rows-tracker", "#1039 track the waves\n")
	// The batched graphql timeline fixtures (#447, #500): per-issue
	// `label timestamp` pairs the stub folds into the i<N> envelope,
	// plus one JSON pull-request object per gqlpr-<N> line for the
	// done rows. #43 carries none — like its REST timeline — so the
	// row falls back to the log mtime.
	writeStubData(t, data, "gqlpr-42", `{"url":"https://github.com/mlhamel/factory/pull/99","state":"MERGED","createdAt":"2026-11-30T14:30:00Z","mergedAt":"2026-12-01T09:00:01Z"}`+"\n")
	writeStubData(t, data, "gqltimeline-43", "")
	writeStubData(t, data, "gqltimeline-44", "needs-human 2026-11-28T18:00:00Z\nneeds-human 2026-11-29T23:05:00Z\n")
	writeStubData(t, data, "gqltimeline-45", "agent-ready 2026-12-06T22:10:00Z\n")
	writeStubData(t, data, "body-41", "- [x] plan it\n- [ ] ship it\n")
	writeStubData(t, data, "body-42", "- [x] plan it\n- [x] ship it\n")
	writeStubData(t, data, "body-43", "- [x] fix it\n- [ ] verify it\n")
	writeStubData(t, data, "body-44", "plain prose — no acceptance criteria here\n")
	writeStubData(t, data, "body-45", "- [ ] plan it\n- [ ] ship it\n")

	mtime := time.Date(2026, 11, 30, 10, 20, 3, 0, time.UTC)
	log41 := writeLogFile(t, logDir, "issue-41-20261130-101500.log", mtime)
	log43 := writeLogFile(t, logDir, "issue-43-20261129-093000-review.log", mtime)

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   logDir,
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	want := "factory list (mlhamel/factory)\n" +
		"agent-working (1)\n" +
		"  #41 ship the thing\n" +
		"    🔄 since 2026-11-30 10:15 · 50% (1/2 criteria) · log " + log41 + "\n" +
		"agent-ready (1)\n" +
		"  #45 armed the thing\n" +
		"    🟢 armed 2026-12-06 22:10 · 0% (0/2 criteria) · log -\n" +
		"agent-blocked (0)\n" +
		"  none\n" +
		"agent-done (1)\n" +
		"  #42 landed the thing\n" +
		"    ✅ since unknown · done 2026-11-30 14:30 · 100% (2/2 criteria) · log -\n" +
		"needs-human (2)\n" +
		"  #43 broken thing\n" +
		"    ❌ since 2026-11-29 09:30 · broken 2026-11-30 10:20 · 50% (1/2 criteria) · log " + log43 + "\n" +
		"  #44 very broken\n" +
		"    ❌ since unknown · broken 2026-11-29 23:05 · n/a · log -\n" +
		"human-verification (0)\n" +
		"  none\n" +
		"tracker (1)\n" +
		"  #1039 track the waves\n" +
		"    🧩 tracker\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	// The batched graphql calls: the timeline batch (#447, #500) — an
	// alias per shown issue, human/ready windows collected ready rows
	// first, then human, then the done rows' linked-PR windows — and
	// the tracker's children scan (#1109), one subIssues alias per
	// tracker row. No per-row REST timelines or `gh pr list` searches
	// left in the list path.
	wantQ := "gh api graphql -f query=" + listTimelineQuery("mlhamel/factory", []int{45, 43, 44}, []int{42})
	// The children scan builds its document inline (listTrackerChildren,
	// no builder fn to pin) — the want line below is the literal.
	wantKidsQ := `gh api graphql -f query={ repository(owner: "mlhamel", name: "factory") { i1039: issue(number: 1039) { subIssues(first: 50) { totalCount nodes { number title state body labels(first: 20) { nodes { name } } } } comments(last: 50) { nodes { body } } } } }`
	for _, wantLine := range []string{
		"gh issue list --repo mlhamel/factory --state open --limit 1000 --json number,title,labels,body",
		wantQ,
		wantKidsQ,
	} {
		if !containsWholeLine(invocations, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
		}
	}
	if got := strings.Count(invocations, "gh issue list"); got != 1 {
		t.Fatalf("want exactly 1 gh issue list invocation, got %d; log:\n%s", got, invocations)
	}
	if got := strings.Count(invocations, "gh api graphql"); got != 2 {
		t.Fatalf("want exactly 2 batched gh api graphql invocations (timeline + tracker children), got %d; log:\n%s", got, invocations)
	}
	if strings.Contains(invocations, "/timeline") {
		t.Fatalf("list path still calls per-row REST timelines; log:\n%s", invocations)
	}
	if strings.Contains(invocations, "gh pr list") {
		t.Fatalf("list path still calls per-row gh pr list searches; log:\n%s", invocations)
	}
}

// #1109 state 3: the gate row is the owner's wait — the 🔒 annotation,
// never the ready machinery: no "armed" wording, no drainable hints,
// and the row is collected outside the timeline windows (no batched
// graphql call at all).
func TestListGateRowWaitingOnOwner(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeStubData(t, data, "rows-human-verification", "#1043 await the owner\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	want := "factory list (mlhamel/factory)\n" +
		"agent-working (0)\n  none\n" +
		"agent-ready (0)\n  none\n" +
		"agent-blocked (0)\n  none\n" +
		"agent-done (0)\n  none\n" +
		"needs-human (0)\n  none\n" +
		"human-verification (1)\n" +
		"  #1043 await the owner\n" +
		"    🔒 gate · waiting on owner\n" +
		"tracker (0)\n  none\n"
	if out != want {
		t.Fatalf("gate row render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if strings.Contains(out, "armed") {
		t.Fatalf("gate row must never carry the drainable armed machinery; out:\n%s", out)
	}
	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	if got := strings.Count(invocations, "gh issue list"); got != 1 {
		t.Fatalf("want exactly 1 gh issue list invocation, got %d; log:\n%s", got, invocations)
	}
	if got := strings.Count(invocations, "gh api graphql"); got != 0 {
		t.Fatalf("gate rows sit outside the timeline windows — want 0 graphql calls, got %d; log:\n%s", got, invocations)
	}
}

// #1109 state 2: an open tracker parent waits on its open agent
// children — one batched subIssues scan over the tracker rows
// suffices the bare #1042 marker with the closed/total wait.
func TestListTrackerWaitingOnOpenChildren(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeStubData(t, data, "rows-tracker", "#1039 track the waves\n")
	writeStubData(t, data, "gqltree-1039", `{"subIssues":{"totalCount":2,"nodes":[{"state":"CLOSED"},{"state":"OPEN"}]}}`)

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	want := "factory list (mlhamel/factory)\n" +
		"agent-working (0)\n  none\n" +
		"agent-ready (0)\n  none\n" +
		"agent-blocked (0)\n  none\n" +
		"agent-done (0)\n  none\n" +
		"needs-human (0)\n  none\n" +
		"human-verification (0)\n  none\n" +
		"tracker (1)\n" +
		"  #1039 track the waves\n" +
		"    🧩 tracker · waiting on open children (1/2 closed)\n"
	if out != want {
		t.Fatalf("tracker children render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	// The scan builds its document inline (listTrackerChildren, no
	// builder fn to pin) — the want line below is the literal, one
	// subIssues + comments alias per tracker row. #1134: the alias now
	// carries the child detail fields the team slice states map off,
	// plus the tracker's comment ledger the team detection scans.
	wantKidsQ := `gh api graphql -f query={ repository(owner: "mlhamel", name: "factory") { i1039: issue(number: 1039) { subIssues(first: 50) { totalCount nodes { number title state body labels(first: 20) { nodes { name } } } } comments(last: 50) { nodes { body } } } } }`
	if !containsWholeLine(invocations, wantKidsQ) {
		t.Fatalf("children scan missing %q; log:\n%s", wantKidsQ, invocations)
	}
	if got := strings.Count(invocations, "gh issue list"); got != 1 {
		t.Fatalf("want exactly 1 gh issue list invocation, got %d; log:\n%s", got, invocations)
	}
	if got := strings.Count(invocations, "gh api graphql"); got != 1 {
		t.Fatalf("want exactly 1 children scan graphql invocation, got %d; log:\n%s", got, invocations)
	}
}

// TestListTimelineQuery pins the built document: labeled windows in
// batch order, then the done rows' linked-PR windows, and an issue in
// both sections carrying both fields under its single alias.
func TestListTimelineQuery(t *testing.T) {
	want := `{ repository(owner: "mlhamel", name: "factory") { i45: issue(number: 45) { labeled: timelineItems(last: 50, itemTypes: [LABELED_EVENT]) { nodes { ... on LabeledEvent { createdAt label { name } } } } } i42: issue(number: 42) { prs: timelineItems(last: 50, itemTypes: [CONNECTED_EVENT]) { nodes { ... on ConnectedEvent { subject { ... on PullRequest { url state createdAt mergedAt } } } } } } } }`
	if got := listTimelineQuery("mlhamel/factory", []int{45}, []int{42}); got != want {
		t.Fatalf("query mismatch:\nwant: %s\ngot:  %s", want, got)
	}
	overlap := listTimelineQuery("mlhamel/factory", []int{42}, []int{42})
	if !strings.Contains(overlap, "labeled: timelineItems") || !strings.Contains(overlap, "prs: timelineItems") {
		t.Fatalf("both-window issue folded wrong: %s", overlap)
	}
	if got := strings.Count(overlap, "issue(number: 42)"); got != 1 {
		t.Fatalf("want one issue alias, got %d: %s", got, overlap)
	}
}

func TestListTimelineQueryBalanced(t *testing.T) {
	for _, q := range []string{
		listTimelineQuery("mlhamel/factory", []int{45, 43, 44}, []int{42}),
		listTimelineQuery("mlhamel/factory", []int{42}, []int{42}),
		listTimelineQuery("mlhamel/factory", nil, []int{42}),
	} {
		if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
			t.Fatalf("unbalanced braces (%+d): %s", c, q)
		}
		if c := strings.Count(q, "(") - strings.Count(q, ")"); c != 0 {
			t.Fatalf("unbalanced parens (%+d): %s", c, q)
		}
	}
}

// TestListTimelineQueryNodeBudget pins the capped windows' arithmetic:
// at listBatchMax issues the document walks at most one issue node plus
// both timeline windows per issue, under GitHub's 500000-node cap.
func TestListTimelineQueryNodeBudget(t *testing.T) {
	nodes := listBatchMax * (1 + labeledTimelineWindow + linkedPRTimelineWindow)
	if nodes > 500_000 {
		t.Fatalf("graphql traversal requests up to %d nodes, over GitHub's 500000 cap", nodes)
	}
}

// TestPickLinkedPR pins the payload shape the done render parses, the
// newest-created-wins rule, and the skip of non-PR subjects.
func TestPickLinkedPR(t *testing.T) {
	got := pickLinkedPR([]ghConnectedEvent{
		{Subject: &ghPullRequest{URL: "https://github.com/x/pull/1", State: "OPEN", CreatedAt: "2026-11-30T10:00:00Z"}},
		{Subject: &ghPullRequest{URL: "https://github.com/x/pull/2", State: "MERGED", CreatedAt: "2026-12-01T10:00:00Z", MergedAt: "2026-12-02T10:00:00Z"}},
	})
	want := "https://github.com/x/pull/2\nMERGED\n2026-12-01T10:00:00Z\n2026-12-02T10:00:00Z"
	if got != want {
		t.Fatalf("want %q got %q", want, got)
	}
	if got := pickLinkedPR([]ghConnectedEvent{
		{Subject: nil},
		{Subject: &ghPullRequest{URL: "", State: "OPEN", CreatedAt: "2026-12-03T10:00:00Z"}},
	}); got != "" {
		t.Fatalf("want \"\", got %q", got)
	}
}

func TestListDoneSince(t *testing.T) {
	prs := prLinkIndex{"42": "https://github.com/x/pull/2\nMERGED\n2026-11-30T14:30:00Z\n2026-12-01T09:00:01Z"}
	if got, want := listDoneSince(prs, "42"), "2026-11-30 14:30"; got != want {
		t.Fatalf("want %q got %q", want, got)
	}
	if got, want := listDoneSince(prs, "43"), "unknown"; got != want {
		t.Fatalf("want %q got %q", want, got)
	}
}

// TestLabeledTimelineQueryBalanced pins the batched timeline query's
// shape, mirroring TestStatusOverviewQueryBalanced: balanced braces and
// parens.
func TestLabeledTimelineQueryBalanced(t *testing.T) {
	q := labeledTimelineQuery("mlhamel/factory", []int{43, 44})
	if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
		t.Fatalf("unbalanced braces (%+d): %s", c, q)
	}
	if c := strings.Count(q, "(") - strings.Count(q, ")"); c != 0 {
		t.Fatalf("unbalanced parens (%+d): %s", c, q)
	}
}

// TestLabeledTimelineQueryFragmentsOnUnion guards the #499 regression:
// GitHub rejects selections made directly on the IssueTimelineItems
// union (selectionMismatch, HTTP 400, zero data) — every nodes block
// inside timelineItems must spread an inline fragment on a concrete
// type instead.
func TestLabeledTimelineQueryFragmentsOnUnion(t *testing.T) {
	q := labeledTimelineQuery("mlhamel/factory", []int{43, 44})
	re := regexp.MustCompile(`timelineItems\([^)]*\)\s*\{\s*nodes\s*\{`)
	locs := re.FindAllStringIndex(q, -1)
	if len(locs) == 0 {
		t.Fatalf("no timelineItems nodes block to check: %s", q)
	}
	for _, loc := range locs {
		if !strings.HasPrefix(strings.TrimLeft(q[loc[1]:], " \n\t"), "... on ") {
			t.Fatalf("selection made directly on the IssueTimelineItems union: %s", q)
		}
	}
}

// TestLabeledTimelinesDegradesLoudly pins #499's loud degradation: a
// graphql errors[] body — or a failed gh call — yields nil indexes, so
// the human/ready rows keep their fallbacks instead of blanking. The
// stub checks GH_STUB_GQL_ERRORS before GH_STUB_GQL_RC, so each case
// runs in its own subtest to keep the knobs scoped.
func TestLabeledTimelinesDegradesLoudly(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubGhData(t)
	e := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}

	t.Run("errors body", func(t *testing.T) {
		t.Setenv("GH_STUB_GQL_ERRORS", "Selections can't be made directly on unions")
		timelines, prs := listTimelines(e, "mlhamel/factory", []int{43, 44}, nil)
		if timelines != nil || prs != nil {
			t.Fatalf("errors[] body must degrade to nil indexes, got %v %v", timelines, prs)
		}
	})
	t.Run("gh failure", func(t *testing.T) {
		t.Setenv("GH_STUB_GQL_RC", "1")
		timelines, prs := listTimelines(e, "mlhamel/factory", []int{43, 44}, nil)
		if timelines != nil || prs != nil {
			t.Fatalf("failed gh call must degrade to nil indexes, got %v %v", timelines, prs)
		}
	})
}

func TestListEmpty(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	want := "factory list (mlhamel/factory)\n" +
		"agent-working (0)\n  none\n" +
		"agent-ready (0)\n  none\n" +
		"agent-blocked (0)\n  none\n" +
		"agent-done (0)\n  none\n" +
		"needs-human (0)\n  none\n" +
		"human-verification (0)\n  none\n" +
		"tracker (0)\n  none\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
}

// TestListMintFailureDies pins #1217: a failed gh-app-token mint used
// to render as a valid empty board — the list path swallowed the
// helper's refusal and every section read "(0) none". The die must
// carry the helper's stderr instead, and nothing may land on stdout.
func TestListMintFailureDies(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	t.Setenv("GH_STUB_TOKEN_RC", "1")
	t.Setenv("GH_STUB_TOKEN_ERR", "installation rate limit exceeded (HTTP 403)")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err == nil {
		t.Fatalf("a failed mint is not a board — List must die, got %q", out)
	}
	if out != "" {
		t.Fatalf("a dying list renders nothing, got %q", out)
	}
	var die DieError
	if !errors.As(err, &die) {
		t.Fatalf("die must be a DieError, got %T: %v", err, err)
	}
	want := "list: issue list failed: exit status 1: gh-app-token: ERROR: installation rate limit exceeded (HTTP 403)"
	if err.Error() != want {
		t.Fatalf("die must carry the upstream 403:\nwant: %q\ngot:  %q", want, err.Error())
	}
}

// TestListGhFailureDies pins the same discipline for gh's own spawn
// failure #1217: a failing section query dies carrying gh's stderr —
// never a board of "(0) none". The stub answers --version to clear
// the prereq probe, then refuses the issue-list call with a non-auth
// 403-class failure (no token refresh, no retry — exactly ghRun's
// posture toward a rate-limited installation).
func TestListGhFailureDies(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "gh", `if [ "$1" = "--version" ]; then
  echo "gh version 2.104.0 (2026-02-14)"
  exit 0
fi
echo "gh: HTTP 403 This installation of mlhamel/factory has hit its rate limit" >&2
exit 1`)
	tokenPath := stubToken(t, bin)
	stubOpencode(t, bin)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		Labels:   defaultLabels,
	}
	out, err := List(e)
	if err == nil {
		t.Fatalf("a failed gh call is not a board — List must die, got %q", out)
	}
	if out != "" {
		t.Fatalf("a dying list renders nothing, got %q", out)
	}
	var die DieError
	if !errors.As(err, &die) {
		t.Fatalf("die must be a DieError, got %T: %v", err, err)
	}
	want := "list: issue list failed: exit status 1: gh: HTTP 403 This installation of mlhamel/factory has hit its rate limit"
	if err.Error() != want {
		t.Fatalf("die must carry the upstream 403:\nwant: %q\ngot:  %q", want, err.Error())
	}
}

func TestListPrereqDies(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "opencode", "exit 0")
	stubToken(t, bin)

	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
	}
	out, err := List(e)
	if err == nil {
		t.Fatalf("want error, got output %q", out)
	}
	if err.Error() != "gh not installed — run: factory setup to install the pinned gh" {
		t.Fatalf("error text mismatch: %q", err.Error())
	}
}

func TestRepoSlugFromGitRemote(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "git", gitStubBody)

	cases := []struct {
		url  string
		repo string
		ok   bool
	}{
		{url: "https://github.com/mlhamel/factory.git", repo: "mlhamel/factory", ok: true},
		{url: "git@github.com:mlhamel/factory.git", repo: "mlhamel/factory", ok: true},
		{url: "https://gitlab.com/mlhamel/factory.git", repo: "", ok: false},
		{url: "", repo: "", ok: false},
	}
	for i, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			t.Setenv("GIT_STUB_URL", tc.url)
			e := &Env{RepoDir: "/tmp/somewhere"}
			repo, ok := RepoSlug(e)
			if repo != tc.repo || ok != tc.ok {
				t.Fatalf("case %d: want (%q, %v), got (%q, %v)", i, tc.repo, tc.ok, repo, ok)
			}
		})
	}
}

func TestRepoSlugOverride(t *testing.T) {
	e := &Env{Repo: "other/repo"}
	bin := stubPath(t)
	stubBin(t, bin, "git", "echo should-not-be-called >&2; exit 1")
	t.Setenv("GIT_STUB_URL", "https://gitlab.com/nope.git")
	repo, ok := RepoSlug(e)
	if !ok || repo != "other/repo" {
		t.Fatalf("want (other/repo, true), got (%q, %v)", repo, ok)
	}
	if strings.Contains(repo, "nope") {
		t.Fatal("remote url must be ignored when Repo is set")
	}
}

// The computed hold annotation (#862): ready and blocked rows carry
// " · blocked by ..." suffixes derived from each row's cited blockers
// and their batched states. Landed blockers (CLOSED/MERGED) drop out
// entirely, verified-open ones render bare `#N` under the "open" form,
// and unresolvable ones render `#N (state unknown)` — the phrase only
// verifies before it says "open", so a set with no verified-open
// member keeps the bare "blocked by" form.
func TestHoldAnnotation(t *testing.T) {
	cases := []struct {
		name     string
		blockers []int
		states   map[int]string
		want     string
	}{
		{"no blockers cited", nil, map[int]string{}, ""},
		{"no blockers cited, states unknown", []int{}, nil, ""},
		{"one open blocker", []int{44}, map[int]string{44: "OPEN"},
			" · blocked by open #44"},
		{"landed issue blocker drops out", []int{44}, map[int]string{44: "CLOSED"}, ""},
		{"landed PR blocker drops out", []int{44}, map[int]string{44: "MERGED"}, ""},
		{"one unknown blocker", []int{44}, map[int]string{44: ""},
			" · blocked by #44 (state unknown)"},
		{"pure unknown set keeps the bare form", []int{44, 45}, nil,
			" · blocked by #44 (state unknown), #45 (state unknown)"},
		{"two open blockers comma-joined", []int{44, 45}, map[int]string{44: "OPEN", 45: "OPEN"},
			" · blocked by open #44, #45"},
		{"open and unknown mix under the open form", []int{44, 45}, map[int]string{44: "OPEN"},
			" · blocked by open #44, #45 (state unknown)"},
		{"landed plus unknown keeps the bare form", []int{44, 45}, map[int]string{44: "CLOSED"},
			" · blocked by #45 (state unknown)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := holdAnnotation(c.blockers, c.states); got != c.want {
				t.Fatalf("holdAnnotation(%v, %v):\nwant: %q\ngot:  %q", c.blockers, c.states, c.want, got)
			}
		})
	}
}

// #1042: the bucket rule — a tracker parent matches only the tracker
// section, state-label residue and all; non-tracker issues keep every
// label bucket they carry.
func TestListBucketsOfTrackerOnly(t *testing.T) {
	sections := []listSection{
		{defaultLabels.Working, "working", "🔄"},
		{defaultLabels.Ready, "ready", "🟢"},
		{defaultLabels.Done, "done", "✅"},
		{defaultLabels.NeedsHuman, "human", "❌"},
		{string(labelstate.LabelTracker), "tracker", "🧩"},
	}
	labels := func(names ...string) []ghLabel {
		out := make([]ghLabel, 0, len(names))
		for _, n := range names {
			out = append(out, ghLabel{Name: n})
		}
		return out
	}
	cases := []struct {
		name  string
		extra []ghLabel
		want  []int
	}{
		{"residual state labels hide behind the tracker", labels("tracker", "agent-working", "agent-ready"), []int{4}},
		{"plain issue keeps every bucket", labels("agent-working", "agent-ready"), []int{0, 1}},
		{"no label, no bucket", nil, nil},
		{"label repeated matches once", labels("tracker", "Tracker"), []int{4}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			issue := ghIssue{Number: 1039, Title: "track the waves", Labels: c.extra}
			out := listBucketsOf(sections, issue)
			if c.want == nil {
				if out != nil {
					t.Fatalf("want no bucket, got %v", out)
				}
				return
			}
			if !slices.Equal(out, c.want) {
				t.Fatalf("buckets:\nwant: %v\ngot:  %v", c.want, out)
			}
		})
	}
}

func TestIsTrackerIssueCaseFold(t *testing.T) {
	for _, name := range []string{"tracker", "Tracker", "TRACKER"} {
		issue := ghIssue{Labels: []ghLabel{{Name: name}}}
		if !isTrackerIssue(issue) {
			t.Fatalf("label %q must read as a tracker parent", name)
		}
	}
	if isTrackerIssue(ghIssue{Labels: []ghLabel{{Name: "agents-tracker"}}}) {
		t.Fatal("a substring label must not read as a tracker parent")
	}
	if isTrackerIssue(ghIssue{}) {
		t.Fatal("a labelless issue must not read as a tracker parent")
	}
}

// TestListCarriesBreakerHoldLine pins the list surface's hold line
// (issue #1088 AC2): one infra line under the wave rule, before every
// section, and none once the record closes.
func TestListCarriesBreakerHoldLine(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "rows-agent-working", "")
	writeStubData(t, data, "rows-agent-ready", "#45 armed the thing\n")
	writeStubData(t, data, "rows-agent-done", "")
	writeStubData(t, data, "rows-needs-human", "")
	writeStubData(t, data, "rows-tracker", "")
	writeStubData(t, data, "gqltimeline-45", "agent-ready 2026-12-06T22:10:00Z\n")
	writeStubData(t, data, "body-45", "- [ ] plan it\n")

	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	orig := statusNow
	t.Cleanup(func() { statusNow = orig })
	statusNow = func() time.Time { return now }

	e := &Env{
		Repo:             "mlhamel/factory",
		Slug:             "mlhamel--factory",
		LogDir:           t.TempDir(),
		TokenBin:         tokenPath,
		Labels:           defaultLabels,
		BreakerStateFile: filepath.Join(t.TempDir(), "breaker.json"),
	}
	seed := func(rec breakerRecord) {
		t.Helper()
		if err := writeBreaker(e, rec); err != nil {
			t.Fatal(err)
		}
	}
	line := "queue: infra breaker OPEN — substrate down, open 5m ago, next probe in 30 min"
	seed(breakerRecord{
		State:     breakerStateOpen,
		Reason:    "substrate down",
		Since:     now.Add(-5 * time.Minute).UTC().Format(time.RFC3339),
		NextProbe: now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
	})
	out, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "infra breaker OPEN"); n != 1 {
		t.Fatalf("list carries %d infra lines, want exactly 1:\n%s", n, out)
	}
	if !containsFragment(out, line) {
		t.Fatalf("list lost the hold line:\n%s", out)
	}
	if i, j := strings.Index(out, "factory list ("), strings.Index(out, line); j > strings.Index(out, "agent-ready (") || i > j {
		t.Fatalf("the hold line must sit under the repo header, above the first section:\n%s", out)
	}
	seed(breakerRecord{State: breakerStateClosed})
	out, err = List(e)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "infra breaker OPEN") {
		t.Fatalf("closed list must lose the hold line:\n%s", out)
	}
}
