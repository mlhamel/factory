package queuedrain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShowFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()

	writeStubData(t, data, "view-108", "{}")
	writeStubData(t, data, "title-108", `{"number":108,"title":"Port the drainer to Go","state":"OPEN","labels":[{"name":"agent-working"},{"name":"agent-done"}]}`)
	writeStubData(t, data, "pr-108", "https://github.com/mlhamel/factory/pull/108\nOPEN\n2026-11-30T14:30:00Z\n")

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
	want := "factory queue-drain show #108 (mlhamel/factory)\n" +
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
		"gh pr list --repo mlhamel/factory --search Closes #108 --state all --limit 10 --json url,state,createdAt,mergedAt --jq " + jqLinkedPr,
	} {
		if !containsLine(invocations, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
		}
	}
}

func TestShowMergedWithNoLog(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeStubData(t, data, "view-42", "{}")
	writeStubData(t, data, "title-42", `{"number":42,"title":"Landed the thing","state":"MERGED","labels":[{"name":"agent-done"}]}`)
	writeStubData(t, data, "pr-42", "https://github.com/mlhamel/factory/pull/99\nmerged\n2026-11-30T14:30:00Z\n2026-12-01T09:00:01Z\n")

	e := &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Show(e, []string{"42"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory queue-drain show #42 (mlhamel/factory)\n" +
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
}

func TestShowNeedsHumanBrokenSince(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeStubData(t, data, "view-45", "{}")
	writeStubData(t, data, "title-45", `{"number":45,"title":"Broken thing","state":"OPEN","labels":[{"name":"needs-human"}]}`)
	writeStubData(t, data, "timeline-45", "2026-11-28T18:00:00Z\n2026-11-29T23:05:00Z\n")

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	e := &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Show(e, []string{"45"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory queue-drain show #45 (mlhamel/factory)\n" +
		"\n" +
		"#45 \"Broken thing\" (\"OPEN\")\n" +
		"labels: \"needs-human\"\n" +
		"working since: unknown\n" +
		"broken since: 2026-11-29 23:05\n" +
		"log: none yet\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	invocations := string(log)
	wantLine := "gh api repos/mlhamel/factory/issues/45/timeline --paginate --jq " + jqBrokenAt(e.Labels.NeedsHuman)
	if !containsLine(invocations, wantLine) {
		t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, invocations)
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
		t.Fatal("want a dieError")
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
	if !containsLine(invocations, probeLine) {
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
		want := "show: expected an issue number\nusage: factory queue-drain show <issue-number>"
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}
