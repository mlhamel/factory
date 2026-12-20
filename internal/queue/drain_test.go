package queue

// Tests for the drain-failure sentinel (#942): the costs.jsonl record
// (kind "drain", outcome "error") a failed pass leaves behind, its
// status-surface segment and its stats-surface accounting.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// drainReadLines reads the raw cost-log lines back (costLines decodes
// them, these tests need to re-decode with their own probes or count
// them).
func drainReadLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read cost log %s: %v", path, err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}

// drainSentinelLine renders one costs.jsonl sentinel the way drainStamp
// writes them: no model, no tokens, no duration. issue carries the raw
// JSON value ("942" or 942).
func drainSentinelLine(stamp, repo, issue, kind, reason string) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`{"time":%q`, stamp))
	if repo != "" {
		b.WriteString(fmt.Sprintf(`,"repo":%q`, repo))
	}
	if issue != "" {
		b.WriteString(`,"issue":` + issue)
	}
	if kind != "" {
		b.WriteString(fmt.Sprintf(`,"kind":%q`, kind))
	} else {
		b.WriteString(`,"kind":"drain"`)
	}
	b.WriteString(`,"outcome":"error"`)
	if reason != "" {
		b.WriteString(fmt.Sprintf(`,"reason":%q`, reason))
	}
	b.WriteString(`}`)
	return b.String()
}

// TestDrainStampShape pins the sentinel record the per-task sites
// leave: kind drain, outcome error, the failure text as reason, and no
// token/duration payload — a wedge marker, not a session.
func TestDrainStampShape(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	e := &Env{CostFile: path}

	drainStamp(e, "o/r", "42", "spawn failed", nil) // nil say: recordCost tolerates it
	lines := drainReadLines(t, path)
	if len(lines) != 1 {
		t.Fatalf("want 1 sentinel line, got %d:\n%s", len(lines), lines)
	}
	var rec costRecord
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatalf("bad line %q: %v", lines[0], err)
	}
	if rec.Kind != "drain" || rec.Outcome != "error" {
		t.Fatalf("kind/outcome = %q/%q, want drain/error:\n%s", rec.Kind, rec.Outcome, lines[0])
	}
	if rec.Reason != "spawn failed" {
		t.Fatalf("reason = %q, want the failure text", rec.Reason)
	}
	if rec.Issue != "42" || rec.Repo != "o/r" {
		t.Fatalf("repo/issue = %q/%q, want the task's pair", rec.Repo, rec.Issue)
	}
	if rec.TokensIn != nil || rec.TokensOut != nil || rec.DurationS != 0 {
		t.Fatalf("sentinel must carry no session payload:\n%s", lines[0])
	}
	if _, err := time.Parse(time.RFC3339, rec.Time); err != nil {
		t.Fatalf("time %q broke RFC3339: %v", rec.Time, err)
	}
}

// One failure, one sentinel: a per-task stamp makes the error
// drainStampedError, and the run-level gate passes it through without
// re-stamping. An unstamped run-level error still stamps exactly once.
func TestRunStampOneSentinelPerFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "costs.jsonl")
	e := &Env{CostFile: path}

	// The per-task site's move: stamp, then wrap.
	drainStamp(e, "o/r", "42", "spawn failed", nil)
	stamped := wrapDrainStamped(fmt.Errorf("spawn failed"))
	if !isDrainStamped(stamped) {
		t.Fatalf("wrapDrainStamped lost the marker")
	}
	if isDrainStamped(fmt.Errorf("spawn failed")) {
		t.Fatalf("plain errors must not read as stamped")
	}
	if got := runStamp(e, "o/r", stamped, nil); got != stamped {
		t.Fatalf("runStamp wrapped a stamped error: %v", got)
	}
	// runStamp on nil is a no-op.
	if got := runStamp(e, "o/r", nil, nil); got != nil {
		t.Fatalf("runStamp(nil) = %v, want nil", got)
	}
	// A run-level error nobody stamped stamps once.
	runStamp(e, "o/r", fmt.Errorf("lock broken"), nil)

	lines := drainReadLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("want exactly one sentinel per failure (2), got %d:\n%s", len(lines), lines)
	}
	var last costRecord
	if err := json.Unmarshal([]byte(lines[1]), &last); err != nil {
		t.Fatalf("bad line %q: %v", lines[1], err)
	}
	if last.Reason != "lock broken" || last.Issue != "" {
		t.Fatalf("run-level sentinel = %+v, want reason with empty issue", last)
	}
}

func drainStatusEnv(t *testing.T, lines ...string) *Env {
	t.Helper()
	e := &Env{Slug: "tester", LogDir: t.TempDir(), CostFile: filepath.Join(t.TempDir(), "costs.jsonl")}
	if len(lines) > 0 {
		statsWriteLog(t, e.CostFile, lines...)
	}
	return e
}

func TestDrainFailSeg(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC)
	long := strings.Repeat("x", 150)
	// 121 three-byte runes: a byte cut would tear the 121st rune in
	// half and leave an invalid UTF-8 sequence, a rune cut keeps the
	// segment valid (#959).
	cjk := strings.Repeat("锁", 121)

	cases := []struct {
		name  string
		lines []string
		want  string
	}{
		{"no cost log", nil, ""},
		{"sentinel only",
			[]string{drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died")},
			"last pass failed 10:20: systemd-run died"},
		{"yesterday sentinel keeps its date",
			[]string{drainSentinelLine("2026-12-02T18:20:00Z", "o/r", `"42"`, "", "systemd-run died")},
			"last pass failed 2026-12-02 18:20: systemd-run died"},
		{"newer family record hides (recovery)",
			[]string{
				drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died"),
				statsLine("2026-12-03T10:25:00Z", "o/r", `"42"`, "pass", "stub/model", "pr", 5, 5, 5),
			},
			""},
		{"older family record still shows",
			[]string{
				statsLine("2026-12-03T10:10:00Z", "o/r", `"42"`, "pass", "stub/model", "pr", 5, 5, 5),
				drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died"),
			},
			"last pass failed 10:20: systemd-run died"},
		{"tie shows",
			[]string{
				drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died"),
				statsLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "review", "stub/model", "reviewed", 5, 5, 5),
			},
			"last pass failed 10:20: systemd-run died"},
		{"reason truncated at 120",
			[]string{drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", long)},
			"last pass failed 10:20: " + long[:120] + "…"},
		{"CJK reason truncated at 120 runes",
			[]string{drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", cjk)},
			"last pass failed 10:20: " + string([]rune(cjk)[:120]) + "…"},
		{"unparseable sentinel time hides",
			[]string{drainSentinelLine("not-a-stamp", "o/r", `"42"`, "", "systemd-run died")},
			""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := drainStatusEnv(t, c.lines...)
			got := drainFailSeg(e, now)
			if !utf8.ValidString(got) {
				t.Fatalf("drainFailSeg = %q, not valid UTF-8", got)
			}
			if got != c.want {
				t.Fatalf("\n got %q\nwant %q", got, c.want)
			}
		})
	}

	t.Run("no CostFile fails open", func(t *testing.T) {
		if got := drainFailSeg(&Env{Slug: "tester"}, now); got != "" {
			t.Fatalf("drainFailSeg = %q, want empty", got)
		}
	})
	t.Run("foreign kind is not recovery", func(t *testing.T) {
		// A kind outside the family vocabulary is noise on both sides:
		// it never reads as a sentinel, and a newer foreign line does
		// not count as a recovery record for the wedge gate.
		e := drainStatusEnv(t,
			drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died"),
			statsLine("2026-12-03T10:25:00Z", "o/r", `"42"`, "other", "stub/model", "whatever", 5, 5, 5))
		want := "last pass failed 10:20: systemd-run died"
		if got := drainFailSeg(e, now); got != want {
			t.Fatalf("\n got %q\nwant %q", got, want)
		}
	})
}

// The status HUD's pass line carries the segment between the timer and
// the last-pass lines.
func TestPassProgressLineDrainSeg(t *testing.T) {
	oldNow := statusNow
	t.Cleanup(func() { statusNow = oldNow })
	statusNow = func() time.Time { return time.Date(2026, 12, 3, 10, 23, 50, 0, time.UTC) }

	e := drainStatusEnv(t, drainSentinelLine("2026-12-03T10:20:00Z", "o/r", `"42"`, "", "systemd-run died"))
	writeLogFile(t, e.LogDir, "issue-41-20261203-100000.log", time.Time{})

	// The sentinel has no session-log line, so passStateSeg keeps today's
	// "last pass started" reading and the failure rides ahead of it.
	want := "queue: no next pass (timer inactive); last pass failed 10:20: systemd-run died; last pass started 10:00"
	if got := passProgressLine(e, "inactive", instanceServiceName(e)); got != want {
		t.Fatalf("\n got %q\nwant %q", got, want)
	}
}

// The grouped view counts wedge sentinels on the foot without ever
// letting them accrue as sessions; the --issue view never matches one.
func TestStatsDrainSentinelFootAndIssueView(t *testing.T) {
	e := statsEnv(t)
	sent := drainSentinelLine("2026-12-14T09:30:00Z", "mlhamel/factory", `"42"`, "", "systemd-run died")
	statsWriteRoot(t, e,
		statsLine("2026-12-14T08:00:00Z", "mlhamel/factory", `"42"`, "pass", "stub/model", "pr", 5, 5, 5),
		sent)

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	pinned, _ := time.Parse(time.RFC3339, "2026-12-14T09:30:00Z")
	want := fmt.Sprintf("drain failures: 1 · newest %s — systemd-run died",
		pinned.Local().Format("2006-01-02 15:04"))
	if !strings.Contains(out, want) {
		t.Fatalf("foot missing the wedge note:\n%s\nwant fragment:\n%q", out, want)
	}
	if strings.Contains(out, "drain failures: 2") {
		t.Fatalf("the session row must not re-count as a wedge:\n%s", out)
	}

	// The issue view shows the session and never the sentinel.
	issueOut, err := Stats(e, []string{"--issue", "42"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(issueOut, "drain failures") {
		t.Fatalf("--issue view must not match sentinels:\n%s", issueOut)
	}
	if strings.Contains(issueOut, "systemd-run died") && !strings.Contains(out, "#42") {
		t.Fatalf("issue view lost its session:\n%s", issueOut)
	}
}

// A wedge-only log keeps groups empty — the sentinel note rides the
// no-window message, the only path that render reaches.
func TestStatsDrainWedgeOnlyLog(t *testing.T) {
	e := statsEnv(t)
	statsWriteRoot(t, e, drainSentinelLine("2026-12-14T09:30:00Z", "mlhamel/factory", `"42"`, "", "systemd-run died"))

	out, err := Stats(e, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	pinned, _ := time.Parse(time.RFC3339, "2026-12-14T09:30:00Z")
	want := fmt.Sprintf("drain failures: 1 · newest %s — systemd-run died",
		pinned.Local().Format("2006-01-02 15:04"))
	if !strings.Contains(out, want) {
		t.Fatalf("wedge-only log must carry the sentinel note:\n%s\nwant fragment:\n%q", out, want)
	}
	if strings.Contains(out, "tokens known") {
		t.Fatalf("a wedge is not a session:\n%s", out)
	}
}

func TestStatsDrainSentinelJSON(t *testing.T) {
	t.Run("sentinel counted", func(t *testing.T) {
		e := statsEnv(t)
		statsWriteRoot(t, e, drainSentinelLine("2026-12-14T09:30:00Z", "mlhamel/factory", `"42"`, "", "systemd-run died"))

		jsonOut, err := Stats(e, []string{"--json"}, false)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			DrainFails int `json:"drain_failures"`
			LastDrain  *struct {
				Time   string `json:"time"`
				Reason string `json:"reason"`
			} `json:"last_drain"`
			Groups []json.RawMessage `json:"groups"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
			t.Fatalf("--json broke as a document: %v\n%s", err, jsonOut)
		}
		if doc.DrainFails != 1 {
			t.Fatalf("drain_failures = %d, want 1:\n%s", doc.DrainFails, jsonOut)
		}
		if doc.LastDrain == nil {
			t.Fatalf("last_drain missing:\n%s", jsonOut)
		}
		pinned, _ := time.Parse(time.RFC3339, "2026-12-14T09:30:00Z")
		if doc.LastDrain.Time != pinned.Local().Format(time.RFC3339) || doc.LastDrain.Reason != "systemd-run died" {
			t.Fatalf("last_drain = %+v, want the pinned stamp with its reason", doc.LastDrain)
		}
		if len(doc.Groups) != 0 {
			t.Fatalf("sentinels must not accrue as sessions: %s", doc.Groups)
		}
	})

	t.Run("no sentinel reads null", func(t *testing.T) {
		e := statsEnv(t)
		statsWriteRoot(t, e,
			statsLine("2026-12-14T08:00:00Z", "mlhamel/factory", `"42"`, "pass", "stub/model", "pr", 5, 5, 5))

		jsonOut, err := Stats(e, []string{"--json"}, false)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			DrainFails int `json:"drain_failures"`
			LastDrain  any `json:"last_drain"`
		}
		if err := json.Unmarshal([]byte(jsonOut), &doc); err != nil {
			t.Fatalf("--json broke as a document: %v\n%s", err, jsonOut)
		}
		if doc.DrainFails != 0 || doc.LastDrain != nil {
			t.Fatalf("drain_failures/last_drain = %d/%v, want 0/null:\n%s", doc.DrainFails, doc.LastDrain, jsonOut)
		}
	})
}
