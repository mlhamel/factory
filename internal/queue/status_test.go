package queue

import (
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// workersLineWant is the idle two-slot worker line the status
// fixtures expect between the pass-progress line and the counts.
// respondLineWant follows it, the dedicated respond worker (#557).
const workersLineWant = "queue: workers 0/2 busy (slot-0: free, slot-1: free); max_parallel 2 — default\n"

const respondLineWant = "queue: respond worker: free — slot-respond\n"

func TestStatusNotInstalled(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)

	e := &Env{
		Repo:     "mlhamel/factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  t.TempDir(),
	}
	out, code := Status(e)
	want := notInstalledLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// legacySystemctlStubBody is systemctlStubBody plus invocation logging,
// to assert the legacy unit names are what systemd is asked about.
const legacySystemctlStubBody = `if [ "$1 $2" = "--user is-active" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_ACTIVE"
  exit 0
fi
if [ "$1 $2" = "--user show" ]; then
  echo "$*" >> "$SYSTEMCTL_LOG"
  echo "$SYSTEMCTL_RESULT"
  exit 0
fi`

func TestStatusLegacyUnitsRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "2\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")
	writeStubData(t, data, "count-agent-blocked", "0\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 2 ready, 0 working, 0 blocked\n" +
		legacyRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("SYSTEMCTL_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, wantLine := range []string{
		"--user is-active " + legacyTimerName,
		"--user show " + legacyServiceName + " -p Result --value",
	} {
		if !containsWholeLine(string(log), wantLine) {
			t.Fatalf("systemctl invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
}

func TestStatusLegacyUnitsNotRunning(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", legacySystemctlStubBody)
	t.Setenv("SYSTEMCTL_LOG", t.TempDir()+"/systemctl.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		workersLineWant +
		respondLineWant +
		"queue: ? ready, ? working, ? blocked\n" +
		legacyNotRunningLine + "\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusCountsUnknown(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		workersLineWant +
		respondLineWant +
		"queue: ? ready, ? working, ? blocked\n" +
		"queue: not running — re-run: factory install\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusFull(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-agent-blocked", "0\n")
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 3 ready, 1 working, 0 blocked\n" +
		"queue: #77 — 60% (3/5 criteria)\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	// #1109: the counts fetches follow the re-pointed blocked slot —
	// agent-blocked, human-verification and tracker, never needs-human
	// (the parked-work count HEAD's line conflated into `blocked`).
	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"agent-ready", "agent-working", "agent-blocked", "human-verification", "tracker"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsWholeLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
	if containsWholeLine(string(log), "gh issue list --repo mlhamel/factory --label needs-human --limit 100 --json number --jq length") {
		t.Fatalf("counts line must not fetch the needs-human count anymore; log:\n%s", log)
	}
}

// #1109: the REST fallback counts line splits the owner's gate wait
// and the open tracker parents out of the blocked slot — gated wears
// the gate row's brique, tracked the tracker's cuivre, both rendered
// only over their own labels' non-zero counts. The snapshot branch
// renders the same line and is asserted with the snapshot conflict
// totals.
func TestStatusFallbackGatesAndTrackers(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-agent-blocked", "2\n")
	writeStubData(t, data, "count-human-verification", "4\n")
	writeStubData(t, data, "count-tracker", "5\n")
	// The conflict pairs resolve clean — the segments under test here
	// are the two new counts, not the not-drainable one.
	writeStubData(t, data, "count-agent-ready+needs-triage", "0\n")
	writeStubData(t, data, "count-agent-ready+needs-human", "0\n")
	writeStubData(t, data, "count-agent-ready+agent-blocked", "0\n")
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 3 ready, 1 working, 2 blocked, 4 gated, 5 tracked\n" +
		"queue: #77 — 60% (3/5 criteria)\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// TestStatusFallbackConflictNotDrainable drives the REST fallback
// counts line: each ready+evictor pair — the ladder's AND pairs —
// feeds one "N not drainable" segment, positive counts only, and an
// unparseable pair count never renders a partial or wrong number.
func TestStatusFallbackConflictNotDrainable(t *testing.T) {
	seed := func(t *testing.T, pairs map[string]string) *Env {
		t.Helper()
		bin := stubPath(t)
		stubGh(t, bin)
		tokenPath := stubToken(t, bin)
		stubBin(t, bin, "systemctl", systemctlStubBody)
		t.Setenv("SYSTEMCTL_ACTIVE", "active")
		t.Setenv("SYSTEMCTL_RESULT", "success")
		data := stubGhData(t)
		writeStubData(t, data, "count-agent-ready", "3\n")
		writeStubData(t, data, "count-agent-working", "1\n")
		writeStubData(t, data, "count-needs-human", "2\n")
		writeStubData(t, data, "count-agent-blocked", "0\n")
		writeStubData(t, data, "numbers-agent-working", "77\n")
		writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")
		for name, want := range pairs {
			writeStubData(t, data, name, want)
		}
		t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
		e := &Env{
			Repo:     "mlhamel/factory",
			Slug:     "mlhamel--factory",
			LogDir:   t.TempDir(),
			TokenBin: tokenPath,
			UnitDir:  filepath.Join(t.TempDir(), "units"),
			Labels:   defaultLabels,
		}
		touchTimerFile(t, e.UnitDir, instanceTimerName(e))
		return e
	}

	t.Run("positive total renders the segment", func(t *testing.T) {
		e := seed(t, map[string]string{
			"count-agent-ready+needs-triage":  "1\n",
			"count-agent-ready+needs-human":   "2\n",
			"count-agent-ready+agent-blocked": "0\n",
		})
		out, code := Status(e)
		want := "queue: timer active, last run success\n" +
			workersLineWant +
			respondLineWant +
			"queue: 3 ready, 3 not drainable, 1 working, 0 blocked\n" +
			"queue: #77 — 60% (3/5 criteria)\n" +
			"queue: running (a pass every 1 minute)\n"
		if out != want {
			t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
		}
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d", code)
		}
		log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
		if err != nil {
			t.Fatal(err)
		}
		for _, pair := range [][2]string{
			{"agent-ready", "needs-triage"},
			{"agent-ready", "needs-human"},
			{"agent-ready", "agent-blocked"},
		} {
			wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --label %s --limit 100 --json number --jq length", pair[0], pair[1])
			if !containsWholeLine(string(log), wantLine) {
				t.Fatalf("gh invocation log missing the AND pair %q; log:\n%s", wantLine, log)
			}
		}
	})

	t.Run("all pairs zero render no segment", func(t *testing.T) {
		e := seed(t, map[string]string{
			"count-agent-ready+needs-triage":  "0\n",
			"count-agent-ready+needs-human":   "0\n",
			"count-agent-ready+agent-blocked": "0\n",
		})
		out, code := Status(e)
		want := "queue: timer active, last run success\n" +
			workersLineWant +
			respondLineWant +
			"queue: 3 ready, 1 working, 0 blocked\n" +
			"queue: #77 — 60% (3/5 criteria)\n" +
			"queue: running (a pass every 1 minute)\n"
		if out != want {
			t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
		}
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d", code)
		}
	})

	t.Run("unparseable pair counts render no segment at all", func(t *testing.T) {
		e := seed(t, map[string]string{
			"count-agent-ready+needs-triage": "1\n",
		})
		out, code := Status(e)
		want := "queue: timer active, last run success\n" +
			workersLineWant +
			respondLineWant +
			"queue: 3 ready, 1 working, 0 blocked\n" +
			"queue: #77 — 60% (3/5 criteria)\n" +
			"queue: running (a pass every 1 minute)\n"
		if out != want {
			t.Fatalf("a missing pair fixture must not render a partial number:\nwant: %q\ngot:  %q", want, out)
		}
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d", code)
		}
	})
}

// statusGraphqlFixtures seeds the REST-side fixtures shared by every
// run of the status graphql equivalence test.
func statusGraphqlFixtures(t *testing.T, data string) {
	t.Helper()
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")
	writeStubData(t, data, "count-agent-blocked", "2\n")
	writeStubData(t, data, "count-human-verification", "2\n")
	writeStubData(t, data, "count-tracker", "1\n")
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "numbers-tracker", "1039\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")
	writeStubData(t, data, "body-42", "- [x] a\n- [x] b\n- [x] c\n- [ ] d\n")
	writeStubData(t, data, "reviews-7",
		`[{"submitted_at":"2026-12-02T10:00:00Z","id":445,"user":{"login":"carol"},"body":"please rebase"}]`)
	writeStubData(t, data, "prcomments-7",
		`[{"created_at":"2026-12-01T10:00:00Z","id":111,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Rename the variable"},`+
			`{"created_at":"2026-12-01T12:00:00Z","id":999,"user":{"login":"bob"},"path":"src/b.sh","line":5,"body":"First line\nSecond \"quoted\" \\x \ta"}]`)
	writeStubData(t, data, "issuecomments-7",
		`[{"created_at":"2026-12-01T10:05:00Z","id":222,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]`)
}

// statusGraphqlFixture mirrors the REST fixtures above as one batched
// overview response: same counts, same working body, same PR bodies
// (the GH_STUB_PR_BODY default "Closes #42."), same review rows
// (including jq @tsv-sensitive bodies), same closing-issue body.
const statusGraphqlFixture = `{"data":{"repository":{"ready":{"totalCount":3},"blocked":{"totalCount":2},"gates":{"totalCount":2},` +
	`"workingTasks":{"totalCount":1,"nodes":[{"number":77,"body":"- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n"}]},` +
	`"trackers":{"totalCount":1,"nodes":[{"number":1039}]},` +
	`"pullRequests":{"nodes":[` +
	`{"number":7,"author":{"login":"app/mlhamel-openhands-agent"},"body":"Closes #42.","reviews":{"nodes":[` +
	`{"databaseId":445,"submittedAt":"2026-12-02T10:00:00Z","author":{"login":"carol"},"body":"please rebase","comments":{"nodes":[` +
	`{"databaseId":111,"createdAt":"2026-12-01T10:00:00Z","author":{"login":"alice"},"path":"src/a.sh","line":12,"originalLine":null,"body":"Rename the variable"},` +
	`{"databaseId":999,"createdAt":"2026-12-01T12:00:00Z","author":{"login":"bob"},"path":"src/b.sh","line":5,"originalLine":null,"body":"First line\nSecond \"quoted\" \\x \ta"}]}}]},` +
	`"comments":{"nodes":[{"databaseId":222,"createdAt":"2026-12-01T10:05:00Z","author":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]},` +
	`"closingIssuesReferences":{"nodes":[{"number":42,"body":"- [x] a\n- [x] b\n- [x] c\n- [ ] d\n"}]}},` +
	`{"number":8,"author":{"login":"app/mlhamel-openhands-agent"},"body":"Closes #42.","reviews":{"nodes":[]},"comments":{"nodes":[]},` +
	`"closingIssuesReferences":{"nodes":[{"number":42,"body":"- [x] a\n- [x] b\n- [x] c\n- [ ] d\n"}]}}]}}}}`

func statusGraphqlEnv(t *testing.T) (*Env, string) {
	t.Helper()
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	statusGraphqlFixtures(t, data)
	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	t.Setenv("GH_STUB_QUEUE_PR_AUTHORS", "7\tapp/mlhamel-openhands-agent\n8\tapp/mlhamel-openhands-agent")
	e := &Env{
		Repo:            "mlhamel/factory",
		Slug:            "mlhamel--factory",
		LogDir:          t.TempDir(),
		TokenBin:        tokenPath,
		UnitDir:         filepath.Join(t.TempDir(), "units"),
		Labels:          defaultLabels,
		BotUser:         "mlhamel-openhands-agent[bot]",
		ReviewStateFile: filepath.Join(t.TempDir(), "review-state.json"),
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	return e, data
}

const statusGraphqlWant = "queue: timer active, last run success\n" +
	workersLineWant +
	respondLineWant +
	"queue: 3 ready, 1 working, 2 blocked, 2 gated, 1 tracked\n" +
	"queue: #77 — 60% (3/5 criteria)\n" +
	"queue: #1039 — tracker\n" +
	"queue: PR #7 — 3 new human comments, handled at the next pass · 75% (3/4 criteria)\n" +
	"queue: PR #8 — caught up · 75% (3/4 criteria)\n" +
	"queue: running (a pass every 1 minute)\n"

// stampedEnvFixture writes the instance env file with a stamp of
// fakeBin's current stat — the act of writeEnvFile frozen at a point,
// so the test can age the binary afterwards and arm drift (#726).
func stampedEnvFixture(t *testing.T, e *Env, fakeBin string) {
	t.Helper()
	stamp, err := stampFile(fakeBin)
	if err != nil {
		t.Fatal(err)
	}
	body := "# EnvironmentFile for systemd unit " + instanceEnvName(e) + "\n" +
		"QUEUE_REPO=mlhamel/factory\n" +
		envBinStampKey + "=" + formatBinaryStamp(stamp) + "\n"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// driftStatusEnv is the env + stubs the binary-drift tests share: the
// queue page with gh counts answering "?" and systemctl silent.
func driftStatusEnv(t *testing.T, bin string) *Env {
	t.Helper()
	stubGh(t, bin)
	stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "")
	t.Setenv("SYSTEMCTL_RESULT", "")
	stubGhData(t)
	return &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: filepath.Join(bin, "gh-app-token"),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
}

// formerBinary is a stand-in factory binary on disk: the env fixture
// stamps it, then the caller replaces its content to arm the drift —
// the #718 shape where an upgrade swaps the file under a unit.
func formerBinary(t *testing.T) string {
	t.Helper()
	fakeBin := filepath.Join(t.TempDir(), "factory")
	if err := os.WriteFile(fakeBin, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return fakeBin
}

func TestStatusBinaryDriftWarns(t *testing.T) {
	bin := stubPath(t)
	e := driftStatusEnv(t, bin)
	fakeBin := formerBinary(t)
	stampedEnvFixture(t, e, fakeBin)
	if err := os.WriteFile(fakeBin, []byte("old binary, upgraded"), 0o755); err != nil {
		t.Fatal(err)
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		workersLineWant +
		respondLineWant +
		"queue: binary drift — " + instanceServiceName(e) + ", " + instanceRollupServiceName(e) +
		" rendered by an older factory binary — heal: factory install\n" +
		"queue: ? ready, ? working, ? blocked\n" +
		"queue: not running — re-run: factory install\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusQuietWhenStampMatches(t *testing.T) {
	bin := stubPath(t)
	e := driftStatusEnv(t, bin)
	// The stamp is taken from the binary as it stands — nothing edits
	// it afterwards, so the check must stay quiet.
	stampedEnvFixture(t, e, formerBinary(t))
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer unknown, last run never ran\n" +
		workersLineWant +
		respondLineWant +
		"queue: ? ready, ? working, ? blocked\n" +
		"queue: not running — re-run: factory install\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// A stampless env file — every file rendered before the stamp landed —
// leaves status quiet: the check degrades to no warning, never a
// failure.
func TestStatusQuietOnStamplessEnvFile(t *testing.T) {
	bin := stubPath(t)
	e := driftStatusEnv(t, bin)
	stampless := "# EnvironmentFile for systemd unit " + instanceEnvName(e) + "\n" +
		"QUEUE_REPO=mlhamel/factory\n"
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceEnvName(e)), []byte(stampless), 0o644); err != nil {
		t.Fatal(err)
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	if strings.Contains(out, "binary drift") {
		t.Fatalf("stampless env file must not warn:\n%s", out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// The legacy page never drift-warns: the legacy units were never
// stamped, and an instance env file left behind does not turn the
// legacy page into a warning about units it does not name.
func TestStatusLegacyQuietOnDrift(t *testing.T) {
	bin := stubPath(t)
	e := driftStatusEnv(t, bin)
	fakeBin := formerBinary(t)
	stampedEnvFixture(t, e, fakeBin)
	if err := os.WriteFile(fakeBin, []byte("old binary, upgraded"), 0o755); err != nil {
		t.Fatal(err)
	}
	touchTimerFile(t, e.UnitDir, legacyTimerName)
	out, code := Status(e)
	if strings.Contains(out, "binary drift") {
		t.Fatalf("the legacy page must not warn on binary drift:\n%s", out)
	}
	if !strings.Contains(out, "timer") {
		t.Fatalf("want a rendered legacy page, got:\n%s", out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusGraphql(t *testing.T) {
	t.Run("one batched round trip, byte-equal with the REST path", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		outREST, code := Status(e)
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d\nout:\n%s", code, outREST)
		}
		if outREST != statusGraphqlWant {
			t.Fatalf("REST output mismatch:\nwant:\n%s\ngot:\n%s", statusGraphqlWant, outREST)
		}
		runREST, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
		if err != nil {
			t.Fatal(err)
		}

		writeStubData(t, data, "status-gql.json", statusGraphqlFixture)
		outGQL, code := Status(e)
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d\nout:\n%s", code, outGQL)
		}
		if outGQL != outREST {
			t.Fatalf("graphql output differs from the REST path:\nrest:\n%s\ngql:\n%s", outREST, outGQL)
		}

		full, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
		if err != nil {
			t.Fatal(err)
		}
		gqlRun := string(full[len(runREST):])
		if got := strings.Count(gqlRun, "gh api graphql"); got != 1 {
			t.Fatalf("want exactly 1 batched gh api graphql invocation, got %d; log:\n%s", got, gqlRun)
		}
		for _, banned := range []string{"issue list", "issue view", "pr list", "pr view", "repos/"} {
			if strings.Contains(gqlRun, banned) {
				t.Fatalf("graphql run leaked a REST-style gh call %q; log:\n%s", banned, gqlRun)
			}
		}
	})

	t.Run("hydrated TSV rows equal the jq output byte for byte", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		writeStubData(t, data, "status-gql.json", statusGraphqlFixture)
		input, err := prReviewInputsErr(e, "mlhamel/factory", "7")
		if err != nil {
			t.Fatal(err)
		}
		snap := fetchStatusSnapshot(e, "mlhamel/factory", defaultLabels)
		if snap == nil {
			t.Fatal("snapshot fetch failed; fixture:\n" + statusGraphqlFixture)
		}
		if len(snap.prs) != 2 {
			t.Fatalf("want 2 prs in the snapshot, got %d", len(snap.prs))
		}
		if snap.prs[0].rows != input {
			t.Fatalf("hydrated rows differ from the jq stream\n got %q\nwant %q", snap.prs[0].rows, input)
		}
	})

	t.Run("snapshot conflict totals render the not-drainable segment", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		conflictFixture := strings.Replace(statusGraphqlFixture,
			`"ready":{"totalCount":3},"blocked":{"totalCount":2},`,
			`"ready":{"totalCount":3},"blocked":{"totalCount":2},`+
				`"conflictTriage":{"totalCount":1},"conflictHuman":{"totalCount":2},"conflictBlocked":{"totalCount":0},`,
			1)
		if conflictFixture == statusGraphqlFixture {
			t.Fatal("conflict injection anchor not found in the fixture")
		}
		writeStubData(t, data, "status-gql.json", conflictFixture)
		snap := fetchStatusSnapshot(e, "mlhamel/factory", defaultLabels)
		if snap == nil {
			t.Fatal("snapshot fetch failed; fixture:\n" + conflictFixture)
		}
		if snap.conflict != 3 {
			t.Fatalf("snapshot conflict total = %d, want 3 (1+2+0)", snap.conflict)
		}
		var b strings.Builder
		countsLine(&b, e, "mlhamel/factory", snap)
		want := "queue: 3 ready, 3 not drainable, 1 working, 2 blocked, 2 gated, 1 tracked\n"
		if b.String() != want {
			t.Fatalf("counts line mismatch:\nwant: %q\ngot:  %q", want, b.String())
		}
	})

	t.Run("tracker riders decode into trackerKids", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		// The tracker node gains the exact riders the query carries:
		// comments as the raw ledger bodies, subIssues as the flat
		// totalCount+nodes page. The decode rides the real
		// fetchStatusSnapshot unmarshal, so a wrapper-level type
		// mistake (the #1134 review miss) fails here instead of on a
		// real team tracker, where it read as "awaits expansion".
		kidsFixture := strings.Replace(statusGraphqlFixture,
			`"trackers":{"totalCount":1,"nodes":[{"number":1039}]},`,
			`"trackers":{"totalCount":1,"nodes":[{"number":1039,"comments":{"nodes":[{"body":"first"}]},`+
				`"subIssues":{"totalCount":2,"nodes":[`+
				`{"number":1041,"title":"slice-1","state":"CLOSED","body":"- [x] built","labels":{"nodes":[{"name":"team-worker"}]}},`+
				`{"number":1042,"title":"slice-2","state":"OPEN","body":"- [ ] next","labels":{"nodes":[]}}]}}]},`,
			1)
		if kidsFixture == statusGraphqlFixture {
			t.Fatal("kids injection anchor not found in the fixture")
		}
		writeStubData(t, data, "status-gql.json", kidsFixture)
		snap := fetchStatusSnapshot(e, "mlhamel/factory", defaultLabels)
		if snap == nil {
			t.Fatal("snapshot fetch failed; fixture:\n" + kidsFixture)
		}
		kids, ok := snap.trackerKids[1039]
		if !ok {
			t.Fatalf("tracker 1039 missing from trackerKids: %#v", snap.trackerKids)
		}
		if kids.Total != 2 || kids.Closed != 1 {
			t.Fatalf("kids counts: want total=2 closed=1; got total=%d closed=%d", kids.Total, kids.Closed)
		}
		if len(kids.Nodes) != 2 || kids.Nodes[0].Number != 1041 || kids.Nodes[0].State != "CLOSED" ||
			kids.Nodes[1].Number != 1042 || kids.Nodes[1].State != "OPEN" {
			t.Fatalf("kid nodes decoded flat: %#v", kids.Nodes)
		}
		if len(kids.Comments) != 1 || kids.Comments[0].Body != "first" {
			t.Fatalf("kid comments decoded: %#v", kids.Comments)
		}
	})

	t.Run("snapshot parse failure falls back to the REST path", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		writeStubData(t, data, "status-gql.json", "<not json>")
		out, code := Status(e)
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d\nout:\n%s", code, out)
		}
		if out != statusGraphqlWant {
			t.Fatalf("fallback output mismatch:\nwant:\n%s\ngot:\n%s", statusGraphqlWant, out)
		}
	})

	t.Run("graphql errors response falls back to the REST path", func(t *testing.T) {
		e, data := statusGraphqlEnv(t)
		writeStubData(t, data, "status-gql.json", `{"errors":[{"message":"Bad credentials"}]}`)
		out, code := Status(e)
		if code != 0 {
			t.Fatalf("exit code: want 0, got %d\nout:\n%s", code, out)
		}
		if out != statusGraphqlWant {
			t.Fatalf("fallback output mismatch:\nwant:\n%s\ngot:\n%s", statusGraphqlWant, out)
		}
		full, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(string(full), "gh api graphql"); got < 1 {
			t.Fatalf("want the attempted graphql fetch in the gh log, got %d invocations", got)
		}
	})
}

func TestStatusOverviewQueryBalanced(t *testing.T) {
	q := statusOverviewQuery("mlhamel/factory", defaultLabels)
	if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
		t.Fatalf("unbalanced braces (%+d): %s", c, q)
	}
	if c := strings.Count(q, "(") - strings.Count(q, ")"); c != 0 {
		t.Fatalf("unbalanced parens (%+d): %s", c, q)
	}
}

func TestStatusOverviewQueryConflictAliases(t *testing.T) {
	q := statusOverviewQuery("mlhamel/factory", defaultLabels)
	for _, want := range []string{
		`conflictTriage: issues(labels: ["agent-ready", "needs-triage"], states: [OPEN]) { totalCount }`,
		`conflictHuman: issues(labels: ["agent-ready", "needs-human"], states: [OPEN]) { totalCount }`,
		`conflictBlocked: issues(labels: ["agent-ready", "agent-blocked"], states: [OPEN]) { totalCount }`,
	} {
		if !strings.Contains(q, want) {
			t.Fatalf("overview query missing the conflict alias %q; query:\n%s", want, q)
		}
	}
	if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
		t.Fatalf("unbalanced braces (%+d): %s", c, q)
	}
	empty := statusOverviewQuery("mlhamel/factory", Labels{})
	if strings.Contains(empty, "conflict") {
		t.Fatalf("empty labels must not emit conflict aliases; query:\n%s", empty)
	}
}

// #1109: the gates alias carries the human-verification label, a
// constant inside the package — not queue config — so the overview
// query keeps counting the owner's wait even when the env empties or
// customises Labels. blocked is config like the conflicts: it skips
// when unset. Same document, two different skip rules.
func TestStatusOverviewGateAliases(t *testing.T) {
	q := statusOverviewQuery("mlhamel/factory", defaultLabels)
	gatesAlias := `gates: issues(labels: ["human-verification"], states: [OPEN]) { totalCount }`
	blockedAlias := `blocked: issues(labels: ["agent-blocked"], states: [OPEN]) { totalCount }`
	for _, want := range []string{gatesAlias, blockedAlias} {
		if !strings.Contains(q, want) {
			t.Fatalf("overview query missing the #1109 alias %q; query:\n%s", want, q)
		}
	}
	empty := statusOverviewQuery("mlhamel/factory", Labels{})
	if strings.Contains(empty, "blocked:") {
		t.Fatalf("empty labels must not emit the blocked alias; query:\n%s", empty)
	}
	if !strings.Contains(empty, gatesAlias) {
		t.Fatalf("the gates alias is a constant label — it must survive empty labels; query:\n%s", empty)
	}
	for name, doc := range map[string]string{"default": q, "empty": empty} {
		if c := strings.Count(doc, "{") - strings.Count(doc, "}"); c != 0 {
			t.Fatalf("unbalanced braces in the %s query (%+d): %s", name, c, doc)
		}
	}
}

func TestStatusOverviewQueryNodeBudget(t *testing.T) {
	nodes := statusPullWindow*statusReviewWindow*statusReviewWindow +
		statusPullWindow*statusCommentWindow +
		statusPullWindow*statusClosingWindow +
		statusWorkingWindow +
		// #1134: each tracker node rides its comment ledger and the
		// one-level sub-issue page (each child node plus its label
		// page) inline.
		statusTrackerWindow*(statusCommentWindow+trackerChildrenWindow*(1+trackerLabelWindow))
	if nodes > 500_000 {
		t.Fatalf("graphql traversal requests up to %d nodes, over GitHub's 500000 cap", nodes)
	}
}

// #1042: the batched overview query walks the open tracker parents;
// #1134: each node also carries the comment ledger and the one-level
// sub-issue page the team render maps off, still one round-trip.
func TestStatusOverviewQueryTrackersAlias(t *testing.T) {
	q := statusOverviewQuery("mlhamel/factory", defaultLabels)
	want := `trackers: issues(labels: ["tracker"], states: [OPEN], first: 10) { totalCount nodes { number comments(last: 50) { nodes { body } } subIssues(first: 50) { totalCount nodes { number title state body labels(first: 20) { nodes { name } } } } } }`
	if !strings.Contains(q, want) {
		t.Fatalf("overview query missing the trackers alias %q; query:\n%s", want, q)
	}
}

func TestStatusCustomLabels(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-rdy", "5\n")
	writeStubData(t, data, "count-wrk", "2\n")
	writeStubData(t, data, "count-blk", "1\n")

	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   Labels{Ready: "rdy", Working: "wrk", Done: "dun", NeedsHuman: "blk"},
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 5 ready, 2 working, 0 blocked\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"rdy", "wrk", "human-verification", "tracker"} {
		wantLine := fmt.Sprintf("gh issue list --repo mlhamel/factory --label %s --limit 100 --json number --jq length", label)
		if !containsWholeLine(string(log), wantLine) {
			t.Fatalf("gh invocation log missing %q; log:\n%s", wantLine, log)
		}
	}
	// #1109: the needs-human label no longer feeds the blocked slot —
	// the standalone conflated probe is gone from the counts line.
	// The ready+needs-human conflicts pair (#989-era fallback) still
	// lists --label rdy --label blk, so match the old single-label
	// invocation as an exact whole line.
	if containsWholeLine(string(log), "gh issue list --repo mlhamel/factory --label blk --limit 100 --json number --jq length") {
		t.Fatalf("counts line still probes the custom needs-human label standalone; log:\n%s", log)
	}
}

func writeNextPassTimer(t *testing.T, e *Env, calendar string) {
	t.Helper()
	if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "unit\n"
	if calendar != "" {
		body = "[Timer]\nOnCalendar=" + calendar + "\n"
	}
	if err := os.WriteFile(filepath.Join(e.UnitDir, instanceTimerName(e)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRunningCadenceLine pins the derived cadence phrase (#679): the
// installed timer's OnCalendar reads back as the running line, so an
// install at interval 15 reports 15 — while anything unreadable (unit
// missing, calendar absent or outside the *:0/N form) falls back to
// the built-in 1-minute constant.
func TestRunningCadenceLine(t *testing.T) {
	for _, c := range []struct{ calendar, want string }{
		{"*:0/15", "queue: running (a pass every 15 minutes)"},
		{"*:0/20", "queue: running (a pass every 20 minutes)"},
		{"*:0/5", "queue: running (a pass every 5 minutes)"},
		{"*:0/1", runningLine},
		{"banana split", runningLine},
	} {
		t.Run(c.calendar, func(t *testing.T) {
			e := &Env{Slug: "tester", UnitDir: t.TempDir()}
			writeNextPassTimer(t, e, c.calendar)
			if got := runningCadenceLine(e); got != c.want {
				t.Fatalf("runningCadenceLine for %q:\n got %q\nwant %q", c.calendar, got, c.want)
			}
		})
	}
	t.Run("unit missing falls back", func(t *testing.T) {
		e := &Env{Slug: "tester", UnitDir: t.TempDir()}
		if got := runningCadenceLine(e); got != runningLine {
			t.Fatalf("missing unit:\n got %q\nwant %q", got, runningLine)
		}
	})
}

func TestPassProgressLine(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	env := func(t *testing.T) *Env {
		return &Env{
			Slug:        "tester",
			LogDir:      t.TempDir(),
			UnitDir:     t.TempDir(),
			LockFile:    filepath.Join(t.TempDir(), "drain.lock"),
			MaxParallel: "2",
		}
	}

	t.Run("active next pass", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		got := passProgressLine(e, "active", instanceServiceName(e))
		if got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:25 (in 2 min)")
		}
	})

	t.Run("inactive timer", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		got := passProgressLine(e, "inactive", instanceServiceName(e))
		want := "queue: no next pass (timer inactive); last pass started 10:00"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("running pass", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		holdSlotLock(t, e, 0)
		holdSlotLock(t, e, 1)
		got := passProgressLine(e, "active", instanceServiceName(e))
		want := "queue: next pass at 10:25 (in 2 min); a pass is running now (2 sessions, started 10:00)"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("review logs are not pass logs", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		writeLogFile(t, e.LogDir, "issue-42-20261203-101500-review.log", time.Time{})
		got := passProgressLine(e, "inactive", instanceServiceName(e))
		want := "queue: no next pass (timer inactive); last pass started 10:00"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("unknown keeps pass clock", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/5")
		writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})
		got := passProgressLine(e, "unknown", instanceServiceName(e))
		if got != "queue: last pass started 10:00" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: last pass started 10:00")
		}
	})

	t.Run("spaced OnCalendar", func(t *testing.T) {
		e := env(t)
		if err := os.MkdirAll(e.UnitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "[Timer]\nOnCalendar = *:0/5\n"
		if err := os.WriteFile(filepath.Join(e.UnitDir, instanceTimerName(e)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		got := passProgressLine(e, "active", instanceServiceName(e))
		if got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:25 (in 2 min)")
		}
	})

	t.Run("quarter-hour calendar", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "*:0/15")
		got := passProgressLine(e, "active", instanceServiceName(e))
		if got != "queue: next pass at 10:30 (in 7 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:30 (in 7 min)")
		}
	})

	t.Run("empty when nothing known", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "")
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != "" {
			t.Fatalf("line omitted: got %q", got)
		}
	})

	t.Run("unparseable calendar omitted", func(t *testing.T) {
		e := env(t)
		writeNextPassTimer(t, e, "banana split")
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != "" {
			t.Fatalf("line omitted: got %q", got)
		}
	})
}

// TestPassProgressLineDispatcherBusy covers the #665 rendering fork on
// a fake PATH: the systemctl stub answers only the dispatcher probe
// (a canned key=value props file) and an empty fake /proc replaces the
// process tree, so each of the three renderings — young dispatcher
// (today's line), busy dispatcher (qualified, per-argv triage clause)
// and probe failure (today's line, fail-open) — matches byte for byte.
func TestPassProgressLineDispatcherBusy(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	// Every busy line renders a wall clock out of a local-zone product:
	// the dispatcher start rides ExecMainStartTimestampUSec and is
	// re-derived inside status.go with time.UnixMicro, whose result
	// carries time.Local — with now pinned in UTC the exact strings only
	// match on a UTC host. now lives in time.Local (the progress_test.go
	// precedent) so fixture and formatter share one location on any host;
	// start and the next firing inherit it, and the UnixMicro round-trip
	// stays timestamp-true.
	now := time.Date(2026, 12, 3, 10, 23, 50, 0, time.Local)
	statusNow = func() time.Time { return now }
	oldRoot := statusProcRoot
	t.Cleanup(func() { statusProcRoot = oldRoot })

	start := now.Add(-26 * time.Minute)
	propsFor := func(state string, pid int) string {
		return fmt.Sprintf("ActiveState=%s\nSubState=running\nExecMainPID=%d\nExecMainStartTimestampUSec=%d\n",
			state, pid, start.UnixMicro())
	}
	// stubDispatcherProps drops a systemctl stub that cats the canned
	// props for the dispatcher probe call and asserts the unit it was
	// invoked with ($3 — the probe is `systemctl --user show <service>
	// ... -p ActiveState ...`), so rewiring the probe away from
	// Status's legacy-aware service name fails the busy subtests
	// instead of silently still passing; every other invocation (the
	// pass-unit listing) prints nothing and exits 0. dead drops the
	// body: the script exits 0 printing nothing and `query` discards
	// both, so props stay empty — status must keep today's line.
	stubDispatcherProps := func(t *testing.T, dir, service, props string, dead bool) {
		t.Helper()
		propsFile := filepath.Join(dir, "systemctl-props")
		if err := os.WriteFile(propsFile, []byte(props), 0o644); err != nil {
			t.Fatal(err)
		}
		body := "case \"$*\" in *ActiveState*) if [ \"$3\" = " + service +
			" ]; then cat " + propsFile + "; else exit 1; fi ;; esac\n"
		if dead {
			body = ""
		}
		stubBin(t, dir, "systemctl", body)
	}
	writeProc := func(t *testing.T, pid, argv string) {
		t.Helper()
		statusProcRoot = t.TempDir()
		if pid == "" {
			return
		}
		dir := filepath.Join(statusProcRoot, pid)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(argv), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("young dispatcher keeps today's line", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), fmt.Sprintf(
			"ActiveState=activating\nSubState=running\nExecMainPID=4242\nExecMainStartTimestampUSec=%d\n",
			now.Add(-10*time.Second).UnixMicro()), false)
		writeProc(t, "4242", "factory\x00queue\x00run\x00")
		got := passProgressLine(e, "active", instanceServiceName(e))
		if got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("\n got %q\nwant %q", got, "queue: next pass at 10:25 (in 2 min)")
		}
	})

	t.Run("busy legacy pass qualifies the next pass", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), propsFor("activating", 4242), false)
		writeProc(t, "4242", "factory\x00queue\x00run\x00")
		want := "queue: dispatcher busy since 09:57 (26 min, factory run) — timer ticks skipped until it exits (next pass at 10:25 may be skipped)"
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("busy spawned dispatcher names the argv", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), propsFor("activating", 4242), false)
		writeProc(t, "4242", "factory\x00queue\x00spawn\x00--max-parallel\x002\x00")
		want := "queue: dispatcher busy since 09:57 (26 min, factory spawn) — timer ticks skipped until it exits (next pass at 10:25 may be skipped)"
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("busy legacy drain unit is probed by name", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, legacyServiceName, propsFor("activating", 4242), false)
		writeProc(t, "4242", "factory\x00queue\x00run\x00")
		want := "queue: dispatcher busy since 09:57 (26 min, factory run) — timer ticks skipped until it exits (next pass at 10:25 may be skipped)"
		if got := passProgressLine(e, "active", legacyServiceName); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("gone cmdline drops the triage clause", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), propsFor("activating", 4242), false)
		// Busy pid but an empty fake /proc: the cmdline read fails and
		// the line renders without the argv clause (the pid-0 shape
		// stays in TestDispatcherArgv).
		writeProc(t, "", "")
		want := "queue: dispatcher busy since 09:57 (26 min) — timer ticks skipped until it exits (next pass at 10:25 may be skipped)"
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("busy tail omitted when the calendar is unparseable", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "banana split")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), propsFor("activating", 4242), false)
		// Busy pid whose argv classifies to nothing: the busy core
		// must still render, while the unparseable calendar only drops
		// the `(next pass at ... may be skipped)` tail.
		writeProc(t, "", "")
		want := "queue: dispatcher busy since 09:57 (26 min) — timer ticks skipped until it exits"
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("garbage probe output falls back", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), "no properties here\n", false)
		writeProc(t, "4242", "factory\x00queue\x00run\x00")
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("fallback: got %q", got)
		}
	})

	t.Run("failing systemctl falls back", func(t *testing.T) {
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		dir := stubPath(t)
		stubDispatcherProps(t, dir, instanceServiceName(e), propsFor("activating", 4242), true)
		writeProc(t, "4242", "factory\x00run\x00")
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("fallback: got %q", got)
		}
	})

	t.Run("no systemctl falls back", func(t *testing.T) {
		stubPath(t)
		e := &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()}
		writeNextPassTimer(t, e, "*:0/5")
		if got := passProgressLine(e, "active", instanceServiceName(e)); got != "queue: next pass at 10:25 (in 2 min)" {
			t.Fatalf("fallback: got %q", got)
		}
	})
}

func TestDispatcherArgv(t *testing.T) {
	oldRoot := statusProcRoot
	t.Cleanup(func() { statusProcRoot = oldRoot })
	statusProcRoot = t.TempDir()
	write := func(pid, argv string) {
		t.Helper()
		if pid == "" || argv == "" {
			return
		}
		dir := filepath.Join(statusProcRoot, pid)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cmdline"), []byte(argv), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("4242", "factory\x00queue\x00run\x00")
	write("4243", "factory\x00queue\x00spawn\x00--max-parallel\x002\x00")
	write("4244", "bash\x00-c\x00sleep 300\x00")
	cases := []struct {
		name string
		pid  string
		want string
	}{
		{"legacy pass", "4242", "factory run"},
		{"stuck spawn", "4243", "factory spawn"},
		{"unrecognized argv", "4244", ""},
		{"process gone", "4245", ""},
		{"pid zero", "0", ""},
		{"pid junk", "banana", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := dispatcherArgv(c.pid); got != c.want {
				t.Fatalf("dispatcherArgv(%q): got %q, want %q", c.pid, got, c.want)
			}
		})
	}
}

func TestNextFiring(t *testing.T) {
	cases := []struct {
		name    string
		value   string
		now     time.Time
		want    string
		wantErr bool
	}{
		{"every five minutes", "*:0/5", at(10, 23, 50), "2026-12-03T10:25:00Z", false},
		{"strict after now", "*:0/5", at(10, 25, 0), "2026-12-03T10:30:00Z", false},
		{"daily morning", "*-*-* 09:00", at(10, 23, 50), "2026-12-04T09:00:00Z", false},
		{"midnight rollover", "*-*-* 00:00", at(23, 59, 30), "2026-12-04T00:00:00Z", false},
		{"weekday next monday", "Mon *-*-* 09:00", at(10, 0, 0), "2026-12-07T09:00:00Z", false},
		{"weekday range weekend", "Sat..Mon *-*-* 09:00", at(10, 0, 0), "2026-12-05T09:00:00Z", false},
		{"hour list", "*-*-* 09,15:30", at(10, 0, 0), "2026-12-03T15:30:00Z", false},
		{"minute list quirk", "*-*-* 09:00,15:30", at(10, 0, 0), "2026-12-04T09:00:30Z", false},
		{"garbage", "banana split", at(10, 0, 0), "", true},
		{"minute overflow", "*:60", at(10, 0, 0), "", true},
		{"hour overflow", "24:00", at(10, 0, 0), "", true},
		{"zero step", "*:0/0", at(10, 0, 0), "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cal, err := parseCalendar(tc.value)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q", tc.value)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCalendar(%q): %v", tc.value, err)
			}
			got, ok := nextFiring(cal, tc.now)
			if !ok {
				t.Fatalf("nextFiring(%q): no firing", tc.value)
			}
			want, _ := time.Parse(time.RFC3339, tc.want)
			if !got.Equal(want) {
				t.Fatalf("nextFiring(%q) from %v:\n got %v\nwant %v", tc.value, tc.now, got, want)
			}
		})
	}
}

func at(h, m, s int) time.Time {
	return time.Date(2026, 12, 3, h, m, s, 0, time.UTC)
}

func TestTimeSet(t *testing.T) {
	cases := []struct {
		comp string
		max  int
		want []int
	}{
		{"9", 23, []int{9}},
		{"0", 23, []int{0}},
		{"9..11", 23, []int{9, 10, 11}},
		{"3,15", 23, []int{3, 15}},
		{"*", 3, []int{0, 1, 2, 3}},
		{"*/30", 59, []int{0, 30}},
		{"9..11/2", 23, []int{9, 11}},
	}
	for _, tc := range cases {
		got, err := timeSet(tc.comp, tc.max)
		if err != nil {
			t.Fatalf("timeSet(%q, %d): %v", tc.comp, tc.max, err)
		}
		if !sameInts(got, tc.want) {
			t.Fatalf("timeSet(%q, %d): got %v want %v", tc.comp, tc.max, got, tc.want)
		}
	}
	for _, tc := range []string{"60", "-1", "9..30:bad"} {
		if _, err := timeSet(tc, 23); err == nil {
			t.Fatalf("timeSet(%q): expected error", tc)
		}
	}
	if _, err := timeSet("*:0/0", 59); err == nil {
		t.Fatal("timeSet zero step: expected error")
	}
}

func sameInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i, v := range a {
		if v != b[i] {
			return false
		}
	}
	return true
}

func TestDurationText(t *testing.T) {
	from := at(10, 0, 0)
	cases := []struct {
		delta time.Duration
		want  string
	}{
		{30 * time.Second, "in 1 min"},
		{time.Minute, "in 1 min"},
		{90 * time.Second, "in 2 min"},
		{59 * time.Minute, "in 59 min"},
		{time.Hour, "in 1h"},
		{time.Hour + time.Minute, "in 1h 1m"},
		{2 * time.Hour, "in 2h"},
		{23*time.Hour + 59*time.Minute, "in 23h 59m"},
		{24 * time.Hour, "in 1d 0h"},
		{25 * time.Hour, "in 1d 1h"},
		{48 * time.Hour, "in 2d 0h"},
	}
	for _, tc := range cases {
		if got := durationText(from, from.Add(tc.delta)); got != tc.want {
			t.Fatalf("durationText(%v): got %q want %q", tc.delta, got, tc.want)
		}
	}
}

func TestPassClock(t *testing.T) {
	now := at(10, 0, 0)
	if got := passClock(now, now.Add(25*time.Minute)); got != "10:25" {
		t.Fatalf("same day: got %q", got)
	}
	if got := passClock(now, at(0, 0, 0).AddDate(0, 0, 1)); got != "2026-12-04 00:00" {
		t.Fatalf("cross day: got %q", got)
	}
}

func TestOnCalendarIn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode-queue@tester.timer")
	if err := os.WriteFile(path, []byte("[Unit]\nDescription=x\n\n[Timer]\n  OnCalendar=*:0/5\nOnBootSec=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := onCalendarIn(path); got != "*:0/5" {
		t.Fatalf("got %q", got)
	}
	if got := onCalendarIn(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("missing file: got %q", got)
	}
}

func TestBusySlots(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock"), MaxParallel: "2"}
	if got := busySlots(e); got != 0 {
		t.Fatalf("idle: got %d", got)
	}
	holdSlotLock(t, e, 0)
	if got := busySlots(e); got != 1 {
		t.Fatalf("one held: got %d", got)
	}
	holdSlotLock(t, e, 1)
	holdSlotLock(t, e, 2)
	if got := busySlots(e); got != 2 {
		t.Fatalf("two held beyond max: got %d", got)
	}
	free := &Env{LockFile: e.LockFile}
	if got := busySlots(free); got != 2 {
		t.Fatalf("default max: got %d", got)
	}
}

// holdSlotLockStamp holds a slot lock and stamps it the way a running
// session does at start (markSlot under the flock).
func holdSlotLockStamp(t *testing.T, e *Env, i int, label string) {
	t.Helper()
	lock, err := os.OpenFile(e.SlotLockPath(i), os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	sandbox.MarkSlot(lock, label)
	t.Cleanup(func() { lock.Close() })
}

func TestWorkersLineIdle(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock")}
	want := "queue: workers 0/2 busy (slot-0: free, slot-1: free); max_parallel 2 — default"
	if got := workersLine(e); got != want {
		t.Fatalf("idle:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestWorkersLineBusyMarked(t *testing.T) {
	e := &Env{
		LockFile:      filepath.Join(t.TempDir(), "drain.lock"),
		MaxParallel:   "2",
		ConfigSources: map[string]string{"max_parallel": "env"},
	}
	holdSlotLockStamp(t, e, 0, "#502")
	want := "queue: workers 1/2 busy (slot-0: #502, slot-1: free); max_parallel 2 — QUEUE_MAX_PARALLEL"
	if got := workersLine(e); got != want {
		t.Fatalf("marked busy:\nwant: %q\ngot:  %q", want, got)
	}
}

func TestWorkersLineBusyUnmarked(t *testing.T) {
	e := &Env{
		LockFile:      filepath.Join(t.TempDir(), "drain.lock"),
		MaxParallel:   "2",
		ConfigSources: map[string]string{"max_parallel": "env"},
	}
	holdSlotLock(t, e, 0)
	want := "queue: workers 1/2 busy (slot-0: busy, slot-1: free); max_parallel 2 — QUEUE_MAX_PARALLEL"
	if got := workersLine(e); got != want {
		t.Fatalf("unmarked busy (claim window):\nwant: %q\ngot:  %q", want, got)
	}
}

// A stale lock file stamped by an old session counts no ghost worker:
// without a flock holder the slot is free and the stamp is unread.
func TestWorkersLineStaleLabelNeverShows(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock")}
	if err := os.WriteFile(e.SlotLockPath(0), []byte("#999\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	if got := busySlots(e); got != 0 {
		t.Fatalf("stale stamp counted busy: %d", got)
	}
	want := "queue: workers 0/2 busy (slot-0: free, slot-1: free); max_parallel 2 — default"
	if got := workersLine(e); got != want {
		t.Fatalf("stale stamp:\nwant: %q\ngot:  %q", want, got)
	}
}

// A free slot whose worktree holds uncommitted work is the toxic state
// #615 closed: every claim landing on it used to flip the issue to
// needs-human. The workers line marks the slot dirty so the operator
// sees it; a slot whose worktree dir is gone is probed clean again.
func TestWorkersLineDirtyWorktreeMarksSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? wip-draft.txt")
	want := "queue: workers 0/2 busy (slot-0: dirty, slot-1: free); max_parallel 2 — default"
	if got := workersLine(e); got != want {
		t.Fatalf("dirty worktree:\nwant: %q\ngot:  %q", want, got)
	}
}

// The acquire clears a previous session's leftovers under the fresh
// flock, so the claim window — between the acquire and markSlot — can
// only read plain `busy`, never the old session's identity (#548).
func TestAcquireSlotLockClearsStaleBytes(t *testing.T) {
	e := &Env{
		LockFile:    filepath.Join(t.TempDir(), "drain.lock"),
		MaxParallel: "2",
	}
	if err := os.WriteFile(e.SlotLockPath(0), []byte("#999 (conflict)\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	lock, err := e.AcquireSlotLock(0)
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil {
		t.Fatal("slot lock busy before anything held it")
	}
	t.Cleanup(func() { lock.Close() })
	raw, err := os.ReadFile(e.SlotLockPath(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Fatalf("acquire left stale bytes: %q", raw)
	}
	if got := busySlots(e); got != 1 {
		t.Fatalf("held slot counted busy: %d", got)
	}
	want := "queue: workers 1/2 busy (slot-0: busy, slot-1: free); max_parallel 2 — QUEUE_MAX_PARALLEL"
	if got := workersLine(e); got != want {
		t.Fatalf("claim window label:\nwant: %q\ngot:  %q", want, got)
	}
}

// max_parallel 1 is a single drain worker (issue #557): the respond
// worker is no longer a slot inside the pool, it reports separately.
func TestWorkersLineSingleSlot(t *testing.T) {
	e := &Env{
		LockFile:      filepath.Join(t.TempDir(), "drain.lock"),
		MaxParallel:   "1",
		ConfigSources: map[string]string{"max_parallel": "file"},
	}
	want := "queue: workers 0/1 busy (slot-0: free); max_parallel 1 — factory.toml"
	if got := workersLine(e); got != want {
		t.Fatalf("single slot:\nwant: %q\ngot:  %q", want, got)
	}
}

// The respond worker line tracks the dedicated respond lock only: free
// with no live flock, busy with the stamped identity of the live
// session, and never fooled by a stale or empty lock file.
func TestRespondLineTracksTheRespondLock(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock")}
	busy, label := respondState(e)
	if busy {
		t.Fatalf("no lock yet: respondState busy, label %q", label)
	}
	if got := respondLine(e); got != "queue: respond worker: free — slot-respond" {
		t.Fatalf("free line:\nwant: %q\ngot:  %q", "queue: respond worker: free — slot-respond", got)
	}

	lock, err := os.OpenFile(e.RespondLockPath(), os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
	sandbox.MarkSlot(lock, "review #9 (conflicts)")
	busy, label = respondState(e)
	if !busy || label != "review #9 (conflicts)" {
		t.Fatalf("stamped lock: busy %v, label %q", busy, label)
	}
	if got := respondLine(e); got != "queue: respond worker: busy (review #9 (conflicts)) — slot-respond" {
		t.Fatalf("busy line:\nwant: %q\ngot:  %q", "queue: respond worker: busy (review #9 (conflicts)) — slot-respond", got)
	}
	lock.Close()
	// A stamped file without a live flock counts no ghost responder.
	busy, label = respondState(e)
	if busy {
		t.Fatalf("stale stamp counted busy, label %q", label)
	}
	if got := respondLine(e); got != "queue: respond worker: free — slot-respond" {
		t.Fatalf("stale line:\nwant: %q\ngot:  %q", "queue: respond worker: free — slot-respond", got)
	}
}

func TestWorkersLineSource(t *testing.T) {
	cases := []struct {
		name        string
		maxParallel string
		sources     map[string]string
		want        string
	}{
		{"map env", "2", map[string]string{"max_parallel": "env"}, "QUEUE_MAX_PARALLEL"},
		{"map file", "", map[string]string{"max_parallel": "file"}, "factory.toml"},
		{"map default", "", map[string]string{"max_parallel": "default"}, "default"},
		{"fallback env", "3", nil, "QUEUE_MAX_PARALLEL"},
		{"fallback default", "", nil, "default"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock"), MaxParallel: tc.maxParallel, ConfigSources: tc.sources}
			if got := maxParallelSource(e); got != tc.want {
				t.Fatalf("max_parallel source: want %q, got %q", tc.want, got)
			}
		})
	}
}

// markSlot stamps under the holder's flock; a re-stamp truncates the
// longer previous label, and a nil slot is a silent no-op.
func TestMarkSlot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue-slot-0.lock")
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	sandbox.MarkSlot(lock, "#502")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "#502\n" {
		t.Fatalf("stamp: got %q", raw)
	}
	sandbox.MarkSlot(lock, "#7")
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "#7\n" {
		t.Fatalf("re-stamp truncates: got %q", raw)
	}
	sandbox.MarkSlot(nil, "#7")
}

func writeReviewState(t *testing.T, path, pr, ts string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf("{\n  %q: %q,\n  \"__sentinel__\": null\n}\n", pr, ts)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func reviewRow(ts, user, body string) string {
	return fmt.Sprintf(`[{"submitted_at":%q,"id":445,"user":{"login":%q},"body":%q}]`, ts, user, body)
}

func TestPrStatusLine(t *testing.T) {
	t.Run("pending one", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "please rebase"))
		got := prStatusLine(e, "mlhamel/factory", 7)
		want := "queue: PR #7 — 1 new human comment, handled at the next pass · n/a"
		if got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("pending two", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		rows := "[{\"submitted_at\":\"2026-12-02T10:00:00Z\",\"id\":445,\"user\":{\"login\":\"carol\"},\"body\":\"one\"}," +
			"{\"submitted_at\":\"2026-12-02T11:00:00Z\",\"id\":446,\"user\":{\"login\":\"alice\"},\"body\":\"two\"}]"
		writeStubData(t, data, "reviews-7", rows)
		want := "queue: PR #7 — 2 new human comments, handled at the next pass · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up with a closing issue's progress", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "body-42", "- [x] a\n- [x] b\n- [x] c\n- [ ] d\n")
		want := "queue: PR #7 — caught up · 75% (3/4 criteria)"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up past watermark", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T08:00:00Z", "carol", "older than the watermark"))
		writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T09:00:00Z")
		want := "queue: PR #7 — caught up · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("caught up with log clock", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "fresh"))
		writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T10:00:00Z")
		writeLogFile(t, e.LogDir, "issue-7-20261202-120000-review.log", time.Time{})
		want := "queue: PR #7 — caught up (last review session 12:00) · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("skips bot comments", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		writeStubData(t, data, "reviews-7",
			`[{"submitted_at":"2026-12-02T10:00:00Z","id":445,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"mine"}]`)
		want := "queue: PR #7 — caught up · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("review in progress", func(t *testing.T) {
		e, data := reviewQueryEnv(t)
		// pgrep resolves via PATH — the stubs dir, since drainEnv now
		// points e.RepoDir at its parent (the #413 split).
		stubPgrep(t, filepath.Join(e.RepoDir, "stubs"))
		writeStubData(t, data, "live-7", "1\n")
		want := "queue: PR #7 — review in progress · n/a"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})

	t.Run("unknown on token failure", func(t *testing.T) {
		e, _ := reviewQueryEnv(t)
		// A TokenBin naming a missing file no longer fails the mint —
		// #891 falls through to the in-process leg — so the
		// deterministic failure mode here is a rejecting helper: the
		// mint dies before gh runs, and the PR line degrades to "?".
		e.TokenBin = stubTokenBody(t, filepath.Join(e.RepoDir, "stubs"),
			"printf 'boom: not accessible' >&2\nexit 3")
		want := "queue: PR #7 — ?"
		if got := prStatusLine(e, "mlhamel/factory", 7); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})
}

func TestStatusWithPrLines(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	pathDir, data := drainSetup(t)
	stubBin(t, pathDir, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	t.Setenv("GH_STUB_PR_NUMBERS", "9\n7\n8")
	writeStubData(t, data, "count-agent-ready", "0\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")
	writeStubData(t, data, "count-agent-blocked", "0\n")
	writeStubData(t, data, "reviews-7", reviewRow("2026-12-02T10:00:00Z", "carol", "please rebase"))
	writeStubData(t, data, "live-9", "1\n")

	e := drainEnv(t, pathDir)
	e.BotUser = "mlhamel-openhands-agent[bot]"
	t.Setenv("GH_STUB_PR_BOT_USER", "app/mlhamel-openhands-agent")
	e.ReviewStateFile = filepath.Join(filepath.Dir(pathDir), "review-state.json")
	writeReviewState(t, e.ReviewStateFile, "7", "2026-12-02T09:00:00Z")
	original, err := os.ReadFile(e.ReviewStateFile)
	if err != nil {
		t.Fatal(err)
	}
	e.UnitDir = filepath.Join(t.TempDir(), "units")
	writeNextPassTimer(t, e, "*:0/5")
	e.Labels = defaultLabels

	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		"queue: next pass at 10:25 (in 2 min)\n" +
		workersLineWant +
		respondLineWant +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: PR #7 — 1 new human comment, handled at the next pass · n/a\n" +
		"queue: PR #8 — caught up · n/a\n" +
		"queue: PR #9 — review in progress · n/a\n" +
		"queue: running (a pass every 5 minutes)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	current, err := os.ReadFile(e.ReviewStateFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(current) != string(original) {
		t.Fatalf("watermark must stay untouched, got:\n%s", current)
	}
}

func TestStatusVerboseDetail(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
		Verbose:  true,
	}
	writeNextPassTimer(t, e, "*:0/5")
	if err := os.WriteFile(filepath.Join(e.LogDir, "issue-42-20261204-090000.log"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, code := Status(e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if !containsWholeLine(out, "queue: timer active, last run success") {
		t.Fatalf("the default report must stay, got:\n%s", out)
	}
	timerUnit := filepath.Join(e.UnitDir, instanceTimerName(e))
	if !containsWholeLine(out, "queue: status detail: timer unit "+timerUnit+" fires on schedule *:0/5") {
		t.Fatalf("verbose timer detail missing, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: status detail: service unit "+filepath.Join(e.UnitDir, instanceServiceName(e))) {
		t.Fatalf("verbose service detail missing, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: status detail: 1 session log in "+e.LogDir) {
		t.Fatalf("verbose log count missing, got:\n%s", out)
	}
}

// pgrepListStubBody makes `pgrep -a -f` print the session rows the
// test seeds in PGREP_LIST_OUT — the -a form prints "pid argv..." per
// running command.
const pgrepListStubBody = `cat "${PGREP_LIST_OUT:?}"`

// conflictSessionLine fakes one `pgrep -a -f` row: pid, then the
// opencode run argv — title flag, model flag, and the prompt text
// whose fingerprints (`pull request #<n> in <slug>` and `(branch,
// commit <sha>)`) conflictSessionsRunning parses. An empty branch
// omits the head-segment so the sha regex misses, like a prompt the
// fingerprint can't be read from.
func conflictSessionLine(pr, branch, sha, title string) string {
	line := fmt.Sprintf("1234567 opencode run --standalone --auto --archived --title %s -m ollama/glm-5.3-flash:cloud -- "+
		"You are the factory's agent running a conflict-resolution session for pull request #%s in mlhamel--factory.",
		title, pr)
	if branch != "" {
		line += fmt.Sprintf(" The checkout in this session is on the PR head branch (%s, commit %s).", branch, sha)
	}
	return line + " Bring it up to date first: git fetch origin master && git merge origin/master."
}

// conflictStatusEnv is a timer-active status env whose pgrep prints
// seeded rows and whose conflicts state file sits at a throwaway path.
func conflictStatusEnv(t *testing.T) *Env {
	t.Helper()
	bin := stubPath(t)
	stubGh(t, bin)
	stubBin(t, bin, "pgrep", pgrepListStubBody)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "0\n")
	writeStubData(t, data, "count-agent-working", "0\n")
	writeStubData(t, data, "count-needs-human", "0\n")
	writeStubData(t, data, "count-agent-blocked", "0\n")
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: stubToken(t, bin),
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	e.ConflictsStateFile = filepath.Join(t.TempDir(), "conflicts-state.json")
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	return e
}

// setPgrepRows installs the `pgrep -a -f` stdout the stub dumps — the
// rows must live in a real file because the stub body cats the path
// named by PGREP_LIST_OUT.
func setPgrepRows(t *testing.T, rows ...string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pgrep-rows.txt")
	if err := os.WriteFile(path, []byte(strings.Join(rows, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PGREP_LIST_OUT", path)
}

func writeConflictsState(t *testing.T, e *Env, content string) {
	t.Helper()
	if err := os.WriteFile(e.ConflictsStateFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestStatusConflictClaims(t *testing.T) {
	e := conflictStatusEnv(t)
	writeConflictsState(t, e, `{"__sentinel__": null, "99#": "no colon marker", "12#:abc1234": "abc1234", `+
		`"13#:beef456": "beef456@2", "14#:daad111": "daad111@2!", "15#:eedd222": "eedd222@3!"}`)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: conflicts — PR #12 head abc1234 · in-flight (no settle recorded — session not running)\n" +
		"queue: conflicts — PR #13 head beef456 · clean (2 settles recorded — relaunchable below the 3-attempt cap)\n" +
		"queue: conflicts — PR #14 head daad111 · failed (hard failure on attempt 2 of 3 — flagged needs-human)\n" +
		"queue: conflicts — PR #15 head eedd222 · needs-human (3/3 settle attempts exhausted — a human needs to rebase with master)\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusConflictRunningSessions(t *testing.T) {
	e := conflictStatusEnv(t)
	writeConflictsState(t, e, `{"__sentinel__": null, "98#:beef999": "beef999@2!", "99#:cafe123": "cafe123@1", "99#:cafe777": "cafe777"}`)
	setPgrepRows(t,
		conflictSessionLine("97", "agent/issue-97-rebase", "dead999", "mlhamel--factory #97: rebase conflict pass"),
		conflictSessionLine("98", "", "", "mlhamel--factory #98: unmarked rebase pass"),
		conflictSessionLine("99", "agent/issue-99-rebase", "cafe777", "mlhamel--factory #99: rebase conflict pass"),
		conflictSessionLine("99", "agent/issue-99-rebase", "cafe555", "mlhamel--factory #99: newer head pass"),
	)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: conflicts — PR #98 head beef999 · running (attempt 3/3) — session \"mlhamel--factory #98: unmarked rebase pass\"\n" +
		"queue: conflicts — PR #99 head cafe123 · clean (1 settle recorded — relaunchable below the 3-attempt cap)\n" +
		"queue: conflicts — PR #99 head cafe777 · running (attempt 1/3) — session \"mlhamel--factory #99: rebase conflict pass\"\n" +
		"queue: conflicts — PR #97 · running (no watermark claim) — session \"mlhamel--factory #97: rebase conflict pass\"\n" +
		"queue: conflicts — PR #99 · running (no watermark claim) — session \"mlhamel--factory #99: newer head pass\"\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// ciSessionLine fakes one `pgrep -a -f` row for a CI-fix session: same
// shape as conflictSessionLine, the CI-fix prompt noun and the CI
// prompt's up-to-date rule instead of the rebase one.
func ciSessionLine(pr, branch, sha, title string) string {
	line := fmt.Sprintf("1234567 opencode run --standalone --auto --archived --title %s -m ollama/glm-5.3-flash:cloud -- "+
		"You are the factory's agent running a CI-fix session for pull request #%s in mlhamel--factory.",
		title, pr)
	if branch != "" {
		line += fmt.Sprintf(" The checkout in this session is on the PR head branch (%s, commit %s).", branch, sha)
	}
	return line + " Bring it up to date first: git fetch origin && git pull --ff-only origin master."
}

// ciStatusEnv extends conflictStatusEnv with a throwaway CI ledger;
// the conflicts ledger stays at its own throwaway path so each test
// seeds exactly the section it renders.
func ciStatusEnv(t *testing.T) *Env {
	t.Helper()
	e := conflictStatusEnv(t)
	e.CIStateFile = filepath.Join(t.TempDir(), "ci-state.json")
	return e
}

func writeCIState(t *testing.T, e *Env, content string) {
	t.Helper()
	if err := os.WriteFile(e.CIStateFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestStatusCIRender pins the ci section of Status: the claim lines in
// the CI dialect (attemptNoun, "look at the checks") under the CI max
// of 2 — the human mirror of the respond watermark gates.
func TestStatusCIRender(t *testing.T) {
	e := ciStatusEnv(t)
	writeCIState(t, e, `{"__sentinel__": null, "12#:abc1234": "abc1234", "13#:beef456": "beef456@2", "14#:daad111": "daad111@2!"}`)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: CI-fix — PR #12 head abc1234 · in-flight (attempt 1 of 2 claimed — session not running)\n" +
		"queue: CI-fix — PR #13 head beef456 · clean (2 attempts recorded — relaunchable below the 2-attempt cap)\n" +
		"queue: CI-fix — PR #14 head daad111 · needs-human (2/2 CI-fix attempts exhausted — a human needs to look at the checks)\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

// TestStatusCIRunningSessions pins the probe isolation (#1017): the
// CI-fix probe must attach the CI-fix session to its claim and leave
// the conflict-resolution session to the conflicts section — a shared
// pgrep list must never cross-attach the two signals.
func TestStatusCIRunningSessions(t *testing.T) {
	e := ciStatusEnv(t)
	writeCIState(t, e, `{"__sentinel__": null, "99#:fa11afe": "fa11afe"}`)
	setPgrepRows(t,
		ciSessionLine("99", "agent/issue-99-ci", "fa11afe", "mlhamel--factory #99: CI-fix pass"),
		conflictSessionLine("97", "agent/issue-97-rebase", "dead999", "mlhamel--factory #97: rebase conflict pass"),
	)
	out, code := Status(e)
	want := "queue: timer active, last run success\n" +
		workersLineWant +
		respondLineWant +
		"queue: 0 ready, 0 working, 0 blocked\n" +
		"queue: conflicts — PR #97 · running (no watermark claim) — session \"mlhamel--factory #97: rebase conflict pass\"\n" +
		"queue: CI-fix — PR #99 head fa11afe · running (attempt 1/2) — session \"mlhamel--factory #99: CI-fix pass\"\n" +
		"queue: running (a pass every 1 minute)\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestStatusJSONConflicts(t *testing.T) {
	e := conflictStatusEnv(t)
	writeConflictsState(t, e, `{"__sentinel__": null, "98#:beef999": "beef999@2!", "99#:cafe123": "cafe123@1", "99#:cafe777": "cafe777"}`)
	setPgrepRows(t,
		conflictSessionLine("97", "agent/issue-97-rebase", "dead999", "mlhamel--factory #97: rebase conflict pass"),
		conflictSessionLine("98", "", "", "mlhamel--factory #98: unmarked rebase pass"),
		conflictSessionLine("99", "agent/issue-99-rebase", "cafe777", "mlhamel--factory #99: rebase conflict pass"),
	)
	out, code := StatusJSON(e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	var got conflictData
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("parse %q: %v", out, err)
	}
	if len(got.Claims) != 3 {
		t.Fatalf("claims: want 3, got %d (%q)", len(got.Claims), out)
	}
	if got.Claims[0].Pr != "98" || got.Claims[0].Sha != "beef999" {
		t.Fatalf("claims[0]: want PR 98 beef999, got %+v", got.Claims[0])
	}
	if got.Claims[0].Settles != 2 || got.Claims[0].SettleLimit != 3 || !got.Claims[0].Exhausted {
		t.Fatalf("claims[0] watermark: got %+v", got.Claims[0])
	}
	if !got.Claims[0].Running {
		t.Fatalf("claims[0] must be running (sha-less session, one claim for the PR)")
	}
	if got.Claims[0].Outcome != "failed" || got.Claims[0].SessionTitle != "mlhamel--factory #98: unmarked rebase pass" {
		t.Fatalf("claims[0] outcome/title: got %+v", got.Claims[0])
	}
	if got.Claims[1].Outcome != "clean" || got.Claims[1].Running {
		t.Fatalf("claims[1]: want clean and idle, got %+v", got.Claims[1])
	}
	if !got.Claims[2].Running || got.Claims[2].Outcome != "in-flight" {
		t.Fatalf("claims[2]: want running in-flight, got %+v", got.Claims[2])
	}
	if got.Claims[2].SessionTitle != "mlhamel--factory #99: rebase conflict pass" {
		t.Fatalf("claims[2] title: got %+v", got.Claims[2])
	}
	if len(got.Sessions) != 1 {
		t.Fatalf("sessions: want the 1 unmatched session, got %d (%q)", len(got.Sessions), out)
	}
	if got.Sessions[0].Pr != "97" || got.Sessions[0].Sha != "dead999" ||
		got.Sessions[0].SessionTitle != "mlhamel--factory #97: rebase conflict pass" {
		t.Fatalf("sessions[0]: got %+v", got.Sessions[0])
	}
	if strings.Contains(out, `"matched"`) {
		t.Fatalf("the Matched bookkeeping field must not serialize: %s", out)
	}
}

func TestStatusJSONEmpty(t *testing.T) {
	e := conflictStatusEnv(t)
	out, code := StatusJSON(e)
	want := "{\n  \"conflictClaims\": [],\n  \"conflictSessions\": []\n}\n"
	if out != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, out)
	}
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
}

func TestPassUnitsSeg(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "systemctl", "printf '%s' \"$SYSTEMCTL_STUB_UNITS\"")
	one := "opencode-queue-pass-tester-1001.service active running\n"
	two := one + "opencode-queue-pass-tester-1002.service active running\n"
	env := func() *Env { return &Env{Slug: "tester", LogDir: t.TempDir(), UnitDir: t.TempDir()} }

	t.Setenv("SYSTEMCTL_STUB_UNITS", one)
	if got := passUnitsSeg(env()); got != "pass unit opencode-queue-pass-tester-1001.service running now" {
		t.Fatalf("single pass unit:\n got %q\nwant \"pass unit opencode-queue-pass-tester-1001.service running now\"", got)
	}

	t.Setenv("SYSTEMCTL_STUB_UNITS", two)
	if got := passUnitsSeg(env()); got != "2 pass units running now (opencode-queue-pass-tester-1001.service, opencode-queue-pass-tester-1002.service)" {
		t.Fatalf("two pass units:\n got %q", got)
	}

	t.Setenv("SYSTEMCTL_STUB_UNITS", "")
	if got := passUnitsSeg(env()); got != "" {
		t.Fatalf("no pass units must yield an empty seg, got %q", got)
	}
}

// TestBreakerStatusLine pins the format contract of the one hold line
// every surface shares (issue #1088): reason, open age, probe ages —
// each segment failing open (an undateable field is omitted, never
// blocks the line), and closed or disabled rendering nothing at all.
func TestBreakerStatusLine(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	orig := statusNow
	t.Cleanup(func() { statusNow = orig })
	statusNow = func() time.Time { return now }

	e := &Env{BreakerStateFile: filepath.Join(t.TempDir(), "breaker.json")}
	seed := func(rec breakerRecord) {
		t.Helper()
		if err := writeBreaker(e, rec); err != nil {
			t.Fatal(err)
		}
	}
	if got := breakerStatusLine(e); got != "" {
		t.Fatalf("disabled breaker renders %q, want empty", got)
	}
	seed(breakerRecord{State: breakerStateClosed, Reason: "probe green"})
	if got := breakerStatusLine(e); got != "" {
		t.Fatalf("closed breaker renders %q, want empty", got)
	}
	seed(breakerRecord{State: breakerStateOpen, Reason: "substrate down", Since: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339), LastProbe: "garbage", NextProbe: "also garbage"})
	want := "queue: infra breaker OPEN — substrate down, open 5m ago"
	if got := breakerStatusLine(e); got != want {
		t.Errorf("undateable probe fields: got %q, want %q", got, want)
	}
	seed(breakerRecord{State: breakerStateOpen, Reason: "  ", Since: now.Add(-5 * time.Minute).UTC().Format(time.RFC3339)})
	want = "queue: infra breaker OPEN — recorded infra failure, open 5m ago"
	if got := breakerStatusLine(e); got != want {
		t.Errorf("blank reason falls back: got %q, want %q", got, want)
	}
	seed(breakerRecord{State: breakerStateOpen, Reason: "substrate down", Since: "garbage"})
	want = "queue: infra breaker OPEN — substrate down"
	if got := breakerStatusLine(e); got != want {
		t.Errorf("undateable since: got %q, want %q", got, want)
	}
	seed(breakerRecord{
		State:     breakerStateOpen,
		Reason:    "substrate down",
		Since:     now.Add(-5 * time.Minute).UTC().Format(time.RFC3339),
		LastProbe: now.Add(-3 * time.Minute).UTC().Format(time.RFC3339),
		NextProbe: now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
	})
	want = "queue: infra breaker OPEN — substrate down, open 5m ago, last probe 3m ago, next probe in 30 min"
	if got := breakerStatusLine(e); got != want {
		t.Errorf("full record: got %q, want %q", got, want)
	}
	seed(breakerRecord{
		State:     breakerStateOpen,
		Reason:    "substrate down",
		Since:     now.Add(-90 * time.Minute).UTC().Format(time.RFC3339),
		NextProbe: now.Add(-1 * time.Minute).UTC().Format(time.RFC3339),
	})
	want = "queue: infra breaker OPEN — substrate down, open 1h ago, next probe due"
	if got := breakerStatusLine(e); got != want {
		t.Errorf("due probe: got %q, want %q", got, want)
	}
}

// TestStatusSurfaceCarriesOneBreakerLine drives the assembled status
// surface: while the record reads open, exactly ONE infra line rides
// ahead of the counts (issue #1088 AC1), and a closed record leaves
// the surface without one.
func TestStatusSurfaceCarriesOneBreakerLine(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	stubBin(t, bin, "systemctl", systemctlStubBody)
	t.Setenv("SYSTEMCTL_ACTIVE", "active")
	t.Setenv("SYSTEMCTL_RESULT", "success")
	data := stubGhData(t)
	writeStubData(t, data, "count-agent-ready", "3\n")
	writeStubData(t, data, "count-agent-working", "1\n")
	writeStubData(t, data, "count-needs-human", "2\n")

	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	orig := statusNow
	t.Cleanup(func() { statusNow = orig })
	statusNow = func() time.Time { return now }

	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")
	e := &Env{
		Repo:             "mlhamel/factory",
		Slug:             "mlhamel--factory",
		LogDir:           t.TempDir(),
		TokenBin:         tokenPath,
		UnitDir:          filepath.Join(t.TempDir(), "units"),
		Labels:           defaultLabels,
		BreakerStateFile: filepath.Join(t.TempDir(), "breaker.json"),
	}
	touchTimerFile(t, e.UnitDir, instanceTimerName(e))
	seed := func(rec breakerRecord) {
		t.Helper()
		if err := writeBreaker(e, rec); err != nil {
			t.Fatal(err)
		}
	}

	fresh := func() breakerRecord {
		return breakerRecord{
			State:     breakerStateOpen,
			Reason:    "substrate down",
			Since:     now.Add(-5 * time.Minute).UTC().Format(time.RFC3339),
			NextProbe: now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
		}
	}

	open := fresh()
	open.LastProbe = now.Add(-3 * time.Minute).UTC().Format(time.RFC3339)
	seed(open)
	out, code := Status(e)
	if code != 0 {
		t.Fatalf("open surface exit: %d\n%s", code, out)
	}
	if n := strings.Count(out, "infra breaker OPEN"); n != 1 {
		t.Fatalf("open surface carries %d infra lines, want exactly 1:\n%s", n, out)
	}
	if !containsFragment(out, "queue: infra breaker OPEN — substrate down, open 5m ago, last probe 3m ago, next probe in 30 min") {
		t.Fatalf("open surface lost the hold line detail:\n%s", out)
	}
	if i, j := strings.Index(out, "infra breaker OPEN"), strings.Index(out, "queue: 3 ready"); i < 0 || j < 0 || i > j {
		t.Errorf("the infra line must ride ahead of the counts:\n%s", out)
	}

	seed(breakerRecord{State: breakerStateClosed})
	out, _ = Status(e)
	if strings.Contains(out, "infra breaker OPEN") {
		t.Fatalf("closed surface must lose the infra line:\n%s", out)
	}
}

// TestStatusDetailIsFailOpen holds the segment contract together: a
// record that lost its reason still renders the line with the
// recorded-infrastructure fallback, never a bare marker.
func TestStatusDetailIsFailOpen(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	orig := statusNow
	t.Cleanup(func() { statusNow = orig })
	statusNow = func() time.Time { return now }
	path := filepath.Join(t.TempDir(), "breaker.json")
	e := &Env{BreakerStateFile: path}
	if err := writeBreaker(e, breakerRecord{State: breakerStateOpen, Reason: "\n\t"}); err != nil {
		t.Fatal(err)
	}
	if got, want := breakerStatusLine(e), "queue: infra breaker OPEN — recorded infra failure"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
