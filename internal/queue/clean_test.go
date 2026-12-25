package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func envLog(t *testing.T, name string) (string, error) {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(name))
	return string(data), err
}

func TestCleanUnknownArgBeforePrereqs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, args := range [][]string{{"--apply", "--force"}, {"--extra"}} {
		out, err := Clean(&Env{}, args)
		if out != "" || err == nil {
			t.Fatalf("%v: want die, got out %q err %v", args, out, err)
		}
		want := fmt.Sprintf("clean: unknown argument '%s'\nusage: factory clean [--apply]", args[len(args)-1])
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestCleanApplyRelabelsNeedsHuman(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))

	now := time.Now().Unix()
	claim := now - 100000
	tm := time.Unix(claim, 0).UTC()
	claim += int64(30 - tm.Second())
	comment := fmt.Sprintf(`{"body":"Queue drainer picked #51 up","createdAt":%q}`,
		time.Unix(claim, 0).UTC().Format(time.RFC3339))
	writeStubData(t, data, "numbers-agent-working", "51\n")
	writeStubData(t, data, "gqlcomment-51", comment)
	writeStubData(t, data, "labels-51", `{"labels":[{"name":"agent-working"}]}`)

	lockPath := filepath.Join(t.TempDir(), "locks", "queue.lock")
	out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, LockFile: lockPath}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: reap: issue #51 relabeled needs-human (quiet since %s) — retry with: factory resume 51 (or relabel it agent-ready)\n", utcMinute(claim))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"gh issue edit 51 --repo mlhamel/factory --remove-label agent-working --add-label needs-human",
		fmt.Sprintf("gh issue comment 51 --repo mlhamel/factory --body Queue drainer reap: session gone, claim comment since %s — retry with factory resume 51 (or relabel `agent-ready`)", utcMinute(claim)),
	} {
		if !containsWholeLine(ghLog, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, ghLog)
		}
	}
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("lock file should exist after a successful clean --apply: %v", err)
	}
}

func TestCleanApplyLogEvidence(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubPgrep(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))

	stale := time.Now().Unix() - 600
	writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Unix(stale, 0))
	data := stubGhData(t)
	writeStubData(t, data, "numbers-agent-working", "41\n")
	writeStubData(t, data, "labels-41", `{"labels":[{"name":"agent-working"}]}`)

	lockPath := filepath.Join(t.TempDir(), "queue.lock")
	out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, StaleMinutes: "1", LockFile: lockPath}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: reap: issue #41 relabeled needs-human (quiet since %s) — retry with: factory resume 41 (or relabel it agent-ready)\n", utcMinute(stale))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"gh issue edit 41 --repo mlhamel/factory --remove-label agent-working --add-label needs-human",
		fmt.Sprintf("gh issue comment 41 --repo mlhamel/factory --body Queue drainer reap: session gone, log quiet since %s — retry with factory resume 41 (or relabel `agent-ready`)", utcMinute(stale)),
	} {
		if !containsWholeLine(ghLog, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, ghLog)
		}
	}
}

func TestCleanApplyRelabelFailureWarns(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	writeStubData(t, data, "numbers-agent-working", "41\n")
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	now := time.Now().Unix()
	claim := now - 100000
	tm := time.Unix(claim, 0).UTC()
	claim += int64(30 - tm.Second())
	comment := fmt.Sprintf(`{"body":"Queue drainer picked #41 up","createdAt":%q}`,
		time.Unix(claim, 0).UTC().Format(time.RFC3339))
	writeStubData(t, data, "gqlcomment-41", comment)
	stubBin(t, bin, "gh", `if [ "$1" = "--version" ]; then
  echo "gh version 2.104.0 (2026-02-14)"
  exit 0
fi
if [ "$1 $2" = "issue list" ]; then
  cat "${GH_STUB_DATA:?}/numbers-agent-working"
  exit 0
fi
if [ "$1 $2" = "issue view" ]; then
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  jq "$prog" "${GH_STUB_DATA:?}/${fields%%,*}-$3"
  exit 0
fi
if [ "$1 $2" = "api graphql" ]; then
  printf '{"data":{"repository":{"i41":{"labeled":{"nodes":[]},"comments":{"nodes":[%s]}}}}}' "$(cat "${GH_STUB_DATA:?}/gqlcomment-41")"
  exit 0
fi
if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
if [ "$1 $2" = "issue edit" ]; then
  exit 1
fi
exit 0`)

	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels, StaleMinutes: "1", LockFile: filepath.Join(t.TempDir(), "queue.lock")}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: WARNING could not relabel issue #41 — leaving it alone; the drain continues\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if containsWholeLine(ghLog, "gh issue comment 41") {
		t.Fatalf("the reap comment must not run when the relabel fails; log:\n%s", ghLog)
	}
}

func TestCleanApplyCommentFailureStillWarns(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	writeStubData(t, data, "numbers-agent-working", "41\n")
	writeStubData(t, data, "labels-41", `{"labels":[{"name":"agent-working"}]}`)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	now := time.Now().Unix()
	claim := now - 100000
	tm := time.Unix(claim, 0).UTC()
	claim += int64(30 - tm.Second())
	comment := fmt.Sprintf(`{"body":"Queue drainer picked #41 up","createdAt":%q}`,
		time.Unix(claim, 0).UTC().Format(time.RFC3339))
	writeStubData(t, data, "gqlcomment-41", comment)
	stubBin(t, bin, "gh", `if [ "$1" = "--version" ]; then
  echo "gh version 2.104.0 (2026-02-14)"
  exit 0
fi
if [ "$1 $2" = "issue list" ]; then
  cat "${GH_STUB_DATA:?}/numbers-agent-working"
  exit 0
fi
if [ "$1 $2" = "issue view" ]; then
  fields=""
  prog=""
  prev=""
  for a in "$@"; do
    case "$prev" in
      --json) fields="$a" ;;
      --jq) prog="$a" ;;
    esac
    prev="$a"
  done
  jq "$prog" "${GH_STUB_DATA:?}/${fields%%,*}-$3"
  exit 0
fi
if [ "$1 $2" = "api graphql" ]; then
  printf '{"data":{"repository":{"i41":{"labeled":{"nodes":[]},"comments":{"nodes":[%s]}}}}}' "$(cat "${GH_STUB_DATA:?}/gqlcomment-41")"
  exit 0
fi
if [ -n "$GH_STUB_LOG" ]; then echo "gh $*" >> "$GH_STUB_LOG"; fi
if [ "$1 $2" = "issue comment" ]; then
  exit 1
fi
exit 0`)

	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels, StaleMinutes: "1", LockFile: filepath.Join(t.TempDir(), "queue.lock")}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: WARNING could not relabel issue #41 — leaving it alone; the drain continues\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	editIdx := strings.Index(ghLog, "gh issue edit 41 --repo mlhamel/factory --remove-label agent-working --add-label needs-human")
	commentIdx := strings.Index(ghLog, "gh issue comment 41 --repo mlhamel/factory --body")
	if editIdx < 0 || commentIdx <= editIdx {
		t.Fatalf("the shell reaps by the comment's exit status: the relabel must run first, then the failing comment; log:\n%s", ghLog)
	}
}

func TestCleanApplyLockContention(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubPgrep(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "numbers-agent-working", "41\n")
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	lockPath := filepath.Join(t.TempDir(), "lock", "queue.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels, LockFile: lockPath}, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "queue: another drain is running — skipping this reap\n" {
		t.Fatalf("output:\nwant: contention skip line\ngot:  %q", out)
	}
	if ghLog, readErr := envLog(t, "GH_STUB_LOG"); readErr == nil && strings.Contains(ghLog, "issue edit") {
		t.Fatalf("the sweep must not run while another drain holds the lock; log:\n%s", ghLog)
	}
}

func TestCleanPrereqDies(t *testing.T) {
	bin := stubPath(t)
	_, err := Clean(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "gh not installed — run: factory setup to install the pinned gh" {
		t.Fatalf("gh: want die, got err %v", err)
	}
	stubGh(t, bin)
	_, err = Clean(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "GitHub App helper not found () — run: factory setup to install the gh-app-token helper" {
		t.Fatalf("token: want die, got err %v", err)
	}
	tokenPath := stubToken(t, bin)
	_, err = Clean(&Env{TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err == nil || err.Error() != "cannot determine the repo — set QUEUE_REPO=owner/repo" {
		t.Fatalf("repo: want die, got err %v", err)
	}
}

func TestCleanPgrepMissingSkips(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: pgrep not found — skipping the stuck-claim check\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestCleanStaleMinutesGarbageSkips(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubPgrep(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels, StaleMinutes: "abc"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: QUEUE_REAP_STALE_MINUTES is 'abc' — skipping the stuck-claim check\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestCleanPgrepOverride(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	writeStubData(t, data, "numbers-agent-working", "41\n")
	extra := t.TempDir()
	stubBin(t, extra, "pgrep", "exit 0")
	e := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels, Pgrep: filepath.Join(extra, "pgrep")}
	out, err := Clean(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: issue #41 has a live session — leaving it alone\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestCleanDryReap(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("PGREP_STUB_LOG", filepath.Join(t.TempDir(), "pgrep.log"))

	writeStubData(t, data, "numbers-agent-working", "oops\n41\n42\n50\n51\n777\n")
	writeStubData(t, data, "live-42", "")

	now := time.Now().Unix()
	writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Unix(now-600, 0))

	labeled := now - 500000
	writeStubData(t, data, "gqltimeline-50",
		fmt.Sprintf("agent-working %s\n", time.Unix(labeled, 0).UTC().Format(time.RFC3339)))

	claim := now - 100000
	tm := time.Unix(claim, 0).UTC()
	claim += int64(30 - tm.Second())
	writeStubData(t, data, "gqlcomment-51",
		fmt.Sprintf(`{"body":"Queue drainer picked #51 up","createdAt":%q}`,
			time.Unix(claim, 0).UTC().Format(time.RFC3339)))

	out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err != nil {
		t.Fatal(err)
	}

	stuck50 := fmt.Sprintf("queue: reap: issue #50 is stuck (quiet since %s) — --apply would relabel it needs-human and comment the reap\n", utcMinute(labeled))
	stuck51 := fmt.Sprintf("queue: reap: issue #51 is stuck (quiet since %s) — --apply would relabel it needs-human and comment the reap\n", utcMinute(claim))
	want := func(age int) string {
		return "queue: reap: skipping non-numeric issue reference 'oops' — never reaping blindly\n" +
			"queue: reap: issue #42 has a live session — leaving it alone\n" +
			fmt.Sprintf("queue: reap: issue #41 quiet %ds (under the stale threshold) — leaving it alone\n", age) +
			stuck50 +
			stuck51 +
			"queue: reap: issue #777 has no session log, no claim comment and no agent-working label event — leaving it alone\n"
	}
	matched := false
	for _, age := range []int{600, 601, 602} {
		if out == want(age) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("output mismatch:\nnone of the 600/601/602 variants matched\ngot:\n%s", out)
	}

	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"gh issue list --repo mlhamel/factory --label agent-working --limit 100 --json number --jq " + jqWorkingNumbers,
		"gh api graphql -f query=" + reapClaimQuery("mlhamel/factory", []int{50, 51, 777}),
	} {
		if !containsWholeLine(ghLog, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, ghLog)
		}
	}
	pgrepLog, err := envLog(t, "PGREP_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"pgrep -f working GitHub issue #41([^0-9]|$) in mlhamel/factory",
		"pgrep -f working GitHub issue #42([^0-9]|$) in mlhamel/factory",
		"pgrep -f working GitHub issue #777([^0-9]|$) in mlhamel/factory",
	} {
		if !containsWholeLine(pgrepLog, wantLine) {
			t.Fatalf("pgrep invocation log missing %q; log:\n%s", wantLine, pgrepLog)
		}
	}
}

func TestReapClaimQueryBalanced(t *testing.T) {
	q := reapClaimQuery("mlhamel/factory", []int{50, 51, 777})
	if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
		t.Fatalf("unbalanced braces (%+d): %s", c, q)
	}
	if c := strings.Count(q, "(") - strings.Count(q, ")"); c != 0 {
		t.Fatalf("unbalanced parens (%+d): %s", c, q)
	}
}

func TestReapClaimQueryNodeBudget(t *testing.T) {
	nodes := reapBatchLimit * (labeledTimelineWindow + reapCommentWindow)
	if nodes > 500_000 {
		t.Fatalf("graphql traversal requests up to %d nodes, over GitHub's 500000 cap", nodes)
	}
}

func TestCleanReapPgrepScopesPromptAndTitle(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("PGREP_STUB_LOG", filepath.Join(t.TempDir(), "pgrep.log"))

	writeStubData(t, data, "numbers-agent-working", "41\n")
	writeStubData(t, data, "live-41", "")

	out, err := Clean(&Env{Repo: "ex.ample/re.po", Slug: "ex-ample--re.po", TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "queue: reap: issue #41 has a live session — leaving it alone\n" {
		t.Fatalf("unexpected reap output:\n%s", out)
	}
	pgrepLog, err := envLog(t, "PGREP_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(pgrepLog, `pgrep -f working GitHub issue #41([^0-9]|$) in ex\.ample/re\.po|ex-ample--re\.po #41([^0-9]|$)`) {
		t.Fatalf("the pgrep match must escape the repo regex metacharacters and match the slug-prefixed title; log:\n%s", pgrepLog)
	}
}

func TestCleanHugeStaleMinutesStaysQuiet(t *testing.T) {
	for name, stale := range map[string]string{"int64max": "9223372036854775807", "beyondInt64": "99999999999999999999"} {
		t.Run(name, func(t *testing.T) {
			bin := stubPath(t)
			stubGh(t, bin)
			tokenPath := stubToken(t, bin)
			data := stubGhData(t)
			stubPgrep(t, bin)
			logDir := t.TempDir()
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			t.Setenv("PGREP_STUB_LOG", filepath.Join(t.TempDir(), "pgrep.log"))

			writeStubData(t, data, "numbers-agent-working", "41\n")
			writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Unix(time.Now().Unix()-600, 0))

			out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, StaleMinutes: stale}, nil)
			if err != nil {
				t.Fatalf("stale %s: unexpected error: %v", stale, err)
			}
			want := func(age int) string {
				return fmt.Sprintf("queue: reap: issue #41 quiet %ds (under the stale threshold) — leaving it alone\n", age)
			}
			matched := false
			for _, age := range []int{600, 601, 602} {
				if out == want(age) {
					matched = true
					break
				}
			}
			if !matched {
				t.Fatalf("stale %s: the sweep did not stay quiet on a huge threshold:\n%s", stale, out)
			}
			pgrepLog, err := envLog(t, "PGREP_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if !containsWholeLine(pgrepLog, "pgrep -f working GitHub issue #41([^0-9]|$) in mlhamel/factory") {
				t.Fatalf("sweep never checked issue 41; pgrep log:\n%s", pgrepLog)
			}
		})
	}
}

func TestCleanGhListFailureMeansEmptyList(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "opencode", "exit 0")
	stubBin(t, bin, "gh", "if [ \"$1\" = \"issue\" ] && [ \"$2\" = \"list\" ]; then\necho 'gh: the list request failed' >&2\nexit 1\nfi\n"+ghStubBody)
	stubPgrep(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, Labels: defaultLabels}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}

func TestCleanOrphanWorktrees(t *testing.T) {
	pathDir, data := drainSetup(t)
	writeStubData(t, data, "numbers-agent-working", "")
	e := drainEnv(t, pathDir)
	if err := os.MkdirAll(e.slotWorktreePath(1), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(e.slotWorktreePath(1)); err != nil {
		t.Fatalf("pre-clean: the orphaned slot-1 worktree does not exist: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(filepath.Dir(pathDir), "extra"), 0o755); err != nil {
		t.Fatal(err)
	}

	dry, err := Clean(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(dry, "orphaned worktree "+e.slotWorktreePath(1)+" would be removed (run: factory clean --apply)") {
		t.Fatalf("want the dry-run orphan line in clean, got:\n%s", dry)
	}
	if !slotDirExists(t, e, 1) {
		t.Fatal("clean list mode removed the orphaned worktree")
	}

	apply, err := Clean(e, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(apply, "queue: worktrees: removed the orphaned worktree "+e.slotWorktreePath(1)) {
		t.Fatalf("want the removed-orphan line in clean --apply, got:\n%s", apply)
	}
	if slotDirExists(t, e, 1) {
		t.Fatal("clean --apply left the orphaned worktree")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(pathDir), "extra")); err != nil {
		t.Fatal("clean --apply removed a non-slot directory")
	}
}

func TestCleanVerboseHeader(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	stubPgrep(t, bin)
	logDir := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("PGREP_STUB_LOG", filepath.Join(t.TempDir(), "pgrep.log"))
	writeStubData(t, data, "numbers-agent-working", "42\n")
	now := time.Now().Unix()
	writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	verbose := &Env{
		Repo: "mlhamel/factory", LogDir: logDir, WorktreeDir: "/wt",
		TokenBin: tokenPath, Labels: defaultLabels, Verbose: true,
	}
	out, err := Clean(verbose, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !containsWholeLine(out, "queue: clean: list mode — stale threshold 120 min, worktree dir /wt") {
		t.Fatalf("verbose scan header missing, got:\n%s", out)
	}

	plain := &Env{
		Repo: "mlhamel/factory", LogDir: logDir, WorktreeDir: "/wt",
		TokenBin: tokenPath, Labels: defaultLabels,
	}
	out, err = Clean(plain, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "queue: clean:") {
		t.Fatalf("plain clean must not print the scan header:\n%s", out)
	}
}

// reapFixtures wires the stub belt a reap test needs: PATH stubs, the gh
// data dir (numbers-agent-working empty so the stuck-claim scan finds
// nothing), and the gh invocation log. Issue #42's pgrep stub starts
// dead — writeStubData(t, data, "live-42", ...) flips it live.
func reapFixtures(t *testing.T) (tokenPath, logDir string) {
	t.Helper()
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath = stubToken(t, bin)
	stubPgrep(t, bin)
	logDir = t.TempDir()
	writeStubData(t, stubGhData(t), "numbers-agent-working", "")
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	return tokenPath, logDir
}

// The list pass points at the loss before removing anything (#992):
// a dead, unrecorded session log is announced as "would lose the pass"
// and the file survives the run.
func TestCleanListWouldLoseUnrecordedPass(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	now := time.Now().Unix()
	writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: filepath.Join(t.TempDir(), "costs.jsonl")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: reap: removing issue-42-20261204-090000.log would lose the pass of issue #42 — --apply records an interrupted pass first (quiet since %s)\n", utcMinute(now-7200))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	if _, err := os.Stat(filepath.Join(logDir, "issue-42-20261204-090000.log")); err != nil {
		t.Fatalf("the list pass must leave the log in place: %v", err)
	}
}

// The apply pass records the interrupted pass on the costs file before
// unlinking the dead log, so the drain's ledger notes the lost session
// instead of silently dropping it.
func TestCleanApplyReapsUnrecordedLog(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: reap: removed unrecorded log issue-42-20261204-090000.log (quiet since %s) — recorded an interrupted pass for #42\n", utcMinute(now-7200))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("the dead log must be gone, stat err = %v", err)
	}
	recs := readCostRecords(env)
	if len(recs) != 1 {
		t.Fatalf("costs file carries %d records, want the one interrupted pass", len(recs))
	}
	rec := recs[0]
	if rec.Repo != "mlhamel/factory" || rec.Issue != "42" || rec.Kind != "pass" || rec.Outcome != "interrupted" {
		t.Fatalf("interrupted pass is %s/%s/%s/%s, want mlhamel/factory/42/pass/interrupted",
			rec.Repo, rec.Issue, rec.Kind, rec.Outcome)
	}
	wantReason := "session log issue-42-20261204-090000.log found dead and unrecorded by factory clean"
	if rec.Reason != wantReason {
		t.Fatalf("reason %q, want %q", rec.Reason, wantReason)
	}
	if _, err := time.Parse(time.RFC3339, rec.Time); err != nil {
		t.Fatalf("record time %q is not RFC3339: %v", rec.Time, err)
	}
	if rec.TokensIn != nil || rec.TokensOut != nil || rec.DurationS != 0 {
		t.Fatalf("a never-recorded pass must not invent usage: %+v", rec)
	}
}

// A log whose pass already sits on the costs file is not re-announced —
// the reap stays quiet and the file survives.
func TestCleanApplyReapLeavesRecordedLog(t *testing.T) {
	orig := stampZone
	t.Cleanup(func() { stampZone = orig })
	stampZone = time.UTC
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	writeLogFile(t, logDir, "issue-43-20261204-090000.log", time.Unix(time.Now().Unix()-7200, 0))
	rec := costRecord{
		Time:    "2026-12-04T11:00:00Z", // at-or-after the log's 09:00 start, any zone
		Repo:    "mlhamel/factory",
		Issue:   "43",
		Kind:    "pass",
		Model:   "stub/model",
		Outcome: "done",
	}
	e := &Env{CostFile: costFile}
	if err := appendCost(e, rec); err != nil {
		t.Fatal(err)
	}

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("the recorded pass must reap quietly, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(logDir, "issue-43-20261204-090000.log")); err != nil {
		t.Fatalf("a recorded log is never deleted: %v", err)
	}
}

// A log still moving counts as fresh: under the stale threshold the reap
// points at the quiet age and leaves the session alone.
func TestCleanApplyReapLeavesFreshLog(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	writeLogFile(t, logDir, "issue-46-20261204-090000.log", time.Unix(time.Now().Unix()-90, 0))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(out, "queue: reap: issue #46 log quiet ") {
		t.Fatalf("the fresh log must be reported quiet, got:\n%s", out)
	}
	if !containsFragment(out, "(under the stale threshold) — leaving it alone") {
		t.Fatalf("the quiet report must name the keep reason, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(logDir, "issue-46-20261204-090000.log")); err != nil {
		t.Fatalf("an under-threshold log is never deleted: %v", err)
	}
}

// The pgrep belt shields a live session: its log is kept even when quiet
// long past the threshold, and nothing is recorded about it.
func TestCleanApplyReapLeavesLiveLog(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	data := stubGhData(t)
	writeStubData(t, data, "live-42", "x")
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if want := "queue: reap: issue #42 has a live session — leaving its log alone\n"; out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("a live session's log is never deleted: %v", err)
	}
	if recs := readCostRecords(env); len(recs) != 0 {
		t.Fatalf("a live session must not be recorded: %+v", recs)
	}
}

// No costs file on the environment, no honest ledger to write into — the
// reap stays silent and deletes nothing (#992).
func TestCleanApplyReapSilentWithoutCostFile(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("without a costs file the reap must stay silent, got:\n%s", out)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("the dead log must survive an unledgered reap: %v", err)
	}
}

// When the interrupted pass cannot be recorded the log is worth more
// than the space it takes: the reap warns and backs off.
func TestCleanApplyReapWarnsWhenRecordFails(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	// Costs file whose parent is a regular file — appendCost cannot
	// create its parent dir, so the record write fails.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("taken\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	costFile := filepath.Join(blocker, "costs.jsonl")

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(out, "queue: reap: WARNING could not record the interrupted pass for #42 (") {
		t.Fatalf("the failed record must warn, got:\n%s", out)
	}
	if !containsFragment(out, "— keeping the log") {
		t.Fatalf("the failed record must keep the log, got:\n%s", out)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("an unrecordable log is never deleted: %v", err)
	}
	if _, err := os.Stat(costFile); err == nil {
		t.Fatalf("no costs file was created under the regular-file blocker, stat err = %v", err)
	}
}

// The threshold is inclusive: a log quiet for exactly the stale window
// (pinned clock, dead mtime exactly now-7200) is old enough to reap —
// the removal and the interrupted record both land, and the record
// carries the pinned time.
func TestCleanApplyReapRemovesAtExactThreshold(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	now := time.Now()
	orig := statusNow
	t.Cleanup(func() { statusNow = orig })
	statusNow = func() time.Time { return now }
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", now.Add(-7200*time.Second))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("queue: reap: removed unrecorded log issue-42-20261204-090000.log (quiet since %s) — recorded an interrupted pass for #42\n", utcMinute(now.Add(-7200*time.Second).Unix()))
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Fatalf("a log at the exact threshold must be reaped, stat err = %v", err)
	}
	recs := readCostRecords(env)
	if len(recs) != 1 || recs[0].Outcome != "interrupted" {
		t.Fatalf("the boundary reap records one interrupted pass: %+v", recs)
	}
	if wantTime := now.UTC().Format(time.RFC3339); recs[0].Time != wantTime {
		t.Fatalf("record time %q, want the pinned %q", recs[0].Time, wantTime)
	}
}

// The removal re-check keeps a log that moved between the scan and the
// removal. Here the move is the append itself: with the costs path
// aliased onto the session log, writing the interrupted record touches
// the very file the reap is about to delete — so the log survives with
// the record standing on it, and a second pass finds the session
// recorded and stays silent.
func TestCleanApplyReapKeepsMovedLogRecordStands(t *testing.T) {
	tokenPath, logDir := reapFixtures(t)
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: logPath, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: reap: issue-42-20261204-090000.log changed since the scan — leaving it alone\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("a log that moved under the reap must survive: %v", err)
	}
	recs := readCostRecords(env)
	if len(recs) != 1 || recs[0].Outcome != "interrupted" || recs[0].Issue != "42" {
		t.Fatalf("the interrupted record must stand on the kept log: %+v", recs)
	}

	out2, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if out2 != "" {
		t.Fatalf("a second pass finds the session recorded and stays silent, got:\n%s", out2)
	}
}

// When the removal itself fails — a read-only logs dir — the record has
// already landed, the reap warns, and the log stays put. Root ignores
// directory write bits, so the EACCES shape cannot be staged there.
func TestCleanApplyReapWarnsWhenRemoveFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory write bits — the read-only removal cannot be staged")
	}
	tokenPath, logDir := reapFixtures(t)
	costFile := filepath.Join(t.TempDir(), "costs.jsonl")
	now := time.Now().Unix()
	logPath := writeLogFile(t, logDir, "issue-42-20261204-090000.log", time.Unix(now-7200, 0))
	if err := os.Chmod(logDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logDir, 0o755) })

	env := &Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, Labels: defaultLabels, CostFile: costFile, LockFile: filepath.Join(t.TempDir(), "queue.lock")}
	out, err := Clean(env, []string{"--apply"})
	if err != nil {
		t.Fatal(err)
	}
	if !containsFragment(out, fmt.Sprintf("queue: reap: WARNING could not remove %s (", logPath)) {
		t.Fatalf("the failed removal must warn and name the log, got:\n%s", out)
	}
	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("a log whose removal fails stays put: %v", err)
	}
	recs := readCostRecords(env)
	if len(recs) != 1 || recs[0].Outcome != "interrupted" {
		t.Fatalf("the record landed before the failed removal: %+v", recs)
	}
}
