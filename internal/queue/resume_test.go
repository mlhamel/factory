package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The `state-<n>` stub file for issue view --json state,title,labels,body.
// Real gh exports state as "OPEN"/"CLOSED" — tests pin both casings.
func resumeState(state, labels string) string {
	return fmt.Sprintf(`{"title":"Drain the queue","state":%q,"body":"- [x] fix the leak\n- [ ] agent: rerun e2e\n","labels":[%s]}`, state, labels)
}

func TestResumeArgErrorsBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	want := "resume: expected an issue number\nusage: factory resume <issue-number> [MESSAGE\u2026]"
	for _, args := range [][]string{nil, {"95x"}, {"--dry-run"}} {
		out, err := Resume(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestResumeRelabelsAndAppendsNote(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("OPEN", `{"name":"needs-human"}`))
	writeStubData(t, data, "labels-95", `{"labels":[{"name":"needs-human"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95", "operator, rerun the e2e"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: appended the operator note to the end of the body",
		"queue: issue #95: audit comment posted",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"gh issue edit 95 --repo mlhamel/factory --remove-label needs-human --add-label agent-ready",
		"gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; retry note appended to the body.",
	} {
		if !containsWholeLine(ghLog, want) {
			t.Fatalf("gh log missing %q:\n%s", want, ghLog)
		}
	}
	if !strings.Contains(ghLog, "gh issue edit 95 --repo mlhamel/factory --body-file ") {
		t.Fatalf("gh log missing the body-file edit:\n%s", ghLog)
	}

	logs, err := filepath.Glob(filepath.Join(logDir, "issue-95-*-resume.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one resume log in %s, got %v", logDir, logs)
	}
	logBody, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(string(logBody), "queue: issue #95: relabeled needs-human → agent-ready") {
		t.Fatalf("resume log missing the relabel line:\n%s", logBody)
	}
}

func TestResumeRefusals(t *testing.T) {
	cases := []struct {
		name   string
		labels string
		state  string
		want   string
	}{
		{"closed", `{"name":"needs-human"}`, "closed",
			"resume: issue #95 is closed — only an open issue labeled needs-human can be resumed"},
		{"closed as gh exports it", `{"name":"needs-human"}`, "CLOSED",
			"resume: issue #95 is CLOSED — only an open issue labeled needs-human can be resumed"},
		{"already armed", `{"name":"agent-ready"}`, "open",
			"resume: issue #95 is already armed (labeled agent-ready) — nothing to resume"},
		{"a live child owns it", `{"name":"agent-working"}`, "open",
			"resume: issue #95 is labeled agent-working — a live child is working it, do not resume"},
		{"done", `{"name":"agent-done"}`, "open",
			"resume: issue #95 is labeled agent-done — it is done, not blocked"},
		{"not blocked", "", "open",
			"resume: issue #95 is not labeled needs-human — nothing to resume"},
		// #1106: the gate refuses even beside needs-human — the slip
		// must be corrected, not re-armed.
		{"a verification gate beside needs-human", `{"name":"needs-human"},{"name":"human-verification"}`, "open",
			"resume: issue #95 is labeled human-verification — a verification gate is not queue work, never resume it"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			bin := stubPath(t)
			tokenPath := stubToken(t, bin)
			data := stubGhData(t)
			stubGh(t, bin)
			logDir := t.TempDir()
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			writeStubData(t, data, "state-95", resumeState(c.state, c.labels))

			env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
			out, err := Resume(env, []string{"95", "operator, rerun the e2e"})
			if out != "" || err == nil {
				t.Fatalf("want die, got out %q err %v", out, err)
			}
			if err.Error() != c.want {
				t.Fatalf("error:\nwant: %q\ngot:  %q", c.want, err.Error())
			}
			ghLog, err := envLog(t, "GH_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Count(ghLog, "gh issue edit") != 0 || strings.Count(ghLog, "gh issue comment") != 0 {
				t.Fatalf("refused resume must not write anything:\n%s", ghLog)
			}
			if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
				t.Fatalf("refused resume must not touch the log dir: %v %v", entries, err)
			}
		})
	}
}

func TestResumeNoMessageRelabelsOnly(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: no message given — the body stays as is",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "appended the operator note") {
		t.Fatalf("no message: must not mention a body edit:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; no retry note (no message given).") {
		t.Fatalf("gh log missing the relabel-only audit comment:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("no message: must not edit the body:\n%s", ghLog)
	}
}

func TestResumeDryRunTouchesNothing(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("OPEN", `{"name":"needs-human"}`))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95", "operator, rerun the e2e", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: would relabel needs-human → agent-ready") {
		t.Fatalf("dry-run missing the planned relabel:\n%s", out)
	}
	if !strings.Contains(out, "+## Note for the retry (") || !containsWholeLine(out, "+operator, rerun the e2e") {
		t.Fatalf("dry-run missing the diff-style body plan:\n%s", out)
	}
	if !containsWholeLine(out, "queue: dry-run — nothing done") {
		t.Fatalf("dry-run missing the nothing-done line:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, line := range strings.Split(ghLog, "\n") {
		if line == "" {
			continue
		}
		lines++
		if !strings.Contains(line, "gh issue view 95") {
			t.Fatalf("dry-run must only read — unexpected gh call: %s", line)
		}
	}
	// Two reads: the issue state plus the comment thread (fold preview) —
	// still a dry-run, still read-only.
	if lines != 2 {
		t.Fatalf("dry-run must make exactly two gh reads, got %d:\n%s", lines, ghLog)
	}
	if entries, err := os.ReadDir(logDir); err != nil || len(entries) != 0 {
		t.Fatalf("dry-run must not write the log dir: %v %v", entries, err)
	}
}

// TestResumeNoteReachesTheRetrySession runs the resume, captures the body
// GitHub receives (the stub copies the --body-file), then fetches it back
// the way the drain prompt builder does (gh issue view --json body,title)
// and asserts the note — plus the untouched checkboxes — are in it.
func TestResumeNoteReachesTheRetrySession(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh",
		`if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	if _, err := Resume(env, []string{"95", "operator, rerun the e2e"}); err != nil {
		t.Fatal(err)
	}

	payload, err := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\\n\\(.title // \"\")\"")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"- [x] fix the leak",
		"- [ ] agent: rerun e2e",
		"## Note for the retry (",
		", operator)",
		"operator, rerun the e2e",
	} {
		if !strings.Contains(payload, want) {
			t.Fatalf("the retry session would miss %q:\n%s", want, payload)
		}
	}
	if n := strings.Count(payload, "## Note for the retry ("); n != 1 {
		t.Fatalf("want exactly one retry note, got %d:\n%s", n, payload)
	}
	// The harness jq prints the extracted string JSON-encoded (literal
	// \n), so match the encoded form: blank line before the note, note
	// after the original body, note ending the body before the title.
	if !strings.Contains(payload, `\n\n## Note for the retry (`) {
		t.Fatalf("the note must start after a blank line:\n%s", payload)
	}
	if i := strings.Index(payload, "fix the leak"); i < 0 || i > strings.Index(payload, "## Note for the retry (") {
		t.Fatalf("the note must come after the original body:\n%s", payload)
	}
	if !strings.HasSuffix(payload, `e2e\nDrain the queue"`) {
		t.Fatalf("the note must end the body:\n%s", payload)
	}
}

func TestAppendNoteToBody(t *testing.T) {
	cases := []struct {
		body, note, want string
	}{
		{"- [x] a", "## N\nm", "- [x] a\n\n## N\nm"},
		{"- [x] a\n", "## N\nm", "- [x] a\n\n## N\nm"},
		{"- [x] a\n\n", "## N\nm", "- [x] a\n\n\n## N\nm"},
		{"", "## N\nm", "## N\nm"},
	}
	for _, c := range cases {
		if got := appendNoteToBody(c.body, c.note); got != c.want {
			t.Fatalf("appendNoteToBody(%q, %q):\nwant: %q\ngot:  %q", c.body, c.note, c.want, got)
		}
	}
}

const clarQuestion95 = "**Question for the human:**\n\n1. Auth by token or keychain? A: token — simplest; B: keychain — safer.\n\nI will default to A once answered."

func clarCommentsFixture(entries string) string {
	return fmt.Sprintf(`{"comments":[%s]}`, entries)
}

func TestResumeFoldsAnsweredQuestionIntoTheBody(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh",
		`if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":"Queue drainer picked this up — an agent session is working it now.","createdAt":"2026-12-07T22:00:00Z"},
{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95", "operator, go with the fold"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("output missing the fold line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the operator note to the end of the body") {
		t.Fatalf("output missing the note line:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; folded the answered clarification Q&A into the body; retry note appended to the body.") {
		t.Fatalf("gh log missing the fold-aware audit comment:\n%s", ghLog)
	}

	payload, err := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\\n\\(.title // \"\")\"")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Clarifications (folded from the comment thread)",
		"**Asked (round 1):**",
		"> **Question for the human:**",
		"> 1. Auth by token or keychain? A: token — simplest; B: keychain — safer.",
		"**Reply:**",
		"> 1. A — token.",
		"## Note for the retry (",
		"operator, go with the fold",
	} {
		if !strings.Contains(payload, want) {
			t.Fatalf("the retry session would miss %q:\n%s", want, payload)
		}
	}
	if strings.Count(payload, "## Clarifications") != 1 {
		t.Fatalf("want exactly one fold section:\n%s", payload)
	}
	// The fold lands before the operator note; the note ends the body.
	if i := strings.Index(payload, "## Clarifications"); i < 0 || i > strings.Index(payload, "## Note for the retry") {
		t.Fatalf("the fold must come before the retry note:\n%s", payload)
	}
	if !strings.HasSuffix(payload, `go with the fold\nDrain the queue"`) {
		t.Fatalf("the retry note must end the body:\n%s", payload)
	}
}

func TestResumeFoldsQuestionWithoutNote(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("output missing the fold line:\n%s", out)
	}
	if strings.Contains(out, "appended the operator note") {
		t.Fatalf("no message: must not mention a note:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; folded the answered clarification Q&A into the body.") {
		t.Fatalf("gh log missing the fold-only audit comment:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--body-file") {
		t.Fatalf("fold: the body must be edited:\n%s", ghLog)
	}
}

func TestResumeFoldSkipsUnansweredQuestion(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Clarifications") {
		t.Fatalf("unanswered question must not fold:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #95: no message given — the body stays as is") {
		t.Fatalf("output missing the relabel-only line:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("no answers: must not edit the body:\n%s", ghLog)
	}
}

func TestResumeFoldIgnoresDrainerAndBotComments(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel-factory-agent[bot]"},"body":"Queue drainer reap: session gone — retry with factory resume 95.","createdAt":"2026-12-07T22:30:00Z"},
{"author":{"login":"github-actions[bot]"},"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Clarifications") {
		t.Fatalf("drainer and bot comments are not operator answers:\n%s", out)
	}
}

func TestResumeFoldsAnswerWithNoAuthorLogin(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("an authorless answer must still fold:\n%s", out)
	}
}

func TestResumeFoldSkipsAnAlreadyFoldedBody(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	foldedBody := "- [x] fix the leak\n\n## Clarifications (folded from the comment thread)\n\n> old stuff\n"
	writeStubData(t, data, "state-95", fmt.Sprintf(
		`{"title":"Drain the queue","state":"open","body":%q,"labels":[{"name":"needs-human"}]}`, foldedBody))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "Clarifications") {
		t.Fatalf("an already-folded body must not fold again:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("already folded: must not edit the body:\n%s", ghLog)
	}
}

func TestResumeDryRunPreviewsTheFold(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"1. A — token.","createdAt":"2026-12-07T23:00:00Z"}`, clarQuestion95)))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "+## Clarifications (folded from the comment thread)") {
		t.Fatalf("dry-run missing the fold preview:\n%s", out)
	}
	if !containsWholeLine(out, "+> 1. A — token.") {
		t.Fatalf("dry-run missing the quoted reply:\n%s", out)
	}
	if !containsWholeLine(out, "queue: dry-run — nothing done") {
		t.Fatalf("dry-run missing the nothing-done line:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "gh issue edit") || strings.Contains(ghLog, "gh issue comment") {
		t.Fatalf("dry-run must not write:\n%s", ghLog)
	}
}

func TestQuoteForBody(t *testing.T) {
	cases := []struct{ in, want string }{
		{"line one\nline two", "> line one\n> line two\n"},
		{"a\n\nb", "> a\n>\n> b\n"},
		{"trailing\n", "> trailing\n"},
	}
	for _, c := range cases {
		if got := quoteForBody(c.in); got != c.want {
			t.Fatalf("quoteForBody(%q):\nwant: %q\ngot:  %q", c.in, c.want, got)
		}
	}
}

func TestClarificationSectionRendersQuotedRounds(t *testing.T) {
	rounds := []clarRound{
		{question: clarQuestion95, answers: []clarReply{{body: "1. A — token."}}},
		{question: "**Question for the human:**\n\n2. X or Y?", answers: []clarReply{{body: "2. Y"}, {body: "also, Z stays"}}},
	}
	want := `## Clarifications (folded from the comment thread)

**Asked (round 1):**

> **Question for the human:**
>
> 1. Auth by token or keychain? A: token — simplest; B: keychain — safer.
>
> I will default to A once answered.

**Reply:**

> 1. A — token.

**Asked (round 2):**

> **Question for the human:**
>
> 2. X or Y?

**Reply:**

> 2. Y

> also, Z stays

_Folded 2026-12-07 23:59 UTC by the queue drainer._`
	if got := clarificationSection("2026-12-07 23:59 UTC", rounds); got != want {
		t.Fatalf("clarificationSection:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestResumeReceiptStampIsLocalTime(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("TZ", "EST5EDT")
	writeStubData(t, data, "state-95", resumeState("OPEN", `{"name":"needs-human"}`))
	writeStubData(t, data, "labels-95", `{"labels":[{"name":"needs-human"}]}`)

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	if _, err := Resume(env, []string{"95", "operator, rerun the e2e"}); err != nil {
		t.Fatal(err)
	}

	logs, err := filepath.Glob(filepath.Join(logDir, "issue-95-2026*-resume.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one resume log in %s, got %v", logDir, logs)
	}
	stamp := strings.TrimSuffix(logStamp(logs[0]), "-resume")
	parsed, err := time.ParseInLocation("20060102-150405", stamp, time.Local)
	if err != nil {
		t.Fatalf("stamp %q: %v", stamp, err)
	}
	if skew := time.Since(parsed); skew < -2*time.Second || skew > 2*time.Second {
		t.Fatalf("receipt stamp %q is %s away from local now — the UTC stamp leaked into the file name", stamp, skew)
	}
}

// #980 fixtures: keycap-emoji question bodies and the exact strings the
// drainer posts back (the 📝 receipt and the ask-again comment, spelled
// out so tests can pre-seed them verbatim for the exactly-once cases
// and match them as gh-log fragments otherwise).
const clarKeycapTwoQuestions = "**Question for the human:**\n\n1. Auth? 1️⃣ token — simplest; 2️⃣ keychain — safer.\n\n2. Runner? 1️⃣ docker — fast; 2️⃣ podman — rootless.\n"

const clarKeycapOneQuestion = "**Question for the human:**\n\nSandbox? 1️⃣ docker — fast; 2️⃣ podman — rootless.\n"

const clarReplyTwoQuestions = "Q1: 2️⃣, Q2: 1️⃣"

const clarAckTwoQuestions = "📝 Recorded: Q1 → 2️⃣ keychain — safer; Q2 → 1️⃣ docker — fast\n\nThe parsed choices are folded into the issue body. This reply is a receipt, not an answer."

const clarAskFive = "Queue drainer: ⚠️ could not read a numbered answer in the reply above:\n\n- round 1 reply \"5\": option 5️⃣ is not listed for Q1\n\nReply again with a listed option number — `Q1: 1️⃣` — or write a plain-text answer.\nNothing was folded or relabeled; the issue stays `needs-human`."

func TestResumeFoldsParsedKeycapAnswers(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh",
		`if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":%q,"createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapTwoQuestions, clarReplyTwoQuestions)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: appended the folded clarification Q&A to the end of the body",
		"queue: issue #95: 📝 recorded-answers ack posted",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "--body 📝 Recorded:"); n != 1 {
		t.Fatalf("the 📝 receipt must be posted exactly once, found %d:\n%s", n, ghLog)
	}
	if !containsFragment(ghLog, "gh issue comment 95 --repo mlhamel/factory --body 📝 Recorded: Q1 → 2️⃣ keychain — safer; Q2 → 1️⃣ docker — fast") {
		t.Fatalf("gh log missing the 📝 receipt:\n%s", ghLog)
	}
	if !containsWholeLine(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; folded the answered clarification Q&A into the body (acknowledged with 📝).") {
		t.Fatalf("gh log missing the ack-aware audit comment:\n%s", ghLog)
	}

	payload, err := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\\n\\(.title // \"\")\"")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Clarifications (folded from the comment thread)",
		"**Asked (round 1):**",
		"> Q1: 2️⃣, Q2: 1️⃣",
		"**Chosen (parsed):**",
		"- Q1 → keychain — safer",
		"- Q2 → docker — fast",
	} {
		if !strings.Contains(payload, want) {
			t.Fatalf("the retry session would miss %q:\n%s", want, payload)
		}
	}
}

func TestResumeParsesBareDigitReply(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"2","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: appended the folded clarification Q&A to the end of the body",
		"queue: issue #95: 📝 recorded-answers ack posted",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(ghLog, "gh issue comment 95 --repo mlhamel/factory --body 📝 Recorded: Q1 → 2️⃣ podman — rootless") {
		t.Fatalf("gh log missing the single-pick 📝 receipt:\n%s", ghLog)
	}
}

func TestResumeParsesKeycapProseReply(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"1️⃣ — go with docker first","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: 📝 recorded-answers ack posted") {
		t.Fatalf("keycap + prose must parse as a pick:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(ghLog, "gh issue comment 95 --repo mlhamel/factory --body 📝 Recorded: Q1 → 1️⃣ docker — fast") {
		t.Fatalf("gh log missing the keycap+prose 📝 receipt:\n%s", ghLog)
	}
}

func TestResumeFoldsNumberPlusProseAsFreeText(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh",
		`if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"2 use the token","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: appended the folded clarification Q&A to the end of the body",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{
		"📝 recorded-answers ack posted",
		"posted the ask-again comment",
	} {
		if strings.Contains(out, banned) {
			t.Fatalf("a digit plus prose is free text, not a numbered answer — must not %q:\n%s", banned, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{
		"--body 📝 Recorded:",
		"⚠️ could not read a numbered answer",
		"acknowledged with 📝",
	} {
		if strings.Contains(ghLog, banned) {
			t.Fatalf("a digit plus prose is free text — gh log must not contain %q:\n%s", banned, ghLog)
		}
	}

	payload, err := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\\n\\(.title // \"\")\"")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"## Clarifications (folded from the comment thread)",
		"**Asked (round 1):**",
		"**Reply:**",
		"> 2 use the token",
	} {
		if !strings.Contains(payload, want) {
			t.Fatalf("the retry session would miss the verbatim free-text fold %q:\n%s", want, payload)
		}
	}
	if strings.Contains(payload, "**Chosen (parsed):**") {
		t.Fatalf("free text is never restated as a parsed pick:\n%s", payload)
	}
}

func TestResumeUnreadableNumberedAnswerAsksAgain(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"5","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: posted the ask-again comment",
		"queue: issue #95: unreadable numbered answer — nothing folded or relabeled; the issue stays needs-human",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}
	for _, banned := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: audit comment posted",
		"appended the folded clarification",
	} {
		if strings.Contains(out, banned) {
			t.Fatalf("an unreadable answer must stop the resume before %q:\n%s", banned, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: ⚠️ could not read a numbered answer in the reply above:") {
		t.Fatalf("gh log missing the ask-again opening:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "- round 1 reply \"5\": option 5️⃣ is not listed for Q1") {
		t.Fatalf("gh log missing the problem line:\n%s", ghLog)
	}
	if !containsFragment(ghLog, "Nothing was folded or relabeled; the issue stays `needs-human`.") {
		t.Fatalf("gh log missing the ask-again footer:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("no fold may be appended for an unreadable answer:\n%s", ghLog)
	}
	if strings.Contains(ghLog, "--body Queue drainer: operator resumed") {
		t.Fatalf("no audit comment may be posted for an unreadable answer:\n%s", ghLog)
	}
}

func TestResumeDoesNotRepeatTheAskAgainComment(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"5","createdAt":"2026-12-07T23:00:00Z"},
{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T23:05:00Z"}`, clarKeycapOneQuestion, clarAskFive)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: the ask-again comment is already in the thread — not repeated",
		"queue: issue #95: unreadable numbered answer — nothing folded or relabeled; the issue stays needs-human",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "--body Queue drainer: ⚠️"); n != 0 {
		t.Fatalf("the identical ask-again comment is already in the thread — no re-post, found %d:\n%s", n, ghLog)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("no fold may be appended while the thread is asked again:\n%s", ghLog)
	}
}

func TestResumeIgnoresARepeatedReceipt(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":%q,"createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapTwoQuestions, clarAckTwoQuestions)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: relabeled needs-human → agent-ready",
		"queue: issue #95: no message given — the body stays as is",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "--body 📝 Recorded:"); n != 0 {
		t.Fatalf("a pasted 📝 receipt is a receipt, not an answer — nothing to acknowledge, found %d receipt posts:\n%s", n, ghLog)
	}
	if strings.Contains(ghLog, "--body-file") {
		t.Fatalf("a receipt is not an answer — the body must stay as is:\n%s", ghLog)
	}
	if strings.Contains(out, "acknowledged with") {
		t.Fatalf("nothing was parsed — the audit must not claim an ack:\n%s", out)
	}
}

func TestResumeDoesNotRepostTheAck(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:10:00Z"},
{"author":{"login":"mlhamel"},"body":%q,"createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapTwoQuestions, clarAckTwoQuestions, clarReplyTwoQuestions)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("the answers still fold:\n%s", out)
	}
	if strings.Contains(out, "📝 recorded-answers ack posted") {
		t.Fatalf("the identical receipt is already in the thread:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "--body 📝 Recorded:"); n != 0 {
		t.Fatalf("the receipt must be posted once, ever — found %d posts:\n%s", n, ghLog)
	}
	if !containsWholeLine(ghLog, "gh issue comment 95 --repo mlhamel/factory --body Queue drainer: operator resumed this issue — relabeled needs-human → agent-ready; folded the answered clarification Q&A into the body.") {
		t.Fatalf("the ack-aware audit clause must name only receipts this resume posted:\n%s", ghLog)
	}
}

func TestResumeDryRunPreviewsTheAskAgain(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"author":{"login":"mlhamel"},"body":"5","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
	out, err := Resume(env, []string{"95", "operator, rerun the e2e", "--dry-run"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"queue: issue #95: unreadable numbered answer — no relabel, no fold, no operator note; would post:",
		"+- round 1 reply \"5\": option 5️⃣ is not listed for Q1",
		"+Reply again with a listed option number — `Q1: 1️⃣` — or write a plain-text answer.",
		"queue: issue #95: the issue would stay needs-human",
		"queue: dry-run — nothing done",
	} {
		if !containsWholeLine(out, want) {
			t.Fatalf("dry-run output missing %q:\n%s", want, out)
		}
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--body") {
		t.Fatalf("dry-run must not post anything:\n%s", ghLog)
	}
}

// #984 fixtures and tests: the drainer adds one 👍 (REST content=+1)
// reaction per answer comment whose round was accepted, before the 📝
// receipt lands — skipped for free-text replies, on the ask-again path,
// for bot-authored comments, and when the bot's own reaction is
// already there (GET pre-check). A failing reaction API is a WARNING,
// never a blocker.

const reactGetPath = "gh api repos/mlhamel/factory/issues/comments/9015/reactions -f content=+1"

const reactPostPath = "gh api repos/mlhamel/factory/issues/comments/9015/reactions --method POST -f content=+1"

// clarReplyOneQuestion is the single-question round's answer: a bare
// digit as the whole comment (the #980 bare-digit carve-out).
const clarReplyOneQuestion = "2"

// reactTestEnv shapes the Env with a BotUser so the pre-check's login
// normalization (bare `mlhamel-factory-agent` vs `[bot]`) is exercised
// the way production always runs.
func reactTestEnv(t *testing.T, tokenPath string) *Env {
	return &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath,
		Labels: defaultLabels, BotUser: defaultBotUser}
}

func TestResumeReactsOnParsedAnswer(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":%q,"createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion, clarReplyOneQuestion)))

	env := reactTestEnv(t, tokenPath)
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, reactGetPath); n != 1 {
		t.Fatalf("want exactly one reaction pre-check GET, found %d:\n%s", n, ghLog)
	}
	if n := strings.Count(ghLog, reactPostPath); n != 1 {
		t.Fatalf("want exactly one reaction POST, found %d:\n%s", n, ghLog)
	}
	if !containsWholeLine(out, "queue: issue #95: 👍 answer reaction added on comment 9015") {
		t.Fatalf("output missing the reaction line:\n%s", out)
	}
	// The reaction precedes the 📝 receipt in the flow; the receipt is
	// still posted, and the fold still lands.
	if n := strings.Count(ghLog, "--body 📝 Recorded:"); n != 1 {
		t.Fatalf("the 📝 receipt must still be posted exactly once, found %d:\n%s", n, ghLog)
	}
	if !containsWholeLine(out, "queue: issue #95: 📝 recorded-answers ack posted") {
		t.Fatalf("output missing the ack line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("output missing the fold line:\n%s", out)
	}
}

func TestResumeReactsOnCompactMultiQuestionAnswer(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":%q,"createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapTwoQuestions, clarReplyTwoQuestions)))

	env := reactTestEnv(t, tokenPath)
	if _, err := Resume(env, []string{"95"}); err != nil {
		t.Fatal(err)
	}

	// One comment carries both picks — one reaction total.
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, reactPostPath); n != 1 {
		t.Fatalf("the compact multi-question answer earns exactly one reaction, found %d:\n%s", n, ghLog)
	}
	if !containsFragment(ghLog, "gh issue comment 95 --repo mlhamel/factory --body 📝 Recorded: Q1 → 2️⃣ keychain — safer; Q2 → 1️⃣ docker — fast") {
		t.Fatalf("gh log missing the multi-question 📝 receipt:\n%s", ghLog)
	}
}

func TestResumeReactsOnEachAlignedReply(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh", `if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":"2","createdAt":"2026-12-07T23:00:00Z"},
{"id":9016,"author":{"login":"mlhamel"},"body":"I confirm — 2️⃣ podman — rootless.","createdAt":"2026-12-07T23:02:00Z"}`, clarKeycapOneQuestion)))

	env := reactTestEnv(t, tokenPath)
	if _, err := Resume(env, []string{"95"}); err != nil {
		t.Fatal(err)
	}

	// Two aligned replies in one accepted round: one reaction each —
	// the bare digit on 9015, the repeating follow-up on 9016.
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"gh api repos/mlhamel/factory/issues/comments/9015/reactions --method POST -f content=+1",
		"gh api repos/mlhamel/factory/issues/comments/9016/reactions --method POST -f content=+1",
	} {
		if n := strings.Count(ghLog, p); n != 1 {
			t.Fatalf("want exactly one POST for %q, found %d:\n%s", p, n, ghLog)
		}
	}
	// The "I confirm" reply repeats the same pick, so the round stays
	// aligned and both replies parse: assert the fold carries both.
	payload, err := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\"")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"> 2", "> I confirm — 2️⃣ podman — rootless."} {
		if !strings.Contains(payload, want) {
			t.Fatalf("the fold must carry every reply, missing %q:\n%s", want, payload)
		}
	}
}

func TestResumeSkipsReactionOnUnparsedRound(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":"5","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := reactTestEnv(t, tokenPath)
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	// #980's ask-again path: no fold, no receipt, and — new in #984 —
	// no success reaction for an answer the drainer did not accept.
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "api") {
		t.Fatalf("an unparsed round must never touch the reaction API:\n%s", ghLog)
	}
	if strings.Contains(out, "reaction added") {
		t.Fatalf("an unparsed round must not earn a reaction:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #95: unreadable numbered answer — nothing folded or relabeled; the issue stays needs-human") {
		t.Fatalf("output missing the ask-again path:\n%s", out)
	}
}

func TestResumeNeverReactsToBotAuthoredAnswer(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9016,"author":{"login":"github-actions[bot]"},"body":"2","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := reactTestEnv(t, tokenPath)
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}
	// A bot-authored "2" is not an operator answer (#980): nothing is
	// answered, so there is no reaction to hand out either.
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "api") {
		t.Fatalf("a bot-authored comment must never be reacted on:\n%s", ghLog)
	}
	if strings.Contains(out, "📝 recorded-answers ack posted") {
		t.Fatalf("a bot-authored comment must not trigger the receipt:\n%s", out)
	}
}

func TestResumeReactionPreCheckSkipsKnownReaction(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubGh(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":"2","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))
	// The pass that crashed after reacting, replayed: the list already
	// carries the bot's 👍 (bare login, as GitHub serves it live).
	writeStubData(t, data, "reaction-9015", `[{"user":{"login":"mlhamel-factory-agent"},"content":"+1"}]`)

	env := reactTestEnv(t, tokenPath)
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatal(err)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, reactGetPath); n != 1 {
		t.Fatalf("want exactly one pre-check GET, found %d:\n%s", n, ghLog)
	}
	if n := strings.Count(ghLog, reactPostPath); n != 0 {
		t.Fatalf("a pre-existing 👍 must skip the POST, found %d:\n%s", n, ghLog)
	}
	if !containsWholeLine(out, "queue: issue #95: 👍 answer reaction already on comment 9015") {
		t.Fatalf("output missing the already-reacted line:\n%s", out)
	}
	// The receipt is still owed when the pass it was posted on never
	// ran to completion.
	if !containsWholeLine(out, "queue: issue #95: 📝 recorded-answers ack posted") {
		t.Fatalf("output missing the ack line:\n%s", out)
	}
}

func TestResumeReactionFailureWarnsAndContinues(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubBin(t, bin, "gh", `if [ "$1" = "issue" ] && [ "$2" = "edit" ]; then
  prev=""
  for a in "$@"; do
    if [ "$prev" = "--body-file" ]; then jq -Rs '{body: ., title: "Drain the queue"}' "$a" > "${GH_STUB_DATA:?}/body-95"; fi
    prev="$a"
  done
fi
`+ghStubBody)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("GH_STUB_REACT_RC", "1")
	writeStubData(t, data, "state-95", resumeState("open", `{"name":"needs-human"}`))
	writeStubData(t, data, "comments-95", clarCommentsFixture(fmt.Sprintf(
		`{"author":{"login":"mlhamel-factory-agent[bot]"},"body":%q,"createdAt":"2026-12-07T22:05:00Z"},
{"id":9015,"author":{"login":"mlhamel"},"body":"2","createdAt":"2026-12-07T23:00:00Z"}`, clarKeycapOneQuestion)))

	env := reactTestEnv(t, tokenPath)
	out, err := Resume(env, []string{"95"})
	if err != nil {
		t.Fatalf("a failed reaction must not fail the resume: %v\n%s", err, out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, reactPostPath); n != 1 {
		t.Fatalf("want exactly one attempted POST, found %d:\n%s", n, ghLog)
	}
	if !containsWholeLine(out, "queue: WARNING could not react 👍 on answer comment 9015 (exit status 1: gh: API rate limit exceeded for installation)") {
		t.Fatalf("output missing the reaction WARNING:\n%s", out)
	}
	// The WARNING buys nothing: the receipt, the fold and the relabel
	// all still land, and the resume is a success.
	if !containsWholeLine(out, "queue: issue #95: 📝 recorded-answers ack posted") {
		t.Fatalf("output missing the ack line:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #95: appended the folded clarification Q&A to the end of the body") {
		t.Fatalf("output missing the fold line:\n%s", out)
	}
	// The answer is recorded in the body regardless of the reaction.
	payload, perr := ghFatal(env, "issue", "view", "95", "--repo", "mlhamel/factory", "--json", "body,title",
		"--jq", "\"\\(.body // \"\")\"")
	if perr != nil {
		t.Fatal(perr)
	}
	if !strings.Contains(payload, `**Chosen (parsed):**\n- Q1 → podman — rootless`) {
		t.Fatalf("the answer must be recorded despite the failed reaction:\n%s", payload)
	}
}
