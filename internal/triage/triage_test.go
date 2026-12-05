package triage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/testgh"
)

const tokenStubBody = `if [ "$1" != "gh" ]; then
  echo "stub: expected first arg gh, got: $*" >&2
  exit 9
fi
shift
exec gh "$@"`

const twoIssuePile = `[
  {"number": 12, "title": "Flaky retry hook", "createdAt": "2026-11-01T10:00:00Z", "updatedAt": "2026-11-20T10:00:00Z", "labels": [{"name": "needs-triage"}], "body": "Add a retry hook around the fetch step."},
  {"number": 34, "title": "Cache warmup", "createdAt": "2026-11-10T08:00:00Z", "updatedAt": "2026-11-28T08:00:00Z", "labels": [{"name": "needs-triage"}, {"name": "p2"}], "body": "Warm the opencode cache before the pass."}
]`

const emptyPile = `[]`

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
	testgh.StubOpencode(t, dir)
	tokenPath := filepath.Join(dir, "gh-app-token")
	testgh.StubBin(t, dir, "gh-app-token", tokenStubBody)
	logs := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(logs, "gh.log"))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(logs, "opencode.log"))
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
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
		"mlhamel--factory triage digest",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q", want)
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
}
