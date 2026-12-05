package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const triagePileFixture = `[
  {"number":12,"title":"Add a retry hook for failed sessions","createdAt":"2026-11-01T09:00:00Z","updatedAt":"2026-11-20T10:00:00Z","labels":[{"name":"needs-triage"}],"body":"Sessions fail silently."},
  {"number":15,"title":"Split the drainer help","createdAt":"2026-10-05T09:00:00Z","updatedAt":"2026-10-06T10:00:00Z","labels":[{"name":"needs-triage"},{"name":"good-first-issue"}],"body":"The help text is enormous."}
]`

func triageRunSetup(t *testing.T) (*Env, string) {
	t.Helper()
	pathDir := stubPath(t)
	stubGh(t, pathDir)
	stubOpencode(t, pathDir)
	stubBin(t, pathDir, "git", gitStubBody)
	data := stubGhData(t)
	t.Setenv("GH_STUB_LOG", filepath.Join(pathDir, "gh.log"))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(pathDir, "opencode.log"))
	e := drainEnv(t, pathDir)
	e.TriageStateFile = filepath.Join(pathDir, "triage-state.json")
	return e, data
}

func triagePileFixture_(t *testing.T, data, rows string) {
	t.Helper()
	writeStubData(t, data, "triage-pile.json", rows)
}

func triageStateWritten(t *testing.T, e *Env) triageState {
	t.Helper()
	st := loadTriageState(e.TriageStateFile)
	if st.LastRunAt == "" {
		t.Fatalf("the triage watermark was not written: %v", st)
	}
	if _, err := time.Parse(time.RFC3339, st.LastRunAt); err != nil {
		t.Fatalf("the triage watermark is not RFC3339: %q", st.LastRunAt)
	}
	return st
}

func triageNoSession(t *testing.T) {
	t.Helper()
	data, err := envLog(t, "STUB_OPENCODE_LOG")
	if err == nil && strings.Contains(data, "opencode run") {
		t.Fatalf("no digest session should run here:\n%s", data)
	}
}

func TestTriageGateSkipsFreshPass(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	fresh := triageState{LastRunAt: time.Now().Format(time.RFC3339), DigestIssue: 7, PileSize: 3}
	if err := writeTriageState(e.TriageStateFile, fresh); err != nil {
		t.Fatal(err)
	}
	out, err := Triage(e, nil)
	if err != nil {
		t.Fatalf("Triage: %v\n%s", err, out)
	}
	if !strings.Contains(out, "last digest ran") || !strings.Contains(out, "--force") {
		t.Fatalf("want the gated skip line, got:\n%s", out)
	}
	triageNoSession(t)
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err == nil && strings.Contains(ghLog, "issue create") {
		t.Fatalf("a gated pass must not create the digest issue, gh log:\n%s", ghLog)
	}
	st := loadTriageState(e.TriageStateFile)
	if st != fresh {
		t.Fatalf("a gated pass must not touch the watermark: %+v", st)
	}
}

func TestTriageForceBypassesGate(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	fresh := triageState{LastRunAt: time.Now().Format(time.RFC3339), DigestIssue: 99, PileSize: 2}
	if err := writeTriageState(e.TriageStateFile, fresh); err != nil {
		t.Fatal(err)
	}
	out, err := Triage(e, []string{"--force"})
	if err != nil {
		t.Fatalf("Triage: %v\n%s", err, out)
	}
	if !strings.Contains(out, "weekly digest over 2 needs-triage issues") || !strings.Contains(out, "digest done") {
		t.Fatalf("want the force pass lines, got:\n%s", out)
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil || !strings.Contains(sessionLog, "opencode run") {
		t.Fatalf("the forced digest session did not run: %v\n%s", err, sessionLog)
	}
	for _, want := range []string{`"number": 12`, "Add a retry hook", "Ranked shortlist", "#99", "needs-triage"} {
		if !strings.Contains(sessionLog, want) {
			t.Fatalf("the digest prompt is missing %q:\n%s", want, sessionLog)
		}
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue create") || strings.Contains(ghLog, "issue edit") {
		t.Fatalf("the pass must not write to GitHub beyond reads, gh log:\n%s", ghLog)
	}
	st := triageStateWritten(t, e)
	if st.DigestIssue != 99 || st.PileSize != 2 {
		t.Fatalf("want the watermark to claim digest 99 over 2 issues, got %+v", st)
	}
}

func TestTriageCreatesStandingDigestIssue(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	t.Setenv("GH_STUB_TRIAGE_CREATE", "https://github.com/mlhamel/factory/issues/77")
	out, err := Triage(e, nil)
	if err != nil {
		t.Fatalf("Triage: %v\n%s", err, out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "issue create") || !strings.Contains(ghLog, TriageDigestMarker) {
		t.Fatalf("want the standing digest issue created with its marker, gh log:\n%s", ghLog)
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil || !strings.Contains(sessionLog, "#77") {
		t.Fatalf("the digest prompt must name the new digest issue #77:\n%s", sessionLog)
	}
	if st := triageStateWritten(t, e); st.DigestIssue != 77 {
		t.Fatalf("want the watermark to remember digest #77, got %+v", st)
	}
}

func TestTriageNoClaimOnFailedSession(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("STUB_OPENCODE_RC", "3")
	out, err := Triage(e, nil)
	if err != nil {
		t.Fatalf("Triage: %v\n%s", err, out)
	}
	if !strings.Contains(out, "exited 3") || !strings.Contains(out, "retries") {
		t.Fatalf("want the failed-session line, got:\n%s", out)
	}
	if _, serr := os.Stat(e.TriageStateFile); serr == nil {
		t.Fatal("a failed digest session must not claim the watermark")
	}
}

func TestTriageEmptyPileDigestsNothing(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, "[]")
	out, err := Triage(e, []string{"--force"})
	if err != nil {
		t.Fatalf("Triage: %v\n%s", err, out)
	}
	if !strings.Contains(out, "nothing to digest") {
		t.Fatalf("want the empty-pile line, got:\n%s", out)
	}
	triageNoSession(t)
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err == nil && strings.Contains(ghLog, "issue create") {
		t.Fatalf("an empty pile must not create the digest issue, gh log:\n%s", ghLog)
	}
	if st := triageStateWritten(t, e); st.PileSize != 0 {
		t.Fatalf("want an empty-pile watermark, got %+v", st)
	}
}

func TestTriageRejectsUnknownArgs(t *testing.T) {
	e, data := triageRunSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	_, err := Triage(e, []string{"--bogus"})
	if err == nil || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("want an argument error naming the flags, got: %v", err)
	}
	triageNoSession(t)
}

func TestRunPassTriageHookPreemptsDrain(t *testing.T) {
	pathDir, data := drainSetup(t)
	triagePileFixture_(t, data, triagePileFixture)
	drainQueue(t, data, drainPRURL)
	t.Setenv("GH_STUB_TRIAGE_DIGEST", "99")
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(pathDir, "opencode.log"))
	e := drainEnv(t, pathDir)
	e.TriageStateFile = filepath.Join(pathDir, "triage-state.json")
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "triage digest launched a session") {
		t.Fatalf("want the triage pass line, got:\n%s", out)
	}
	if strings.Contains(out, "queue: draining issue #42") {
		t.Fatalf("a triage pass must stop before issue pickup:\n%s", out)
	}
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil || !strings.Contains(sessionLog, "Ranked shortlist") {
		t.Fatalf("the pass must launch the digest session, not a drain:\n%s", sessionLog)
	}
}

func TestTriageStateFileFromEnv(t *testing.T) {
	dir := t.TempDir()
	e := newEnv("mlhamel/factory", dir)
	if got, want := e.TriageStateFile, filepath.Join(e.Root, "triage-state.json"); got != want {
		t.Fatalf("unset env should default next to the state root, got %q want %q", got, want)
	}
	t.Setenv("QUEUE_TRIAGE_STATE_FILE", "")
	if e := newEnv("mlhamel/factory", dir); e.TriageStateFile != "" {
		t.Fatalf("an explicitly empty QUEUE_TRIAGE_STATE_FILE disables the pass, got %q", e.TriageStateFile)
	}
	t.Setenv("QUEUE_TRIAGE_STATE_FILE", filepath.Join(dir, "custom.json"))
	if e := newEnv("mlhamel/factory", dir); e.TriageStateFile != filepath.Join(dir, "custom.json") {
		t.Fatalf("a path override must survive, got %q", e.TriageStateFile)
	}
}

func TestTriageCachedHintVerified(t *testing.T) {
	old := triageState{LastRunAt: "2026-11-01T09:00:00Z", DigestIssue: 55, PileSize: 3}
	t.Run("fresh index lag keeps the verified standing issue", func(t *testing.T) {
		e, data := triageRunSetup(t)
		triagePileFixture_(t, data, triagePileFixture)
		view := fmt.Sprintf(`{"number":55,"title":%q,"state":"OPEN","body":"<!-- %s -->\nstanding home"}`, triageDigestTitle, TriageDigestMarker)
		writeStubData(t, data, "view-55", view)
		if err := writeTriageState(e.TriageStateFile, old); err != nil {
			t.Fatal(err)
		}
		out, err := Triage(e, []string{"--force"})
		if err != nil {
			t.Fatalf("Triage: %v\n%s", err, out)
		}
		ghLog, err := envLog(t, "GH_STUB_LOG")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(ghLog, "issue view 55") || strings.Contains(ghLog, "issue create") {
			t.Fatalf("the remembered digest issue must be verified directly and kept, gh log:\n%s", ghLog)
		}
		if st := triageStateWritten(t, e); st.DigestIssue != 55 {
			t.Fatalf("want the verified digest #55 kept, got %+v", st)
		}
	})
	t.Run("a closed hint falls through to create", func(t *testing.T) {
		e, data := triageRunSetup(t)
		triagePileFixture_(t, data, triagePileFixture)
		view := fmt.Sprintf(`{"number":55,"title":%q,"state":"CLOSED","body":"<!-- %s -->"}`, triageDigestTitle, TriageDigestMarker)
		writeStubData(t, data, "view-55", view)
		t.Setenv("GH_STUB_TRIAGE_CREATE", "https://github.com/mlhamel/factory/issues/77")
		if err := writeTriageState(e.TriageStateFile, old); err != nil {
			t.Fatal(err)
		}
		out, err := Triage(e, []string{"--force"})
		if err != nil {
			t.Fatalf("Triage: %v\n%s", err, out)
		}
		if st := triageStateWritten(t, e); st.DigestIssue != 77 {
			t.Fatalf("want the fallback create claimed as #77, got %+v", st)
		}
	})
}

func TestTriageStateWritesMissingDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "not-created", "triage-state.json")
	if err := writeTriageState(path, triageState{LastRunAt: "2026-11-01T09:00:00Z"}); err != nil {
		t.Fatalf("writeTriageState must create the parent dir: %v", err)
	}
	if st := loadTriageState(path); st.LastRunAt == "" {
		t.Fatalf("the state file did not land in the fresh dir: %+v", st)
	}
}
