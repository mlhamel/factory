package triage

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/testgh"
)

const tokenStubBody = `if [ "$1" = token ]; then
  printf 'v1.stub-installation-token\n'
  exit 0
fi
if [ "$1" != "gh" ]; then
  echo "stub: expected first arg gh, got: $*" >&2
  exit 9
fi
shift
exec gh "$@"`

const triageStubOpencode = `echo "session: $*" >> "${STUB_OPENCODE_LOG:?}"
if [ -n "${TRIAGE_STUB_TRANSCRIPT:-}" ]; then
  printf '%s\n' "$TRIAGE_STUB_TRANSCRIPT"
fi
work="${TRIAGE_STUB_WORK:?}"
mkdir -p "$work"
if [ "${TRIAGE_STUB_NO_DIGEST:-0}" = "1" ]; then
  :
else
  printf '%s\n' "${TRIAGE_STUB_DIGEST:-digest placeholder}" > "$work/digest.md"
fi
printf '%s' "${TRIAGE_STUB_ACTIONS:-}" > "$work/actions.jsonl"
if [ -n "${TRIAGE_STUB_ISSUE:-}" ]; then
  printf '%s\n' "${TRIAGE_STUB_EVAL:-verdict: ready to drain}" > "$work/$TRIAGE_STUB_ISSUE"
fi
exit "${STUB_OPENCODE_RC:-0}"`

const appliedActions = `{"action":"label","issue":12,"label":"duplicate","body":"same root cause as #34"}
{"action":"comment","issue":34,"body":"refined — warm the opencode cache right after install"}
{"action":"edit","issue":34,"title":"Warm the opencode cache after install"}
{"action":"label","issue":34,"label":"wontfix","body":"stale — the premise is gone"}
{"action":"close","issue":12,"label":"duplicate","body":"Duplicate of #34 — keeping #34."}`

const twoIssuePile = `[
  {"number": 12, "title": "Flaky retry hook", "createdAt": "2026-11-01T10:00:00Z", "updatedAt": "2026-11-20T10:00:00Z", "labels": [{"name": "needs-triage"}], "body": "Add a retry hook around the fetch step."},
  {"number": 34, "title": "Cache warmup", "createdAt": "2026-11-10T08:00:00Z", "updatedAt": "2026-11-28T08:00:00Z", "labels": [{"name": "needs-triage"}, {"name": "p2"}], "body": "Warm the opencode cache before the pass."}
]`

const emptyPile = `[]`

// stubPath is the triage harness PATH dir. Disposition for #413: it
// KEEPS the single-dir layout, unlike internal/queue's stubPath which
// splits PATH (stubs/) from the data root — because this dir already
// holds only executables: the sed/cat/jq/sleep/mkdir/grep symlinks and
// the stub files testgh.StubGh/StubBin write at its root. Every data
// path lives elsewhere — stub logs in their own t.TempDir() (envLog),
// HOME/RepoDir in another — so no scratch/data join ever lands under
// PATH and the queue contract's constraint cannot bite here. If a
// future triage fixture ever needs directory layouts under PATH, it
// must adopt the queue split instead.
func stubPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"sed", "cat", "jq", "sleep", "mkdir", "grep"} {
		src, err := filepath.EvalSymlinks("/usr/bin/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	return dir
}

func pinXdgEmpty(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
}

func envLog(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(name))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return string(data)
}

func triageEnv(t *testing.T) (*queue.Env, string) {
	t.Helper()
	dir := stubPath(t)
	testgh.StubGh(t, dir)
	tokenPath := filepath.Join(dir, "gh-app-token")
	testgh.StubBin(t, dir, "gh-app-token", tokenStubBody)
	testgh.StubBin(t, dir, "opencode", triageStubOpencode)
	logs := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(logs, "gh.log"))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(logs, "opencode.log"))
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("TRIAGE_STUB_WORK", filepath.Join(home, ".opencode", "tmp", triageWorkName))
	data := testgh.GhData(t)
	testgh.WriteStubData(t, data, "triage-pile.json", twoIssuePile)
	return &queue.Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		RepoDir:  home,
		LogDir:   home,
		TokenBin: tokenPath,
		Labels:   queue.Labels{Triage: "needs-triage"},
	}, data
}

func TestTriageDigestPostsToStandingIssue(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage: digest over 2 needs-triage issues") {
		t.Errorf("out missing the digest preamble:\n%s", out)
	}
	if !strings.Contains(out, "digest done — posted to #99") {
		t.Errorf("out missing the done line:\n%s", out)
	}

	prompt := envLog(t, "STUB_OPENCODE_LOG")
	for _, want := range []string{
		`"number": 12`, `"number": 34`,
		"Add a retry hook around the fetch step.",
		"Warm the opencode cache before the pass.",
		"Ranked shortlist", "#99", "needs-triage",
		"Oldest-queue audit",
		"The one-line justification in the close body IS the inventory",
		"mlhamel--factory triage digest",
		"duplicate, invalid, wontfix or a priority", `{"action":"label","issue":N,"label":"P2"`,
		"exactly one priority label per issue", `"action":"split"`,
		"never runs the clarification pass and never resolves ambiguity",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	for _, want := range []string{"digest.md", "actions.jsonl"} {
		p := filepath.Join(triageWorkdir(e.RepoDir), want)
		if !strings.Contains(prompt, p) {
			t.Errorf("prompt must hand over the work file %q", p)
		}
	}

	gh := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(gh, "issue list --repo mlhamel/factory --state open --label needs-triage --limit 200 --json number,title,createdAt,updatedAt,labels,body") {
		t.Errorf("gh log missing the pile listing:\n%s", gh)
	}
	if !strings.Contains(gh, `--search "Triage digest (weekly)" in:title`) {
		t.Errorf("gh log missing the digest search:\n%s", gh)
	}
	if strings.Contains(gh, "issue create") || strings.Contains(gh, "issue edit") {
		t.Errorf("the digest must not create or edit issues:\n%s", gh)
	}
}

func TestTriageCreatesMissingLogDir(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	e.LogDir = filepath.Join(e.LogDir, "state", "logs")

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues with a missing LogDir: %v\n%s", err, out)
	}
	entries, err := filepath.Glob(filepath.Join(e.LogDir, "triage-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("want exactly one triage session log under %s, got %v", e.LogDir, entries)
	}
}

func TestTriageCreatesStandingDigestIssue(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_CREATE", "https://github.com/mlhamel/factory/issues/77")

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done — posted to #77") {
		t.Errorf("out:\n%s", out)
	}

	prompt := envLog(t, "STUB_OPENCODE_LOG")
	if !strings.Contains(prompt, "#77") {
		t.Errorf("prompt must name the fresh digest issue:\n%s", prompt)
	}

	gh := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(gh, "issue create --repo mlhamel/factory --title Triage digest (weekly)") {
		t.Errorf("gh log missing the digest issue create:\n%s", gh)
	}
	if !strings.Contains(gh, TriageDigestMarker) {
		t.Errorf("the created digest issue must carry the body marker:\n%s", gh)
	}
}

func TestTriageFailedSessionStopsAndSaysRetry(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("STUB_OPENCODE_RC", "3")

	out, err := Issues(e, nil)
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), "exited 3") {
		t.Errorf("err missing the session exit:\n%v", err)
	}
	if !strings.Contains(err.Error(), "re-run factory triage issues") {
		t.Errorf("err missing the retry hint:\n%v", err)
	}
	if strings.Contains(out, "digest done") {
		t.Errorf("a failed session must not claim done:\n%s", out)
	}
}

func TestTriageEmptyPileDigestsNothing(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "triage-pile.json", emptyPile)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "no open needs-triage issues — nothing to digest") {
		t.Errorf("out:\n%s", out)
	}
	if _, serr := os.Stat(os.Getenv("STUB_OPENCODE_LOG")); !os.IsNotExist(serr) {
		t.Errorf("the empty pile must not open a digest session: %v", serr)
	}
	gh := envLog(t, "GH_STUB_LOG")
	if strings.Contains(gh, "issue create") || strings.Contains(gh, "--search") {
		t.Errorf("the empty pile must not touch the digest issue:\n%s", gh)
	}
}

func TestTriageRejectsUnknownArgs(t *testing.T) {
	e, _ := triageEnv(t)

	out, err := Issues(e, []string{"--force"})
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), `unknown argument "--force"`) {
		t.Errorf("err:\n%v", err)
	}

	out, err = Issues(e, []string{"--dry-run", "--force"})
	if err == nil || !strings.Contains(err.Error(), `unknown argument "--force"`) {
		t.Errorf("--dry-run must not launder --force: %v %s", err, out)
	}
}

func writeCallerWorkflow(t *testing.T, home, cron string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".github", "workflows"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "on:\n  workflow_dispatch:\n"
	if cron != "" {
		body = "on:\n  schedule:\n    - cron: \"" + cron + "\" # Monday 13:00 UTC = 08:00 Montréal\n"
	}
	if err := os.WriteFile(filepath.Join(home, ".github", "workflows", "triage.yml"),
		[]byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func dryRunZeroWrites(t *testing.T) {
	t.Helper()
	if _, serr := os.Stat(os.Getenv("STUB_OPENCODE_LOG")); !os.IsNotExist(serr) {
		t.Errorf("a dry run must not launch a session: %v", serr)
	}
	if _, serr := os.Stat(os.Getenv("TRIAGE_STUB_WORK")); !os.IsNotExist(serr) {
		t.Errorf("a dry run must not prepare the session work dir: %v", serr)
	}
	for _, line := range strings.Split(envLog(t, "GH_STUB_LOG"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if !strings.HasPrefix(line, "gh issue list ") && !strings.HasPrefix(line, "gh issue view ") {
			t.Errorf("every dry-run gh call must be a read, got: %s", line)
		}
	}
}

func TestTriageDryRunScheduleDueAndPile(t *testing.T) {
	e, _ := triageEnv(t)
	writeCallerWorkflow(t, e.RepoDir, "0 13 * * 1")

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, `triage-dry: schedule cron "0 13 * * 1" — next Mon `) {
		t.Errorf("out missing the schedule line:\n%s", out)
	}
	m := regexp.MustCompile(`next Mon (\d{4}-\d{2}-\d{2}) (\d{2}):(\d{2}) UTC`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("out missing the projected date:\n%s", out)
	}
	next, perr := time.Parse("2006-01-02 15:04", m[1]+" "+m[2]+":"+m[3])
	if perr != nil {
		t.Fatalf("projected date %q %q: %v", m[1], m[2], perr)
	}
	now := time.Now().UTC()
	if next.Weekday() != time.Monday || next.Hour() != 13 || next.Minute() != 0 {
		t.Errorf("projection is not Monday 13:00 UTC: %s", next)
	}
	if !next.After(now) || next.After(now.Add(8*24*time.Hour)) {
		t.Errorf("projection %s is not strictly after %s within a week", next, now)
	}
	if !strings.Contains(out, "triage-dry: due yes — an invocation always runs the pass; the weekly gate is the cron in .github/workflows/triage.yml") {
		t.Errorf("out missing the due line:\n%s", out)
	}
	if !strings.Contains(out, "triage-dry: pile 2 open needs-triage issues") {
		t.Errorf("out missing the pile line:\n%s", out)
	}
	if !strings.Contains(out, "triage-dry: digest none — the standing issue would be created") {
		t.Errorf("out missing the would-create line:\n%s", out)
	}
	if !strings.Contains(out, "triage-dry: ok writes=0 sessions=0") {
		t.Errorf("out missing the final line:\n%s", out)
	}
	dryRunZeroWrites(t)
}

func TestTriageDryRunScheduleUnknown(t *testing.T) {
	e, _ := triageEnv(t)

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: schedule unknown — .github/workflows/triage.yml is not readable in this checkout") {
		t.Errorf("out missing the unreadable-workflow line:\n%s", out)
	}

	writeCallerWorkflow(t, e.RepoDir, "5 4 * * *")
	out, err = Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, `triage-dry: schedule unknown — cron "5 4 * * *" is not a single weekly time (m h * * d)`) {
		t.Errorf("out missing the non-weekly line:\n%s", out)
	}

	writeCallerWorkflow(t, e.RepoDir, "")
	out, err = Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: schedule unknown — no cron entry in .github/workflows/triage.yml") {
		t.Errorf("out missing the no-cron line:\n%s", out)
	}

	writeCallerWorkflow(t, e.RepoDir, "-1 -1 * * -1")
	out, err = Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, `triage-dry: schedule unknown — cron "-1 -1 * * -1" is not a single weekly time (m h * * d)`) {
		t.Errorf("out missing the negative-cron line:\n%s", out)
	}
}

func TestTriageDryRunEmptyPile(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "triage-pile.json", emptyPile)

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: no open needs-triage issues — nothing to digest") {
		t.Errorf("out:\n%s", out)
	}
	if strings.Contains(out, "triage-dry: digest") {
		t.Errorf("an empty pile must skip the digest search:\n%s", out)
	}
	if !strings.Contains(out, "triage-dry: ok writes=0 sessions=0") {
		t.Errorf("out missing the final line:\n%s", out)
	}
	if strings.Contains(envLog(t, "GH_STUB_LOG"), "--search") {
		t.Errorf("the empty pile must not touch the digest issue")
	}
	dryRunZeroWrites(t)
}

func TestTriageDryRunDigestAbsentWritesNothing(t *testing.T) {
	e, _ := triageEnv(t)

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: digest none — the standing issue would be created") {
		t.Errorf("out:\n%s", out)
	}
	gh := envLog(t, "GH_STUB_LOG")
	if strings.Contains(gh, "issue create") || strings.Contains(gh, "issue comment") {
		t.Errorf("a dry run must not write to GitHub:\n%s", gh)
	}
	dryRunZeroWrites(t)
}

func TestTriageDryRunDigestStanding(t *testing.T) {
	e, data := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "300")
	testgh.WriteStubData(t, data, "body-300",
		`{"body": "<!-- factory-triage-digest --> standing home", "updatedAt": "2026-12-06T13:00:00Z"}`)

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: digest #300 standing (updated 2026-12-06T13:00:00Z) — the pass comment would be posted there") {
		t.Errorf("out:\n%s", out)
	}
	if strings.Contains(out, "digest-corrupt") || strings.Contains(out, "digest-multiple") {
		t.Errorf("out over-reports the digest state:\n%s", out)
	}
	dryRunZeroWrites(t)
}

func TestTriageDryRunDigestCorrupt(t *testing.T) {
	e, data := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "300")
	testgh.WriteStubData(t, data, "body-300",
		`{"body": "the marker is gone", "updatedAt": "2026-12-06T13:00:00Z"}`)

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: digest-corrupt #300 — the body lost the factory-triage-digest marker; the next real pass would create a duplicate") {
		t.Errorf("out:\n%s", out)
	}
	dryRunZeroWrites(t)
}

func TestTriageDryRunDigestMultiple(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "301 300")

	out, err := Issues(e, []string{"--dry-run"})
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "triage-dry: digest-multiple #300 #301 — more than one issue matches the standing digest; resolve before the next pass") {
		t.Errorf("out:\n%s", out)
	}
	if strings.Contains(envLog(t, "GH_STUB_LOG"), "issue view") {
		t.Errorf("a multiple match must be reported without probing each issue")
	}
	dryRunZeroWrites(t)
}

func readDigestComment(t *testing.T, e *queue.Env) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(triageWorkdir(e.RepoDir), "digest-comment.md"))
	if err != nil {
		t.Fatalf("digest-comment.md: %v", err)
	}
	return string(raw)
}

func TestTriageAppliesSessionActions(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — close it.")
	t.Setenv("TRIAGE_STUB_ACTIONS", appliedActions)
	prog := &bytes.Buffer{}
	e.Progress = prog

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done — posted to #99 — 5 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	for _, want := range []string{
		"issue edit 12 --repo mlhamel/factory --add-label duplicate",
		"issue comment 34 --repo mlhamel/factory --body-file",
		"issue edit 34 --repo mlhamel/factory --title Warm the opencode cache after install",
		"issue edit 34 --repo mlhamel/factory --add-label wontfix",
		"issue close 12 --repo mlhamel/factory --reason not planned",
		"issue comment 99 --repo mlhamel/factory --body-file",
	} {
		if !strings.Contains(gh, want) {
			t.Errorf("gh log missing %q:\n%s", want, gh)
		}
	}
	raw, err := os.ReadFile(filepath.Join(triageWorkdir(e.RepoDir), "comment-34.md"))
	if err != nil {
		t.Fatalf("comment file: %v", err)
	}
	if !strings.Contains(string(raw), "refined") {
		t.Errorf("comment body = %q", raw)
	}

	for _, want := range []string{
		"triage: applied #12 — labeled `duplicate`",
		"triage: applied #34 — commented",
		"triage: applied #34 — edited (title)",
		"triage: applied #34 — labeled `wontfix`",
		"triage: applied #12 — closed as `duplicate` (not planned)",
	} {
		if !strings.Contains(prog.String(), want) {
			t.Errorf("progress missing %q:\n%s", want, prog.String())
		}
	}
	if strings.Contains(gh, "--remove-label") {
		t.Errorf("a non-priority label must never clear needs-triage:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	for _, want := range []string{
		"## Ranked shortlist (decide now)",
		"#12 Flaky retry hook — high — close it.",
		"## Actions applied",
		"#12 — labeled `duplicate`",
		"#34 — commented",
		"#34 — edited (title)",
		"#34 — labeled `wontfix`",
		"#12 — closed as `duplicate` (not planned)",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
}

func TestTriageStreamsSessionTranscript(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_TRANSCRIPT", "ranking the pile — 44 needs-triage")
	prog := &bytes.Buffer{}
	e.Progress = prog

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(prog.String(), "ranking the pile — 44 needs-triage") {
		t.Errorf("progress missing session transcript:\n%s", prog.String())
	}
	if strings.Contains(out, "ranking the pile") {
		t.Errorf("out should not carry the teed transcript:\n%s", out)
	}
}

func TestTriageDryRunProposesWithoutWriting(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_ACTIONS", appliedActions)
	t.Setenv("QUEUE_TRIAGE_ACT", "0")

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done (dry run) — posted to #99 — 5 action(s) proposed, nothing applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	for _, banned := range []string{
		"issue edit 12", "issue edit 34", "issue comment 34",
		"issue close", "--add-label", "--reason not planned",
	} {
		if strings.Contains(gh, banned) {
			t.Errorf("dry run must not write, found %q:\n%s", banned, gh)
		}
	}
	if !strings.Contains(gh, "issue comment 99 --repo mlhamel/factory --body-file") {
		t.Errorf("the digest itself must still be posted:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	for _, want := range []string{
		"## Proposed (dry run)",
		"#12 — add label `duplicate`",
		"#34 — comment on the issue",
		"#34 — edit (title)",
		"#34 — add label `wontfix`",
		"#12 — close as `duplicate` (not planned)",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
}

func TestTriageListsRefusedActions(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"close","issue":12,"label":"wontfix","body":"superseded by the split children"}
{"action":"close","issue":34,"label":"spam","body":"not a thing we track"}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done — posted to #99 — 1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(gh, "issue close 12") {
		t.Errorf("a wontfix close runs, the gh log must show it:\n%s", gh)
	}
	if strings.Contains(gh, "issue close 34") {
		t.Errorf("a refused close must never run:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	for _, want := range []string{
		"#12 — closed as `wontfix` (not planned)",
		"## Refused (not executed)",
		"line 2: a close runs as duplicate, invalid or wontfix only",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
}

func TestTriageEnforcesCapsAndPile(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	var many strings.Builder
	for i := 0; i <= triageActionCap; i++ {
		fmt.Fprintf(&many, `{"action":"comment","issue":34,"body":"note %d"}`+"\n", i)
	}
	t.Setenv("TRIAGE_STUB_ACTIONS", strings.TrimSpace(many.String()))

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, fmt.Sprintf("digest done — posted to #99 — %d action(s) applied", triageActionCap)) {
		t.Errorf("out:\n%s", out)
	}
	if got := strings.Count(envLog(t, "GH_STUB_LOG"), "issue comment 34 --repo mlhamel/factory --body-file"); got != triageActionCap {
		t.Errorf("applied %d actions, want exactly %d", got, triageActionCap)
	}
	comment := readDigestComment(t, e)
	if !strings.Contains(comment, fmt.Sprintf("line %d: over the %d-action cap per run", triageActionCap+1, triageActionCap)) {
		t.Errorf("digest comment missing the cap refusal:\n%s", comment)
	}

	t.Setenv("TRIAGE_STUB_ACTIONS",
		`{"action":"split","issue":12,"children":[{"title":"a"},{"title":"b"},{"title":"c"},`+
			`{"title":"d"},{"title":"e"},{"title":"f"},{"title":"g"}]}`)
	if _, err := Issues(e, nil); err != nil {
		t.Fatalf("Issues (oversized split): %v", err)
	}
	comment = readDigestComment(t, e)
	if !strings.Contains(comment, "split needs 1 to 6 children, got 7") {
		t.Errorf("digest comment missing the child-cap refusal:\n%s", comment)
	}
	if strings.Contains(envLog(t, "GH_STUB_LOG"), "issue create") {
		t.Errorf("an oversized split must not create sub-issues:\n%s", envLog(t, "GH_STUB_LOG"))
	}

	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"comment","issue":999,"body":"spam"}`)
	if _, err := Issues(e, nil); err != nil {
		t.Fatalf("Issues (off-pile): %v", err)
	}
	comment = readDigestComment(t, e)
	if !strings.Contains(comment, "#999 is not on the triage pile") {
		t.Errorf("digest comment missing the pile refusal:\n%s", comment)
	}
	if strings.Contains(envLog(t, "GH_STUB_LOG"), "issue comment 999") {
		t.Errorf("an off-pile target must never be written:\n%s", envLog(t, "GH_STUB_LOG"))
	}
}

func TestTriageAppliesSplit(t *testing.T) {
	e, data := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("GH_STUB_TRIAGE_CREATE", "https://github.com/mlhamel/factory/issues/55")
	testgh.WriteStubData(t, data, "id-55", `{"id": 1234567}`)
	t.Setenv("TRIAGE_STUB_ACTIONS",
		`{"action":"split","issue":34,"children":[{"title":"Warm cache step","body":"after install"}]}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done — posted to #99 — 1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	for _, want := range []string{
		"issue create --repo mlhamel/factory --title Warm cache step",
		"api repos/mlhamel/factory/issues/55 --jq .id",
		"repos/mlhamel/factory/issues/34/sub_issues -F sub_issue_id=1234567",
		"issue comment 34 --repo mlhamel/factory --body-file",
	} {
		if !strings.Contains(gh, want) {
			t.Errorf("gh log missing %q:\n%s", want, gh)
		}
	}
	raw, err := os.ReadFile(filepath.Join(triageWorkdir(e.RepoDir), "split-34-parent.md"))
	if err != nil {
		t.Fatalf("split parent file: %v", err)
	}
	if !strings.Contains(string(raw), "Split into #55 as sub-issues") {
		t.Errorf("parent comment = %q", raw)
	}
	if !strings.Contains(readDigestComment(t, e), "#34 — split into #55") {
		t.Errorf("digest comment missing the split line:\n%s", readDigestComment(t, e))
	}
}

func TestTriageDigestFileMissingFails(t *testing.T) {
	e, _ := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_NO_DIGEST", "1")

	out, err := Issues(e, nil)
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), "the session wrote no digest.md") {
		t.Errorf("err:\n%v", err)
	}
	if strings.Contains(out, "digest done") {
		t.Errorf("out must not claim done:\n%s", out)
	}
	if strings.Contains(envLog(t, "GH_STUB_LOG"), "issue comment 99") {
		t.Errorf("nothing must be posted without the digest:\n%s", envLog(t, "GH_STUB_LOG"))
	}
}

func TestTriagePrioritiesLabelButNeverClose(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "labels-12", `{"labels":[{"name":"needs-triage"}]}`)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — decide now.")
	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"label","issue":12,"label":"P1"}
{"action":"close","issue":12,"label":"P1","body":"priority is not a close reason"}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "digest done — posted to #99 — 1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(gh, "issue edit 12 --repo mlhamel/factory --remove-label needs-triage --add-label P1") {
		t.Errorf("gh log missing the P1 label + needs-triage clear:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label P2") || strings.Contains(gh, "--remove-label P3") {
		t.Errorf("adding P1 must never clear an absent priority:\n%s", gh)
	}
	if strings.Contains(gh, "issue close 12") {
		t.Errorf("a priority close must never run:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	for _, want := range []string{
		"#12 — labeled `P1`, `needs-triage` cleared",
		"## Refused (not executed)",
		"line 2: a close runs as duplicate, invalid or wontfix only",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
}

func TestTriageWritesStepSummary(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "labels-12", `{"labels":[{"name":"needs-triage"}]}`)
	summary := filepath.Join(t.TempDir(), "summary.md")
	t.Setenv("GITHUB_STEP_SUMMARY", summary)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — decide now.")
	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"label","issue":12,"label":"P2"}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}
	raw, err := os.ReadFile(summary)
	if err != nil {
		t.Fatalf("step summary: %v", err)
	}
	for _, want := range []string{
		"## Triage digest — 1 action(s) applied",
		"## Actions applied",
		"#12 — labeled `P2`, `needs-triage` cleared",
		"#12 Flaky retry hook — high — decide now.",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("step summary missing %q:\n%s", want, raw)
		}
	}
	gh := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(gh, "issue edit 12 --repo mlhamel/factory --remove-label needs-triage --add-label P2") {
		t.Errorf("gh log missing the P2 label + needs-triage clear:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label P1") || strings.Contains(gh, "--remove-label P3") {
		t.Errorf("adding P2 must never clear an absent priority:\n%s", gh)
	}
}

func TestTriagePrioritySwapClearsOtherPriorities(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "triage-pile.json", `[
  {"number": 12, "title": "Flaky retry hook", "createdAt": "2026-11-01T10:00:00Z", "updatedAt": "2026-11-20T10:00:00Z", "labels": [{"name": "needs-triage"}, {"name": "P1"}, {"name": "P3"}], "body": "Add a retry hook around the fetch step."},
  {"number": 34, "title": "Cache warmup", "createdAt": "2026-11-10T08:00:00Z", "updatedAt": "2026-11-28T08:00:00Z", "labels": [{"name": "needs-triage"}, {"name": "p2"}], "body": "Warm the opencode cache before the pass."}
]`)
	testgh.WriteStubData(t, data, "labels-12", `{"labels":[{"name":"needs-triage"},{"name":"P1"},{"name":"P3"}]}`)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — decide now.")
	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"label","issue":12,"label":"P2"}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	want := "issue edit 12 --repo mlhamel/factory --remove-label needs-triage --remove-label P1 --remove-label P3 --add-label P2"
	if !strings.Contains(gh, want) {
		t.Errorf("gh log missing the P2 swap clearing P1 and P3:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label P2") {
		t.Errorf("the added priority must never clear itself:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label p2") {
		t.Errorf("issue 34's stray p2 must not leak into issue 12's swap:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	if !strings.Contains(comment, "#12 — labeled `P2`, `needs-triage` cleared, `P1` cleared, `P3` cleared") {
		t.Errorf("digest comment missing the cleared line:\n%s", comment)
	}
}

func TestTriagePrioritySwapClearsCaseVariants(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "triage-pile.json", `[
  {"number": 12, "title": "Flaky retry hook", "createdAt": "2026-11-01T10:00:00Z", "updatedAt": "2026-11-20T10:00:00Z", "labels": [{"name": "needs-triage"}, {"name": "p1"}, {"name": "P3"}, {"name": "p2"}], "body": "Add a retry hook around the fetch step."}
]`)
	testgh.WriteStubData(t, data, "labels-12", `{"labels":[{"name":"needs-triage"},{"name":"p1"},{"name":"P3"},{"name":"p2"}]}`)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — decide now.")
	t.Setenv("TRIAGE_STUB_ACTIONS", `{"action":"label","issue":12,"label":"P2"}`)

	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	if !strings.Contains(out, "1 action(s) applied") {
		t.Errorf("out:\n%s", out)
	}

	gh := envLog(t, "GH_STUB_LOG")
	want := "issue edit 12 --repo mlhamel/factory --remove-label needs-triage --remove-label p1 --remove-label P3 --remove-label p2 --add-label P2"
	if !strings.Contains(gh, want) {
		t.Errorf("gh log missing the P2 swap clearing case-variant priorities:\n%s", gh)
	}
	if strings.Contains(gh, "--remove-label P2") {
		t.Errorf("the canonical grant must never clear itself:\n%s", gh)
	}

	comment := readDigestComment(t, e)
	if !strings.Contains(comment, "#12 — labeled `P2`, `needs-triage` cleared, `p1` cleared, `P3` cleared, `p2` cleared") {
		t.Errorf("digest comment missing the variant-cleared line:\n%s", comment)
	}
}

func TestTriageDigestCommentKeepsActionsAfterCap(t *testing.T) {
	digest := "# Weekly triage digest\n\n## By theme\n\n"
	for utf8.RuneCountInString(digest) <= triageBodyCap {
		digest += "- #12 a padded line so the digest body pushes past the cap\n"
	}
	comment := triageDigestComment(digest, "", true, nil, []string{"#12 — labeled `P1`"}, nil, nil)
	if !strings.Contains(comment, "…[capped]") {
		t.Errorf("expected the capped digest marker:\n%s", comment)
	}
	report := strings.Index(comment, "## Actions applied")
	capped := strings.Index(comment, "…[capped]")
	if report < 0 || report < capped {
		t.Errorf("actions section must survive after the cap (report at %d, cap at %d):\n%s", report, capped, comment)
	}
	if !strings.Contains(comment, "- #12 — labeled `P1`") {
		t.Errorf("digest comment missing the applied line:\n%s", comment)
	}
}

func triageBurnDownEnv(t *testing.T, comments, created, closed, open string) (string, string) {
	t.Helper()
	e, data := triageEnv(t)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("GH_STUB_SEARCH_CREATED", created)
	t.Setenv("GH_STUB_SEARCH_CLOSED", closed)
	t.Setenv("GH_STUB_SEARCH_OPEN", open)
	if comments != "" {
		testgh.WriteStubData(t, data, "comments-99", comments)
	}
	t.Setenv("TRIAGE_STUB_DIGEST", "## Ranked shortlist (decide now)\n- #12 Flaky retry hook — high — close it.")
	out, err := Issues(e, nil)
	if err != nil {
		t.Fatalf("Issues: %v", err)
	}
	return out, readDigestComment(t, e)
}

func TestTriageBurnDownShrinkTrend(t *testing.T) {
	comment := func() string {
		out, c := triageBurnDownEnv(t,
			`{"comments":[{"body":"older note"},{"body":"<!-- factory-burndown open=130 net=-9 date=2026-11-30 -->"}]}`,
			"4", "13", "123")
		if !strings.Contains(out, "digest done — posted to #99") {
			t.Errorf("out:\n%s", out)
		}
		return c
	}()
	for _, want := range []string{
		"## Burn-down (last 7 days)",
		"- Created: 4 · Closed: 13 · Net: -9",
		"- Open issues: 130 → 123 (-7 since last week)",
		"- Verdict: **burn-down**",
		"<!-- factory-burndown open=123 net=-9 date=",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
	if strings.Contains(comment, "Two consecutive") {
		t.Errorf("a burn-down week must not claim consecutive growth:\n%s", comment)
	}
	burn := strings.Index(comment, "## Burn-down")
	sep := strings.Index(comment, "\n\n---\n\n")
	acts := strings.Index(comment, "## Actions applied")
	if burn < 0 || sep < 0 || acts < 0 || !(sep < burn && burn < acts) {
		t.Errorf("burn-down must sit between the digest and the actions (digest ends %d, burn %d, actions %d):\n%s",
			sep, burn, acts, comment)
	}
}

func TestTriageBurnDownGrowthConsecutive(t *testing.T) {
	_, comment := triageBurnDownEnv(t,
		`{"comments":[{"body":"<!-- factory-burndown open=130 net=2 date=2026-11-30 -->"}]}`,
		"13", "4", "140")
	for _, want := range []string{
		"- Created: 13 · Closed: 4 · Net: +9",
		"- Open issues: 130 → 140 (+10 since last week)",
		"- Verdict: **backlog growth**",
		"Two consecutive growth weeks — the backlog is compounding",
		"<!-- factory-burndown open=140 net=9 date=",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
}

func TestTriageBurnDownGrowthNotConsecutive(t *testing.T) {
	_, comment := triageBurnDownEnv(t,
		`{"comments":[{"body":"<!-- factory-burndown open=128 net=-5 date=2026-11-30 -->"}]}`,
		"13", "4", "140")
	if !strings.Contains(comment, "- Verdict: **backlog growth**") {
		t.Errorf("digest comment missing the growth verdict:\n%s", comment)
	}
	if strings.Contains(comment, "Two consecutive") {
		t.Errorf("a growth-after-shrink week must not claim consecutive growth:\n%s", comment)
	}
}

func TestTriageBurnDownFirstWeek(t *testing.T) {
	_, comment := triageBurnDownEnv(t, "", "13", "4", "123")
	for _, want := range []string{
		"- Open issues: 123 (no prior snapshot",
		"- Verdict: **backlog growth**",
		"<!-- factory-burndown open=123 net=9 date=",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
	if strings.Contains(comment, " → ") && strings.Contains(comment, "Open issues:") {
		t.Errorf("a first week must not show a trend arrow:\n%s", comment)
	}
}

func TestTriageBurnDownSearchErrorSkipsSection(t *testing.T) {
	out, comment := triageBurnDownEnv(t, "", "junk", "13", "123")
	if !strings.Contains(out, "triage: burn-down section skipped") {
		t.Errorf("out missing the skip warning:\n%s", out)
	}
	if strings.Contains(comment, "## Burn-down") || strings.Contains(comment, "factory-burndown") {
		t.Errorf("a failed search must leave no burn-down section:\n%s", comment)
	}
	if !strings.Contains(comment, "#12 Flaky retry hook") || !strings.Contains(comment, "## Actions applied") {
		t.Errorf("the digest must still post when the search fails:\n%s", comment)
	}
}

func TestTriageBurnDownZeroNetIsBurnDown(t *testing.T) {
	_, comment := triageBurnDownEnv(t,
		`{"comments":[{"body":"<!-- factory-burndown open=130 net=-9 date=2026-11-30 -->"}]}`,
		"5", "5", "120")
	for _, want := range []string{
		"- Created: 5 · Closed: 5 · Net: +0",
		"- Open issues: 130 → 120 (-10 since last week)",
		"- Verdict: **burn-down**",
	} {
		if !strings.Contains(comment, want) {
			t.Errorf("digest comment missing %q:\n%s", want, comment)
		}
	}
	if strings.Contains(comment, "backlog growth") || strings.Contains(comment, "Two consecutive") {
		t.Errorf("net 0 must verdict burn-down, not growth:\n%s", comment)
	}
}

func TestTriageBurnDownOpenOnlySnapshot(t *testing.T) {
	_, comment := triageBurnDownEnv(t,
		`{"comments":[{"body":"<!-- factory-burndown open=137 date=2026-11-30 -->"}]}`,
		"13", "4", "140")
	if !strings.Contains(comment, "- Open issues: 137 → 140 (+3 since last week)") {
		t.Errorf("an open-only snapshot must still give the trend:\n%s", comment)
	}
	if !strings.Contains(comment, "- Verdict: **backlog growth**") {
		t.Errorf("digest comment missing the growth verdict:\n%s", comment)
	}
	if strings.Contains(comment, "Two consecutive") {
		t.Errorf("an open-only snapshot cannot prove consecutive growth:\n%s", comment)
	}
}

func TestTriageBurnDownTokenMustBeAComment(t *testing.T) {
	_, comment := triageBurnDownEnv(t,
		`{"comments":[{"body":"factory-burndown open=999 net=5 date=2026-11-30"}]}`,
		"13", "4", "140")
	if !strings.Contains(comment, "- Open issues: 140 (no prior snapshot") {
		t.Errorf("a bare token outside an HTML comment is not a snapshot:\n%s", comment)
	}
	if !strings.Contains(comment, "- Verdict: **backlog growth**") {
		t.Errorf("digest comment missing the growth verdict:\n%s", comment)
	}
}

func TestTriageRunSummaryPlacesBurnBetweenHeaderAndActions(t *testing.T) {
	s := triageRunSummary("## Ranked shortlist (decide now)\n\n- #12 Flaky retry hook",
		"## Burn-down (last 7 days)\n\n- Created: 4 · Closed: 13 · Net: -9\n",
		true, nil, []string{"#12 — close as `duplicate` (not planned)"}, nil, nil)
	head := strings.Index(s, "## Triage digest")
	burn := strings.Index(s, "## Burn-down")
	acts := strings.Index(s, "## Actions applied")
	dig := strings.Index(s, "## Ranked shortlist")
	if head < 0 || burn < 0 || acts < 0 || dig < 0 || !(head < burn && burn < acts && acts < dig) {
		t.Errorf("run summary must order header, burn-down, actions, digest (head %d, burn %d, actions %d, digest %d):\n%s",
			head, burn, acts, dig, s)
	}
}

func TestTriageParseRefusesSecondPriority(t *testing.T) {
	pile := map[int][]string{12: nil}
	ok, refused := parseTriageActions(
		`{"action":"label","issue":12,"label":"P1"}`+"\n"+
			`{"action":"label","issue":12,"label":"P2"}`+"\n"+
			`{"action":"label","issue":12,"label":"P1"}`, pile)
	if len(ok) != 1 || len(ok[0].Body) != 0 || ok[0].Label != "P1" {
		t.Fatalf("expected only the first P1 to survive:\n%+v", ok)
	}
	if len(refused) != 2 {
		t.Fatalf("expected both later priorities refused:\n%+v", refused)
	}
	for _, r := range refused {
		if !strings.Contains(r.Detail, "already has priority P1") ||
			!strings.Contains(r.Detail, "one priority label per issue") {
			t.Errorf("refusal detail:\n%s", r.Detail)
		}
	}
}

const oneIssueOpen = `{"number": 41, "title": "Sealed queue drain", "state": "OPEN", "createdAt": "2026-11-05T10:00:00Z", "updatedAt": "2026-12-01T10:00:00Z", "labels": [{"name": "agent-done"}], "body": "Drain the sealed queue."}`

const oneIssueClosed = `{"number": 41, "title": "Sealed queue drain", "state": "CLOSED", "createdAt": "2026-11-05T10:00:00Z", "updatedAt": "2026-12-01T10:00:00Z", "labels": [{"name": "agent-done"}], "body": "Drain the sealed queue."}`

const oneEvaluation = "## Sealed queue drain\n\n**medium** — small fetch-side change...\n\nverdict: stale draft — superseded later\n\n## Recommendation\n\n**ready to drain**\nverdict: ready to drain — P2"

func ghStubLog(t *testing.T) string {
	t.Helper()
	path := os.Getenv("GH_STUB_LOG")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func TestTriageOnePostsEvaluationOnIssue(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "view-41", oneIssueOpen)
	t.Setenv("TRIAGE_STUB_ISSUE", "issue-41.md")
	t.Setenv("TRIAGE_STUB_EVAL", oneEvaluation)
	evalPath := filepath.Join(triageWorkdir(e.RepoDir), "issue-41.md")

	out, err := One(e, 41, nil)
	if err != nil {
		t.Fatalf("One: %v", err)
	}
	if !strings.Contains(out, "triage: evaluating #41") {
		t.Errorf("out missing the per-issue preamble:\n%s", out)
	}
	if !strings.Contains(out, "triage: done — posted to #41 — verdict: ready to drain — P2") {
		t.Errorf("out missing the verdict line:\n%s", out)
	}
	if strings.Contains(out, "stale draft — superseded later") {
		t.Errorf("an earlier verdict line must not outrank the final one:\n%s", out)
	}

	prompt := envLog(t, "STUB_OPENCODE_LOG")
	for _, want := range []string{
		`"number": 41`, `"title": "Sealed queue drain"`, "Drain the sealed queue.",
		"agent-done",
		"importance tier", "## Scope", "## Flags", "## Recommendation",
		"ready to drain", "needs-human", "split first", "close",
		"Propose only", "no writes to GitHub at all",
		"Judge the request, not the drainer", "Do not touch the checkout",
		"mlhamel--factory triage #41",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
		}
	}
	if !strings.Contains(prompt, evalPath) {
		t.Errorf("prompt must hand over the work file %q", evalPath)
	}
	if strings.Contains(prompt, "Ranked shortlist") {
		t.Errorf("per-issue prompt must not carry the digest ranking rubric")
	}
	raw, err := os.ReadFile(evalPath)
	if err != nil {
		t.Fatalf("read %s: %v", evalPath, err)
	}
	if !strings.HasSuffix(string(raw), "verdict: ready to drain — P2\n") {
		t.Errorf("posted evaluation must end with the contract verdict line:\n%s", raw)
	}

	gh := ghStubLog(t)
	if want := "gh issue view 41 --repo mlhamel/factory --json number,title,state,labels,createdAt,updatedAt,body"; !strings.Contains(gh, want) {
		t.Errorf("gh log missing the issue view fetch:\n%s", gh)
	}
	if want := "gh issue comment 41 --repo mlhamel/factory --body-file " + evalPath; !strings.Contains(gh, want) {
		t.Errorf("gh log missing the single evaluation comment:\n%s", gh)
	}
	for _, banned := range []string{"issue edit", "issue close"} {
		if strings.Contains(gh, banned) {
			t.Errorf("per-issue triage is propose-only — gh log must not carry %q:\n%s", banned, gh)
		}
	}
}

func TestTriageOneRefusesClosedIssue(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "view-41", oneIssueClosed)

	out, err := One(e, 41, nil)
	if err == nil {
		t.Fatalf("want a refusal, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), "issue #41 is CLOSED — per-issue triage works on open issues only") {
		t.Errorf("err:\n%v", err)
	}
	if gh := ghStubLog(t); strings.Contains(gh, "issue comment") {
		t.Errorf("a closed issue must be refused before any comment:\n%s", gh)
	}
	if _, err := os.Stat(os.Getenv("STUB_OPENCODE_LOG")); !os.IsNotExist(err) {
		t.Errorf("a closed issue must be refused with no session, log exists: %v", err)
	}
}

func TestTriageOneRejectsUnknownArgs(t *testing.T) {
	e, _ := triageEnv(t)

	out, err := One(e, 41, []string{"--dry-run"})
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	for _, want := range []string{`triage 41: unknown argument "--dry-run"`, "\nusage: "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err missing %q:\n%v", want, err)
		}
	}
	if gh := ghStubLog(t); gh != "" {
		t.Errorf("the argument check must run before any gh call:\n%s", gh)
	}
}

func TestTriageOneMissingEvaluationFailsBeforeComment(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "view-41", oneIssueOpen)
	// No TRIAGE_STUB_ISSUE — the session produces no evaluation — and a
	// stale file from an earlier run that must not survive.
	stale := filepath.Join(triageWorkdir(e.RepoDir), "issue-41.md")
	if err := os.MkdirAll(filepath.Dir(stale), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("verdict: older run"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, err := One(e, 41, nil)
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), "the session wrote no "+stale) {
		t.Errorf("err:\n%v", err)
	}
	if envLog(t, "STUB_OPENCODE_LOG") == "" {
		t.Errorf("the session must have run before the file check")
	}
	if _, serr := os.Stat(stale); !os.IsNotExist(serr) {
		t.Errorf("a stale evaluation must be removed before the session: %v", serr)
	}
	if gh := ghStubLog(t); strings.Contains(gh, "issue comment") {
		t.Errorf("no evaluation, no comment:\n%s", gh)
	}
}

func TestTriageOneRequiresVerdictLine(t *testing.T) {
	e, data := triageEnv(t)
	testgh.WriteStubData(t, data, "view-41", oneIssueOpen)
	t.Setenv("TRIAGE_STUB_ISSUE", "issue-41.md")
	t.Setenv("TRIAGE_STUB_EVAL", "## Sealed queue drain\n\n**medium** — no verdict line here")

	out, err := One(e, 41, nil)
	if err == nil {
		t.Fatalf("want error, got out:\n%s", out)
	}
	if !strings.Contains(err.Error(), "has no final verdict: line") {
		t.Errorf("err:\n%v", err)
	}
	if gh := ghStubLog(t); strings.Contains(gh, "issue comment") {
		t.Errorf("no contract verdict, no comment:\n%s", gh)
	}
}
