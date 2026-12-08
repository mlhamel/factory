package queue

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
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
	writeStubData(t, data, "pr-42", "https://github.com/mlhamel/factory/pull/99\nmerged\n2026-11-30T14:30:00Z\n2026-12-01T09:00:01Z\n")
	// The batched graphql timeline fixtures (#447): per-issue
	// `label timestamp` pairs the stub folds into the i<N> envelope.
	// #43 carries none — like its REST timeline — so the row falls
	// back to the log mtime.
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
	want := "queue list (mlhamel/factory)\n" +
		"agent-working (1)\n" +
		"  #41 ship the thing\n" +
		"    🔄 since 2026-11-30 10:15 · 50% (1/2 criteria) · log " + log41 + "\n" +
		"agent-ready (1)\n" +
		"  #45 armed the thing\n" +
		"    🟢 armed 2026-12-06 22:10 · 0% (0/2 criteria) · log -\n" +
		"agent-done (1)\n" +
		"  #42 landed the thing\n" +
		"    ✅ since unknown · done 2026-11-30 14:30 · 100% (2/2 criteria) · log -\n" +
		"needs-human (2)\n" +
		"  #43 broken thing\n" +
		"    ❌ since 2026-11-29 09:30 · broken 2026-11-30 10:20 · 50% (1/2 criteria) · log " + log43 + "\n" +
		"  #44 very broken\n" +
		"    ❌ since unknown · broken 2026-11-29 23:05 · n/a · log -\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	// The batched timeline call (#447): exactly one graphql
	// round-trip with an alias per shown human/ready issue — collected
	// ready rows first, then human — and no per-row REST timelines
	// left in the list path.
	wantQ := "gh api graphql -f query=" + labeledTimelineQuery("mlhamel/factory", []int{45, 43, 44})
	for _, wantLine := range []string{
		"gh issue list --repo mlhamel/factory --state open --limit 1000 --json number,title,labels,body",
		"gh pr list --repo mlhamel/factory --search Closes #42 --state all --limit 10 --json url,state,createdAt,mergedAt --jq " + jqLinkedPr,
		wantQ,
	} {
		if !containsWholeLine(invocations, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
		}
	}
	if got := strings.Count(invocations, "gh issue list"); got != 1 {
		t.Fatalf("want exactly 1 gh issue list invocation, got %d; log:\n%s", got, invocations)
	}
	if got := strings.Count(invocations, "gh api graphql"); got != 1 {
		t.Fatalf("want exactly 1 batched gh api graphql invocation, got %d; log:\n%s", got, invocations)
	}
	if strings.Contains(invocations, "/timeline") {
		t.Fatalf("list path still calls per-row REST timelines; log:\n%s", invocations)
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
// graphql errors[] body — or a failed gh call — yields a nil index, so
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
		if ix := labeledTimelines(e, "mlhamel/factory", []int{43, 44}); ix != nil {
			t.Fatalf("errors[] body must degrade to a nil index, got %v", ix)
		}
	})
	t.Run("gh failure", func(t *testing.T) {
		t.Setenv("GH_STUB_GQL_RC", "1")
		if ix := labeledTimelines(e, "mlhamel/factory", []int{43, 44}); ix != nil {
			t.Fatalf("failed gh call must degrade to a nil index, got %v", ix)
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
	want := "queue list (mlhamel/factory)\n" +
		"agent-working (0)\n  none\n" +
		"agent-ready (0)\n  none\n" +
		"agent-done (0)\n  none\n" +
		"needs-human (0)\n  none\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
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
	if err.Error() != "gh not installed — install it, then re-run: make gh-app-install" {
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
