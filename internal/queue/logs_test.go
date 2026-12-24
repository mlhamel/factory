package queue

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLogsExactForIssue(t *testing.T) {
	logDir := t.TempDir()
	path := writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Time{})
	line, file, raw, err := Logs(&Env{LogDir: logDir}, []string{"41"})
	if err != nil {
		t.Fatal(err)
	}
	if raw != "" {
		t.Fatalf("raw: want empty (no --raw), got %q", raw)
	}
	if file != path {
		t.Fatalf("file: want %q, got %q", path, file)
	}
	want := "queue: tailing " + path + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsNewestByStampTieKeepsFirst(t *testing.T) {
	logDir := t.TempDir()
	writeLogFile(t, logDir, "issue-40-20261129-090000.log", time.Now())
	writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	writeLogFile(t, logDir, "issue-42-20261130-101500.log", time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC))
	line, file, _, err := Logs(&Env{LogDir: logDir}, []string{"--session"})
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(logDir, "issue-41-20261130-101500.log")
	if file != wantPath {
		t.Fatalf("file: want %q, got %q", wantPath, file)
	}
	want := "queue: tailing " + wantPath + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("output mismatch:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsTailingHeaderEstimate(t *testing.T) {
	logDir := t.TempDir()
	now := time.Now()
	path := writeLogFile(t, logDir, "issue-41-20261208-100000.log", now.Add(-time.Minute))
	// 3 of 10 done plus a started implementing step, stamped two
	// minutes ago (event time doubles as the stamp): half-credit for
	// the fresh start → ~40% inside a ±10.4 quiet window → ~30–50%,
	// confidence 0.79 → high, and no comparable history behind the
	// ETA read — the window says so instead of inventing numbers.
	appendTodowriteAt(t, path, now.Add(-2*time.Minute), plan(3, 2, "implement", 10))
	e := &Env{LogDir: logDir}

	line, _, _, err := Logs(e, []string{"41"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: tailing " + path + " · ~30–50% · ETA — (no comparable history) · confidence high · 3/10 — implement · updated 2m ago (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("decorated header:\nwant: %q\ngot:  %q", want, line)
	}

	line, _, raw, err := Logs(e, []string{"41", "--raw"})
	if err != nil {
		t.Fatal(err)
	}
	if raw == "" {
		t.Fatal("--raw must set the raw flag")
	}
	want = "queue: tailing " + path + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("--raw keeps the plain header:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsTailingHeaderWithoutEstimate(t *testing.T) {
	logDir := t.TempDir()
	now := time.Now()
	path := writeLogFile(t, logDir, "issue-41-20261208-100000.log", now.Add(-30*time.Minute))
	// No tracker events and an mtime thirty minutes stale: whatever the
	// session once logged, the quiet window keeps the header plain.

	line, _, _, err := Logs(&Env{LogDir: logDir}, []string{"41"})
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: tailing " + path + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("quiet log keeps the plain header:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsDrainFollow(t *testing.T) {
	logDir := t.TempDir()
	drain := filepath.Join(logDir, "drain.log")
	if err := os.WriteFile(drain, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Env{LogDir: logDir, DrainFile: drain}

	line, file, raw, err := Logs(e, nil)
	if err != nil {
		t.Fatal(err)
	}
	if file != drain || raw != "" {
		t.Fatalf("file: want %q, got %q; raw: want %q, got %q", drain, file, "", raw)
	}
	want := "queue: tailing " + drain + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("plain header:\nwant: %q\ngot:  %q", want, line)
	}

	line, _, _, err = Logs(e, []string{"--raw"})
	if err != nil {
		t.Fatal(err)
	}
	if line != want {
		t.Fatalf("--raw keeps the plain header:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsDrainMissing(t *testing.T) {
	empty := t.TempDir()
	drain := filepath.Join(empty, "drain.log")
	_, _, _, err := Logs(&Env{LogDir: empty, DrainFile: drain}, nil)
	if err == nil || err.Error() != "no drain log yet at "+drain+" (use 'logs --session' for session logs)" {
		t.Fatalf("want the missing-drain die, got err %v", err)
	}
}

func TestLogsSessionReflex(t *testing.T) {
	logDir := t.TempDir()
	writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Now())
	e := &Env{LogDir: logDir, DrainFile: filepath.Join(logDir, "drain.log")}
	line, file, _, err := Logs(e, []string{"--session"})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(logDir, "issue-41-20261130-101500.log")
	if file != path {
		t.Fatalf("file: want %q, got %q", path, file)
	}
	want := "queue: tailing " + path + " (Ctrl-C to stop)\n"
	if line != want {
		t.Fatalf("header:\nwant: %q\ngot:  %q", want, line)
	}
}

func TestLogsSessionWithIssueDies(t *testing.T) {
	for _, arg := range []string{"41", "abc"} {
		line, file, raw, err := Logs(&Env{LogDir: t.TempDir()}, []string{"--session", arg})
		if line != "" || file != "" || raw != "" || err == nil {
			t.Fatalf("%q: want die, got (%q, %q, %q, %v)", arg, line, file, raw, err)
		}
		want := "--session and an issue number are mutually exclusive\nusage: factory logs [--session] [issue-number] [--raw]"
		if err.Error() != want {
			t.Fatalf("%q: error:\nwant: %q\ngot:  %q", arg, want, err.Error())
		}
	}
}

func TestLogsNonNumericDies(t *testing.T) {
	for _, arg := range []string{"12a", "-1"} {
		line, file, raw, err := Logs(&Env{LogDir: t.TempDir()}, []string{arg})
		if line != "" || file != "" || raw != "" || err == nil {
			t.Fatalf("%q: want die, got (%q, %q, %q, %v)", arg, line, file, raw, err)
		}
		want := fmt.Sprintf("issue number must be numeric (got %s)\nusage: factory logs [--session] [issue-number] [--raw]", arg)
		if err.Error() != want {
			t.Fatalf("%q: error:\nwant: %q\ngot:  %q", arg, want, err.Error())
		}
	}
}

func TestLogsMissingDie(t *testing.T) {
	empty := t.TempDir()
	_, _, _, err := Logs(&Env{LogDir: empty}, []string{"41"})
	if err == nil || err.Error() != "no log file for issue #41" {
		t.Fatalf("per-issue: want die, got err %v", err)
	}
	_, _, _, err = Logs(&Env{LogDir: empty}, []string{"--session"})
	if err == nil || err.Error() != "no session logs yet in "+empty {
		t.Fatalf("overall: want die, got err %v", err)
	}
}

func TestFollowOutStreamsFile(t *testing.T) {
	bin := stubPath(t)
	stubTail(t, bin)
	f := filepath.Join(t.TempDir(), "session.log")
	if err := os.WriteFile(f, []byte("hello\nworld\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, f, false); code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if out.String() != "hello\nworld\n" {
		t.Fatalf("stdout:\nwant: %q\ngot:  %q", "hello\nworld\n", out.String())
	}
	if errOut.String() != "" {
		t.Fatalf("stderr: want empty, got %q", errOut.String())
	}
}

func TestFollowOutExitCodePassthrough(t *testing.T) {
	bin := stubPath(t)
	stubTailExit(t, bin, "3")
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, filepath.Join(t.TempDir(), "any.log"), false); code != 3 {
		t.Fatalf("exit code: want 3, got %d", code)
	}
}

func TestFollowOutReportsSignal(t *testing.T) {
	bin := stubPath(t)
	stubTailSignal(t, bin)
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, filepath.Join(t.TempDir(), "any.log"), false); code != 143 {
		t.Fatalf("exit code: want 143 (128+SIGTERM), got %d", code)
	}
}

func TestFollowOutParentSurvivesSignal(t *testing.T) {
	bin := stubPath(t)
	flag := filepath.Join(t.TempDir(), "ready")
	stubTailSleep(t, bin, flag)
	f := filepath.Join(t.TempDir(), "session.log")
	if err := os.WriteFile(f, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		var out, errOut bytes.Buffer
		done <- FollowOut(&out, &errOut, f, false)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(flag); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tail stub never signalled readiness")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 128+int(syscall.SIGTERM) {
			t.Fatalf("exit code: want %d, got %d", 128+int(syscall.SIGTERM), code)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("FollowOut never returned — the parent did not survive the signal")
	}
}

func TestFollowOutMissingTail(t *testing.T) {
	stubPath(t)
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, filepath.Join(t.TempDir(), "any.log"), false); code != 127 {
		t.Fatalf("exit code: want 127 (tail not found), got %d", code)
	}
}

func TestFollowOutRendersJSON(t *testing.T) {
	bin := stubPath(t)
	stubTail(t, bin)
	f := filepath.Join(t.TempDir(), "issue-5-20261208-100000.log")
	content := `{"type":"tool_use","timestamp":1765224900000,"part":{"type":"tool_use","tool":"bash","state":{"status":"error","input":{"command":"make test"},"output":"FAIL a.go:12"}}}` + "\n" +
		"raw text line passes through\n" +
		`{"type":"tool_use","timestamp":1765224900001,"part":{"tool":"bash` + "\n" +
		`{"type":"text","timestamp":1765224900002,"part":{"type":"text","text":"hi"},"extra":{"unknown":true}}` + "\n" +
		`{"body":"ok 12 - passed"}` + "\n"
	if err := os.WriteFile(f, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, f, false); code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if errOut.String() != "" {
		t.Fatalf("stderr: want empty, got %q", errOut.String())
	}
	stamp1 := time.UnixMilli(1765224900000).Format("15:04:05")
	stamp2 := time.UnixMilli(1765224900002).Format("15:04:05")
	want := stamp1 + " ERROR bash command=make test err=FAIL a.go:12\n" +
		"raw text line passes through\n" +
		`{"type":"tool_use","timestamp":1765224900001,"part":{"tool":"bash` + "\n" +
		stamp2 + " INFO hi\n" +
		`{"body":"ok 12 - passed"}` + "\n"
	if got := out.String(); got != want {
		t.Fatalf("rendered stdout:\nwant: %q\ngot:  %q", want, got)
	}
	if strings.Contains(want, "\x1b[") {
		t.Fatal("piped render must not contain ANSI")
	}
}

func TestFollowOutRawSkipsRender(t *testing.T) {
	bin := stubPath(t)
	stubTail(t, bin)
	f := filepath.Join(t.TempDir(), "issue-5-20261208-100100.log")
	line := `{"type":"text","timestamp":1765224900000,"part":{"type":"text","text":"hi"}}` + "\n"
	if err := os.WriteFile(f, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	if code := FollowOut(&out, &errOut, f, true); code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if got := out.String(); got != line {
		t.Fatalf("--raw stdout:\nwant: %q\ngot:  %q", line, got)
	}
}

func TestLogsRawFlag(t *testing.T) {
	logDir := t.TempDir()
	path := writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Time{})
	_, file, raw, err := Logs(&Env{LogDir: logDir}, []string{"41", "--raw"})
	if err != nil {
		t.Fatal(err)
	}
	if raw != "--raw" {
		t.Fatalf("raw: want %q, got %q", "--raw", raw)
	}
	if file != path {
		t.Fatalf("file: want %q, got %q", path, file)
	}
}

func TestLogsIssuePrefersSessionOverReceipt(t *testing.T) {
	logDir := t.TempDir()
	session := writeLogFile(t, logDir, "issue-41-20261210-100000.log", time.Time{})
	writeLogFile(t, logDir, "issue-41-20261210-121500-resume.log", time.Time{})
	_, file, _, err := Logs(&Env{LogDir: logDir}, []string{"41"})
	if err != nil {
		t.Fatal(err)
	}
	if file != session {
		t.Fatalf("file: want the session log %q, got %q", session, file)
	}
}

func TestLogsIssueFallsBackToReceiptWhenNoSessionLog(t *testing.T) {
	logDir := t.TempDir()
	receipt := writeLogFile(t, logDir, "issue-41-20261210-121500-resume.log", time.Time{})
	_, file, _, err := Logs(&Env{LogDir: logDir}, []string{"41"})
	if err != nil {
		t.Fatal(err)
	}
	if file != receipt {
		t.Fatalf("file: want the receipt fallback %q, got %q", receipt, file)
	}
}

// TestTailingHeaderCarriesBreakerHold pins the tail header's hold
// splice (issue #1088 AC2): the header says the hold ahead of any
// progress segment, an unestimated session still carries it alone, a
// closed breaker renders the plain header, and a raw tail stays raw.
func TestTailingHeaderCarriesBreakerHold(t *testing.T) {
	now := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	logDir := t.TempDir()
	file := writeLogFile(t, logDir, "issue-42-20261211-040000.log", now.Add(-2*time.Minute))
	e := &Env{LogDir: logDir, BreakerStateFile: filepath.Join(logDir, "breaker.json")}

	base := fmt.Sprintf(tailingLineFormat, file)
	if got := tailingHeader(e, file, "", now); got != base {
		t.Fatalf("disabled breaker: got %q, want %q", got, base)
	}
	if got := tailingHeader(e, file, "--raw", now); got != base {
		t.Fatalf("raw tail: got %q, want %q", got, base)
	}
	seed := func(rec breakerRecord) {
		t.Helper()
		if err := writeBreaker(e, rec); err != nil {
			t.Fatal(err)
		}
	}
	seed(breakerRecord{State: breakerStateClosed, Reason: "probe green"})
	if got := tailingHeader(e, file, "", now); got != base {
		t.Fatalf("closed breaker: got %q, want %q", got, base)
	}
	hold := "infra breaker OPEN — substrate down"
	seed(breakerRecord{
		State:     breakerStateOpen,
		Reason:    "substrate down",
		Since:     now.Add(-5 * time.Minute).UTC().Format(time.RFC3339),
		NextProbe: now.Add(30 * time.Minute).UTC().Format(time.RFC3339),
	})
	// An unestimated session (no tracker milestones in the log yet)
	// carries the hold alone — the tail must not wait for progress.
	want := strings.Replace(base, " (Ctrl-C to stop)", " · "+hold+" (Ctrl-C to stop)", 1)
	if got := tailingHeader(e, file, "", now); got != want {
		t.Fatalf("unestimated: got %q, want %q", got, want)
	}
	// With a live estimate the hold rides ahead of it.
	appendTodowriteAt(t, file, now.Add(-2*time.Minute), plan(4, 1, "implement", 10))
	est, at, ok := readEstimate(file, now)
	if !ok {
		t.Fatal("todowrite produced no estimate")
	}
	want = strings.Replace(base, " (Ctrl-C to stop)",
		" · "+hold+" · "+estimateCalibratedTailSegment(est, at, now)+" (Ctrl-C to stop)", 1)
	if got := tailingHeader(e, file, "", now); got != want {
		t.Fatalf("estimated: got %q, want %q", got, want)
	}
	if !strings.HasSuffix(want, " (Ctrl-C to stop)\n") {
		t.Fatal("want must stay an instance of the tailing line format")
	}
}
