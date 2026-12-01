package queuedrain

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
		want := fmt.Sprintf("clean: unknown argument '%s' (usage: opencode/queue-drain.sh clean [--apply])", args[len(args)-1])
		if err.Error() != want {
			t.Fatalf("%v: error:\nwant: %q\ngot:  %q", args, want, err.Error())
		}
	}
}

func TestCleanApplyRefuses(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath}, []string{"--apply"})
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	var refuse NotImplementedError
	if !errors.As(err, &refuse) {
		t.Fatalf("want NotImplementedError, got %v", err)
	}
	if refuse.What != "clean --apply" {
		t.Fatalf("refusal subject: want \"clean --apply\", got %q", refuse.What)
	}
	want := "clean --apply is not implemented in the Go spike — use opencode/queue-drain.sh"
	if err.Error() != want {
		t.Fatalf("error:\nwant: %q\ngot:  %q", want, err.Error())
	}
}

func TestCleanPrereqDies(t *testing.T) {
	bin := stubPath(t)
	_, err := Clean(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "gh not installed — install it, then re-run: make gh-app-install" {
		t.Fatalf("gh: want die, got err %v", err)
	}
	stubGh(t, bin)
	_, err = Clean(&Env{Repo: "mlhamel/factory"}, nil)
	if err == nil || err.Error() != "GitHub App helper not found () — re-run: make gh-app-install" {
		t.Fatalf("token: want die, got err %v", err)
	}
	tokenPath := stubToken(t, bin)
	_, err = Clean(&Env{TokenBin: tokenPath}, nil)
	if err == nil || err.Error() != "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo" {
		t.Fatalf("repo: want die, got err %v", err)
	}
}

func TestCleanPgrepMissingSkips(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue-drain: reap: pgrep not found — skipping the stuck-claim check\n"
	if out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestCleanStaleMinutesGarbageSkips(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubPgrep(t, bin)
	tokenPath := stubToken(t, bin)
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath, StaleMinutes: "abc"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue-drain: reap: QUEUE_DRAIN_REAP_STALE_MINUTES is 'abc' — skipping the stuck-claim check\n"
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
	e := &Env{Repo: "mlhamel/factory", LogDir: t.TempDir(), TokenBin: tokenPath, Pgrep: filepath.Join(extra, "pgrep")}
	out, err := Clean(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := "queue-drain: reap: issue #41 has a live session — leaving it alone\n"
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
	writeStubData(t, data, "comments-50", `{"comments":[]}`)
	events := fmt.Sprintf(`[{"event":"labeled","label":{"name":"agent-working"},"created_at":%q}]`,
		time.Unix(labeled, 0).UTC().Format(time.RFC3339))
	writeStubData(t, data, "events-50", events)

	claim := now - 100000
	tm := time.Unix(claim, 0).UTC()
	claim += int64(30 - tm.Second())
	comments := fmt.Sprintf(`{"comments":[{"body":"Queue drainer picked #51 up","createdAt":%q}]}`,
		time.Unix(claim, 0).UTC().Format(time.RFC3339))
	writeStubData(t, data, "comments-51", comments)

	out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath}, nil)
	if err != nil {
		t.Fatal(err)
	}

	stuck50 := fmt.Sprintf("queue-drain: reap: issue #50 is stuck (quiet since %s) — --apply would relabel it needs-human and comment the reap\n", utcMinute(labeled))
	stuck51 := fmt.Sprintf("queue-drain: reap: issue #51 is stuck (quiet since %s) — --apply would relabel it needs-human and comment the reap\n", utcMinute(claim))
	want := func(age int) string {
		return "queue-drain: reap: skipping non-numeric issue reference 'oops' — never reaping blindly\n" +
			fmt.Sprintf("queue-drain: reap: issue #41 quiet %ds (under the stale threshold) — leaving it alone\n", age) +
			"queue-drain: reap: issue #42 has a live session — leaving it alone\n" +
			stuck50 +
			stuck51 +
			"queue-drain: reap: issue #777's claim age is unresolvable — leaving it alone\n"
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
		"gh api repos/mlhamel/factory/issues/50/events --paginate --jq " + jqWorkingLabel,
		"gh issue view 51 --repo mlhamel/factory --json comments --jq " + jqClaimAge,
		"gh issue view 777 --repo mlhamel/factory --json comments --jq " + jqClaimAge,
	} {
		if !containsLine(ghLog, wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, ghLog)
		}
	}
	pgrepLog, err := envLog(t, "PGREP_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"pgrep -f working GitHub issue #41([^0-9]|$)",
		"pgrep -f working GitHub issue #42([^0-9]|$)",
		"pgrep -f working GitHub issue #777([^0-9]|$)",
	} {
		if !containsLine(pgrepLog, wantLine) {
			t.Fatalf("pgrep invocation log missing %q; log:\n%s", wantLine, pgrepLog)
		}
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

			out, err := Clean(&Env{Repo: "mlhamel/factory", LogDir: logDir, TokenBin: tokenPath, StaleMinutes: stale}, nil)
			if err != nil {
				t.Fatalf("stale %s: unexpected error: %v", stale, err)
			}
			want := func(age int) string {
				return fmt.Sprintf("queue-drain: reap: issue #41 quiet %ds (under the stale threshold) — leaving it alone\n", age)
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
			if !containsLine(pgrepLog, "pgrep -f working GitHub issue #41([^0-9]|$)") {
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
	out, err := Clean(&Env{Repo: "mlhamel/factory", TokenBin: tokenPath}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}
