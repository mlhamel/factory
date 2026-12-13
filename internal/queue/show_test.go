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
	want := "factory show #108 (mlhamel/factory)\n" +
		"\n" +
		"#108 \"Port the drainer to Go\" (\"OPEN\")\n" +
		"labels: \"agent-working, agent-done\"\n" +
		"pr: https://github.com/mlhamel/factory/pull/108 (OPEN, created 2026-11-30 14:30)\n" +
		"working since: 2026-11-30 10:15\n" +
		"done since: 2026-11-30 14:30\n" +
		"log: " + logPath + " (18 lines)\n" +
		"last 15 events:\n" +
		"  story line 3\n" +
		"  story line 4\n" +
		"  padded line\n"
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

// showTailFixture stages the gh fixtures and env the log-tail tests
// share: the #108 issue row of TestShowFull (pr, working and done
// timestamps included) with the batched graphql path. The test writes
// its own session log into the returned logDir.
func showTailFixture(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "view-108", "{}")
	writeStubData(t, data, "title-108", `{"number":108,"title":"Port the drainer to Go","state":"OPEN","labels":[{"name":"agent-working"},{"name":"agent-done"}]}`)
	writeStubData(t, data, "gqltimeline-108", "agent-working 2026-11-30T08:00:00Z\n")
	writeStubData(t, data, "gqlpr-108", "willclose https://github.com/mlhamel/factory/pull/108 OPEN 2026-11-30T14:30:00Z\n")
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	logDir := t.TempDir()
	return &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}, logDir
}

// showTailHead is the report head above the log block, shared by the
// tail tests. detail carries the --verbose `show detail:` block
// (empty in plain runs).
func showTailHead(logPath string, lines int, detail string) string {
	return "factory show #108 (mlhamel/factory)\n" +
		"\n" +
		"#108 \"Port the drainer to Go\" (\"OPEN\")\n" +
		"labels: \"agent-working, agent-done\"\n" +
		"pr: https://github.com/mlhamel/factory/pull/108 (OPEN, created 2026-11-30 14:30)\n" +
		"working since: 2026-11-30 10:15\n" +
		"done since: 2026-11-30 14:30\n" +
		detail +
		fmt.Sprintf("log: %s (%d lines)\n", logPath, lines)
}

func TestShowTailRenderedEvents(t *testing.T) {
	e, logDir := showTailFixture(t)
	logPath := filepath.Join(logDir, "issue-108-20261130-101500.log")
	stamp := renderTS(t)
	content := strings.Join([]string{
		renderEvent("step_start", `,"sessionID":"ses_x","part":{"id":"part_1","type":"step_start"}`),
		renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","id":"part_2","state":{"status":"completed","input":{"command":"make test","description":"Run tests"},"output":"ok 12 - suite","title":"Bash"}}`),
		renderEvent("text", `,"part":{"type":"text","text":"Reading\nthe\nissue\nline\nfive"}`),
		renderEvent("step_finish", `,"part":{"type":"step_finish","reason":"tool-calls","cost":0.042,"tokens":{"input":12000,"output":800,"reasoning":200,"cache":{"read":9000}}}`),
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	want := showTailHead(logPath, 4, "") +
		"last 15 events:\n" +
		"  " + stamp + " INFO step start\n" +
		"  " + stamp + " INFO bash command=make test\n" +
		// A long text event trims to its first lines; the rest folds
		// into a count marker, and the full text stays in the log file
		// (--raw and factory logs show it).
		"  " + stamp + " INFO Reading\n" +
		"  the\n" +
		"  issue\n" +
		"  … (+2 more lines)\n" +
		"  " + stamp + " INFO step finish reason=tool-calls tokens=13000 cost=0.042\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestShowTailJunkPlaceholders(t *testing.T) {
	e, logDir := showTailFixture(t)
	logPath := filepath.Join(logDir, "issue-108-20261130-101500.log")
	junk := `{"type":"ste`
	unknown := renderEvent("probe", "")
	plain := "drainer: docker session: failed to run command " + strings.Repeat("a", 120)
	content := junk + "\n" + unknown + "\n" + "\n" + plain + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	want := showTailHead(logPath, 4, "") +
		"last 15 events:\n" +
		// JSON-shaped junk (a truncated write, an unknown event type)
		// shortens to a byte-count placeholder; the blank line between
		// is skipped, not an entry.
		fmt.Sprintf("  (unrendered JSON, %d bytes)\n", len(junk)) +
		fmt.Sprintf("  (unrendered JSON, %d bytes)\n", len(unknown)) +
		// A plain-text failure line keeps its head, trimmed to 100 runes.
		"  " + plain[:99] + "…\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if strings.Contains(out, "{") {
		t.Fatalf("raw JSON leaked into the report tail:\n%s", out)
	}
}

func TestShowTailRawPassthrough(t *testing.T) {
	e, logDir := showTailFixture(t)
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

	out, err := Show(e, []string{"108", "--raw"})
	if err != nil {
		t.Fatal(err)
	}
	// --raw is the escape hatch: byte-for-byte the pre-#761 tail —
	// raw lines, the blank one rendered as its bare two-space indent.
	want := showTailHead(logPath, 18, "") +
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

	// --raw --verbose widens with the same N the rendered tail uses —
	// 40 raw lines here, larger than the log, so every physical line
	// of it lists — under the raw `last 40 lines:` label.
	e.Verbose = true
	out, err = Show(e, []string{"108", "--raw"})
	if err != nil {
		t.Fatal(err)
	}
	infoRaw, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	detail := fmt.Sprintf("show detail: 1 log session log(s) for #108:\n  %s (%d bytes)\n", logPath, infoRaw.Size())
	want = showTailHead(logPath, 18, detail) + "last 40 lines:\n"
	for i := 1; i <= 18; i++ {
		switch i {
		case 5:
			want += "  padded line\n"
		case 6:
			want += "  \n"
		default:
			want += fmt.Sprintf("  story line %d\n", i)
		}
	}
	if out != want {
		t.Fatalf("verbose raw output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestShowTailVerboseWidens(t *testing.T) {
	e, logDir := showTailFixture(t)
	e.Verbose = true
	logPath := filepath.Join(logDir, "issue-108-20261130-101500.log")
	stamp := renderTS(t)
	events := make([]string, 45)
	for i := range events {
		events[i] = renderEvent("text", fmt.Sprintf(`,"part":{"type":"text","text":"event %d"}`, i+1))
	}
	if err := os.WriteFile(logPath, []byte(strings.Join(events, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatal(err)
	}
	detail := fmt.Sprintf("show detail: 1 log session log(s) for #108:\n  %s (%d bytes)\n", logPath, info.Size())
	tailWant := func(from, to int) string {
		var b strings.Builder
		fmt.Fprintf(&b, "last %d events:\n", to-from+1)
		for i := from; i <= to; i++ {
			fmt.Fprintf(&b, "  %s INFO event %d\n", stamp, i)
		}
		return b.String()
	}

	out, err := Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	if want := showTailHead(logPath, 45, detail) + tailWant(6, 45); out != want {
		t.Fatalf("verbose output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}

	e.Verbose = false
	out, err = Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	if want := showTailHead(logPath, 45, "") + tailWant(31, 45); out != want {
		t.Fatalf("default output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestShowTailRenderedColorized(t *testing.T) {
	e, logDir := showTailFixture(t)
	e.HUD = hudPalette
	logPath := filepath.Join(logDir, "issue-108-20261130-101500.log")
	stamp := renderTS(t)
	content := strings.Join([]string{
		renderEvent("text", `,"part":{"type":"text","text":"reading issue"}`),
		renderEvent("tool_use", `,"part":{"type":"tool_use","tool":"bash","state":{"status":"error","input":{"command":"make test"},"output":"boom\nmore"}}`),
		renderEvent("text", `,"part":{"type":"text","text":"a\nb"}`),
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := Show(e, []string{"108"})
	if err != nil {
		t.Fatal(err)
	}
	// Rendered tail lines go through the shared log colorizer line by
	// line: an event's `HH:MM:SS LEVEL` head keeps the factory logs
	// palette — the stamp dims, INFO stays plain, a tool error renders
	// ERROR in the whole-line error role — while continuation lines
	// pass through uncolored.
	want := showTailHead(logPath, 3, "") +
		"last 15 events:\n" +
		"  " + hudPalette.Fer + stamp + " INFO" + hudPalette.Reset + " reading issue\n" +
		"  " + hudPalette.Fer + stamp + hudPalette.Reset + " " + hudPalette.Brique + "ERROR" + hudPalette.Reset + hudPalette.Brique + " bash command=make test err=boom" + hudPalette.Reset + "\n" +
		"  " + hudPalette.Fer + stamp + " INFO" + hudPalette.Reset + " a\n" +
		"  b\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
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
	want := "factory show #42 (mlhamel/factory)\n" +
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
				want := "factory show #45 (mlhamel/factory)\n" +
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
				want := "factory show #45 (mlhamel/factory)\n" +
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
		want := "show: expected an issue number\nusage: factory show <issue-number> [--tree] [--raw]"
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}
