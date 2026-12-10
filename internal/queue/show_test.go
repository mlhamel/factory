package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// assertShowGraphqlCount fails when the render issued want graphql
// round-trips (the testgh stub logs every gh invocation).
func assertShowGraphqlCount(t *testing.T, invocations string, want int) {
	t.Helper()
	if got := strings.Count(invocations, "gh api graphql"); got != want {
		t.Fatalf("graphql invocations: want %d, got %d\nlog:\n%s", want, got, invocations)
	}
}

// assertShowNoRest fails when the batched path leaked into the REST
// lookups the snapshot replaced: the linked-PR search and the REST
// timeline fetch.
func assertShowNoRest(t *testing.T, invocations string) {
	t.Helper()
	for _, banned := range []string{"gh pr list", "gh api repos/"} {
		if strings.Contains(invocations, banned) {
			t.Fatalf("REST fallback ran on the batched path (%q); log:\n%s", banned, invocations)
		}
	}
}

func TestShowFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	writeStubData(t, data, "view-108", "{}")
	writeStubData(t, data, "title-108", `{"number":108,"title":"Port the drainer to Go","state":"OPEN","labels":[{"name":"agent-working"},{"name":"agent-done"}]}`)
	writeStubData(t, data, "gqltimeline-108", "agent-working 2026-11-30T08:00:00Z\n")
	writeStubData(t, data, "gqlpr-108", "willclose https://github.com/mlhamel/factory/pull/108 OPEN 2026-11-30T14:30:00Z\n")

	logPath := filepath.Join(logDir, "issue-108-20261130-101500.log")
	lines := make([]string, 18)
	for i := range lines {
		lines[i] = fmt.Sprintf("story line %d", i+1)
	}
	lines[4] = "  padded line  \t"
	lines[5] = ""
	if err := os.WriteFile(logPath, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory queue show #108 (mlhamel/factory)\n" +
		"\n" +
		"#108 \"Port the drainer to Go\" (\"OPEN\")\n" +
		"labels: \"agent-working, agent-done\"\n" +
		"pr: https://github.com/mlhamel/factory/pull/108 (OPEN, created 2026-11-30 14:30)\n" +
		"working since: 2026-11-30 10:15\n" +
		"done since: 2026-11-30 14:30\n" +
		"log: " + logPath + " (18 lines)\n" +
		"last 15 lines:\n" +
		"  story line 4\n" +
		"  padded line\n" +
		"  \n"
	for i := 7; i <= 18; i++ {
		want += fmt.Sprintf("  story line %d\n", i)
	}
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	for _, wantLine := range []string{
		"gh issue view 108 --repo mlhamel/factory --json number,title,state",
		"gh issue view 108 --repo mlhamel/factory --json title,state,labels --jq " + jqIssueRow,
	} {
		if !containsWholeLine(invocations, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
		}
	}
	assertShowGraphqlCount(t, invocations, 1)
	assertShowNoRest(t, invocations)
}

func TestShowMergedWithNoLog(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeStubData(t, data, "view-42", "{}")
	writeStubData(t, data, "title-42", `{"number":42,"title":"Landed the thing","state":"MERGED","labels":[{"name":"agent-done"}]}`)
	writeStubData(t, data, "gqlpr-42", "nowill https://github.com/mlhamel/factory/pull/100 OPEN 2026-12-07T09:00:00Z\n"+
		"willclose https://github.com/mlhamel/factory/pull/99 merged 2026-11-30T14:30:00Z 2026-12-01T09:00:01Z\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Show(e, []string{"42"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory queue show #42 (mlhamel/factory)\n" +
		"\n" +
		"#42 \"Landed the thing\" (\"MERGED\")\n" +
		"labels: \"agent-done\"\n" +
		"pr: https://github.com/mlhamel/factory/pull/99 (merged, created 2026-11-30 14:30, merged 2026-12-01 09:00)\n" +
		"working since: unknown\n" +
		"done since: 2026-11-30 14:30\n" +
		"log: none yet\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	assertShowGraphqlCount(t, invocations, 1)
	assertShowNoRest(t, invocations)
}

func TestShowNeedsHumanBrokenSince(t *testing.T) {
	for _, tc := range []struct {
		name string
		knob string
	}{{
		name: "snapshot feeds broken since",
	}, {
		name: "rest fallback on graphql errors[]",
		knob: "errors",
	}, {
		name: "rest fallback on gh rc",
		knob: "rc",
	}} {
		t.Run(tc.name, func(t *testing.T) {
			bin := stubPath(t)
			stubGh(t, bin)
			tokenPath := stubToken(t, bin)
			data := stubGhData(t)

			writeStubData(t, data, "view-45", "{}")
			writeStubData(t, data, "title-45", `{"number":45,"title":"Broken thing","state":"OPEN","labels":[{"name":"needs-human"}]}`)

			progress := &strings.Builder{}
			var e *Env
			if tc.knob == "" {
				writeStubData(t, data, "gqltimeline-45", "needs-human 2026-11-28T18:00:00Z\nneeds-human 2026-11-29T23:05:00Z\n")
				e = &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels, Progress: progress}
			} else {
				// Fallback fixtures: the REST linked-PR search and the
				// REST timeline feed the pr and broken-since lines.
				writeStubData(t, data, "pr-45", "https://github.com/mlhamel/factory/pull/77\nOPEN\n2026-12-01T08:00:00Z\n")
				writeStubData(t, data, "timeline-45", "2026-11-28T18:00:00Z\n2026-11-29T23:05:00Z\n")
				if tc.knob == "errors" {
					t.Setenv("GH_STUB_GQL_ERRORS", "the show snapshot is unavailable")
				} else {
					t.Setenv("GH_STUB_GQL_RC", "1")
				}
				e = &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels, Progress: progress}
			}

			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			out, err := Show(e, []string{"45"})
			if err != nil {
				t.Fatal(err)
			}

			if tc.knob == "" {
				want := "factory queue show #45 (mlhamel/factory)\n" +
					"\n" +
					"#45 \"Broken thing\" (\"OPEN\")\n" +
					"labels: \"needs-human\"\n" +
					"working since: unknown\n" +
					"broken since: 2026-11-29 23:05\n" +
					"log: none yet\n"
				if out != want {
					t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
				}
				if progress.String() != "" {
					t.Fatalf("quiet path must not warn; got %q", progress.String())
				}
			} else {
				want := "factory queue show #45 (mlhamel/factory)\n" +
					"\n" +
					"#45 \"Broken thing\" (\"OPEN\")\n" +
					"labels: \"needs-human\"\n" +
					"pr: https://github.com/mlhamel/factory/pull/77 (OPEN, created 2026-12-01 08:00)\n" +
					"working since: unknown\n" +
					"broken since: 2026-11-29 23:05\n" +
					"log: none yet\n"
				if out != want {
					t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
				}
			}

			log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
			if err != nil {
				t.Fatal(err)
			}
			invocations := string(log)
			if tc.knob == "" {
				assertShowGraphqlCount(t, invocations, 1)
				assertShowNoRest(t, invocations)
				return
			}
			assertShowGraphqlCount(t, invocations, 1)
			for _, wantLine := range []string{
				"gh pr list --repo mlhamel/factory --search Closes #45 --state all --limit 10 --json url,state,createdAt,mergedAt --jq " + jqLinkedPr,
				"gh api repos/mlhamel/factory/issues/45/timeline --paginate --jq " + jqBrokenAt(e.Labels.NeedsHuman),
			} {
				if !containsWholeLine(invocations, wantLine) {
					t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
				}
			}
			wantWarn := "queue show: batched graphql failed ("
			if tc.knob == "errors" {
				wantWarn = "queue show: batched graphql failed (graphql errors[]: the show snapshot is unavailable); REST fallback\n"
			}
			if tc.knob == "errors" {
				if progress.String() != wantWarn {
					t.Fatalf("warn mismatch:\nwant: %q\ngot:  %q", wantWarn, progress.String())
				}
			} else if !strings.Contains(progress.String(), wantWarn) ||
				!strings.HasSuffix(progress.String(), "); REST fallback\n") ||
				!strings.Contains(progress.String(), "gh: the server refused the batched graphql query") {
				t.Fatalf("warn mismatch; got %q", progress.String())
			}
		})
	}
}

func TestShowNotFoundProbe(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubGhData(t)

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Show(e, []string{"108"})
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	if err == nil {
		t.Fatal("want a DieError")
	}
	want := "issue #108 not found in mlhamel/factory"
	if err.Error() != want {
		t.Fatalf("error:\nwant: %q\ngot:  %q", want, err.Error())
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	probeLine := "gh issue view 108 --repo mlhamel/factory --json number,title,state"
	if !containsWholeLine(invocations, probeLine) {
		t.Fatalf("gh invocation log missing %q; log:\n%s", probeLine, invocations)
	}
	rowLine := "gh issue view 108 --repo mlhamel/factory --json title,state,labels"
	if strings.Contains(invocations, rowLine) {
		t.Fatalf("row fetch must not run after a failed probe; log:\n%s", invocations)
	}
}

func TestShowUsageBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	e := &Env{}
	for _, args := range [][]string{nil, {"abc"}, {"12x45"}} {
		out, err := Show(e, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		want := "show: expected an issue number\nusage: factory queue show <issue-number> [--tree]"
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}
