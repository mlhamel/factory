package queue

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestElapsedText(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{50 * time.Microsecond, "<1ms"},
		{5 * time.Millisecond, "5.0ms"},
		{12 * time.Millisecond, "12ms"},
		{1500 * time.Millisecond, "1.5s"},
	}
	for _, tc := range cases {
		if got := elapsedText(tc.d); got != tc.want {
			t.Errorf("elapsedText(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// TestVtraceNilSafe: the assertion is silence — every call on the
// nil tracer must simply not panic.
func TestVtraceNilSafe(t *testing.T) {
	var tracer *vtrace
	tracer.done("units", time.Now())
	tracer.ghLog([]string{"issue", "list"}, time.Now(), nil)
	tracer.disk("stat /tmp/x")
	tracer.summary()
}

func TestStartTraceGates(t *testing.T) {
	e := &Env{Verbose: true}
	if e.startTrace("status") != nil {
		t.Fatal("a nil TraceOut must disable the tracer")
	}
	e = &Env{TraceOut: &bytes.Buffer{}}
	if e.startTrace("status") != nil {
		t.Fatal("Verbose=false must disable the tracer")
	}
	buf := &bytes.Buffer{}
	e = &Env{Verbose: true, TraceOut: buf}
	tracer := e.startTrace("status")
	if tracer == nil || e.trace != tracer {
		t.Fatal("Verbose plus a TraceOut must arm the tracer on the env")
	}
	if buf.String() != "queue: status: verbose\n" {
		t.Fatalf("start trace line mismatch: %q", buf.String())
	}
	// A fresh quiet run on a reused Env must drop the stale tracer,
	// or later call sites would still write through the old writer.
	e.Verbose = false
	if e.startTrace("list") != nil || e.trace != nil {
		t.Fatal("a quiet call must reset the stale tracer")
	}
}

// assertTraceShape checks the tracer's vocabulary: one prefix for all
// lines, the verbose opener, at least the named steps, and the
// closing summary.
func assertTraceShape(t *testing.T, raw, verb string, steps ...string) {
	t.Helper()
	prefix := "queue: " + verb + ": "
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) < 3 {
		t.Fatalf("trace too short:\n%s", raw)
	}
	for _, line := range lines {
		if !strings.HasPrefix(line, prefix) {
			t.Fatalf("every trace line must carry the %q prefix:\n%s", prefix, raw)
		}
	}
	if lines[0] != prefix+"verbose" {
		t.Fatalf("first trace line: %q", lines[0])
	}
	for _, step := range steps {
		if !strings.Contains(raw, prefix+step+" done in ") {
			t.Fatalf("trace missing %q step:\n%s", step, raw)
		}
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, "steps · ") &&
		!strings.Contains(last, "gh calls · ") && !strings.Contains(last, "total") {
		t.Fatalf("summary line mismatch: %q", last)
	}
}

func TestStatusTraceStableStdout(t *testing.T) {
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
	writeStubData(t, data, "numbers-agent-working", "77\n")
	writeStubData(t, data, "body-77", "- [x] one\n- [x] two\n- [x] three\n- [ ] four\n- [ ] five\n")
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")

	unitDir := filepath.Join(t.TempDir(), "units")
	logDir := t.TempDir()
	newEnv := func() *Env {
		e := &Env{
			Repo:     "mlhamel/factory",
			Slug:     "mlhamel--factory",
			LogDir:   logDir,
			TokenBin: tokenPath,
			UnitDir:  unitDir,
			Labels:   defaultLabels,
		}
		touchTimerFile(t, unitDir, instanceTimerName(e))
		return e
	}

	// The legacy --verbose stdout detail (PR #258) precedes the trace
	// and must survive it unchanged: stdout under the trace run has to
	// match a plain `--verbose` run byte for byte, while stderr gains
	// the live lines.
	legacy := newEnv()
	legacy.Verbose = true
	loudLegacy, code := Status(legacy)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}

	trace := &bytes.Buffer{}
	e := newEnv()
	e.Verbose = true
	e.TraceOut = trace
	loud, code := Status(e)
	if code != 0 {
		t.Fatalf("exit code: want 0, got %d", code)
	}
	if loud != loudLegacy {
		t.Fatalf("stdout must stay identical with the trace on:\nlegacy: %q\nloud:   %q", loudLegacy, loud)
	}

	raw := trace.String()
	assertTraceShape(t, raw, "status", "units", "fetched", "counts", "tasks", "prs", "detail")
	if !strings.Contains(raw, "gh issue list") {
		t.Fatalf("trace missing gh invocations:\n%s", raw)
	}
	if !strings.Contains(raw, " — ok in ") {
		t.Fatalf("trace missing ok gh outcomes:\n%s", raw)
	}
	if strings.Contains(raw, " — error in ") {
		t.Fatalf("no gh call should error in this fixture:\n%s", raw)
	}
	if !strings.Contains(raw, "disk read ") {
		t.Fatalf("trace missing disk reads:\n%s", raw)
	}
}

func TestStatusTraceNotInstalled(t *testing.T) {
	bin := stubPath(t)
	tokenPath := stubToken(t, bin)
	stubToken(t, bin)
	trace := &bytes.Buffer{}
	e := &Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		LogDir:   t.TempDir(),
		TokenBin: tokenPath,
		UnitDir:  filepath.Join(t.TempDir(), "units"),
		Labels:   defaultLabels,
	}
	e.Verbose = true
	e.TraceOut = trace
	out, code := Status(e)
	if code != 0 || out != notInstalledLine+"\n" {
		t.Fatalf("not-installed run: out %q, code %d", out, code)
	}
	assertTraceShape(t, trace.String(), "status", "units")
	if !strings.Contains(trace.String(), "· 0 gh calls ·") {
		t.Fatalf("the early not-installed return must skip gh:\n%s", trace.String())
	}
}

func TestListTraceStableStdout(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)
	logDir := t.TempDir()
	writeStubData(t, data, "rows-agent-working", "#41 ship the thing\n")
	writeStubData(t, data, "body-41", "- [x] plan it\n- [ ] ship it\n")
	writeLogFile(t, logDir, "issue-41-20261130-101500.log", time.Date(2026, 11, 30, 10, 20, 3, 0, time.UTC))
	t.Setenv("GH_STUB_LOG", t.TempDir()+"/invocations.log")

	base := func() *Env {
		return &Env{
			Repo:     "mlhamel/factory",
			Slug:     "mlhamel--factory",
			LogDir:   logDir,
			TokenBin: tokenPath,
			Labels:   defaultLabels,
		}
	}

	// The legacy --verbose stdout detail (PR #258) precedes the trace
	// and must survive it unchanged: both runs share LogDir so the
	// printed log paths stay byte-identical.
	legacy := base()
	legacy.Verbose = true
	loudLegacy, err := List(legacy)
	if err != nil {
		t.Fatal(err)
	}

	trace := &bytes.Buffer{}
	e := base()
	e.Verbose = true
	e.TraceOut = trace
	loud, err := List(e)
	if err != nil {
		t.Fatal(err)
	}
	if loud != loudLegacy {
		t.Fatalf("stdout must stay identical with the trace on:\nlegacy: %q\nloud:   %q", loudLegacy, loud)
	}

	raw := trace.String()
	assertTraceShape(t, raw, "list", "prereqs", "repo", "working", "done", "human")
	if !strings.Contains(raw, "1 session logs in") {
		t.Fatalf("trace missing the one-shot log index read:\n%s", raw)
	}
	if !strings.Contains(raw, "gh ") {
		t.Fatalf("trace missing gh invocations:\n%s", raw)
	}
}

// Hermetic PATH: the test asserts List fails on unsatisfied prereqs, so
// on a host where both CLIs resolve (a CI runner keeps opencode plus a
// fresh gh on PATH — sometimes via ~/.local/bin leaking in from other
// tests) List succeeds and the assertion inverts. Pin PATH to an empty
// temp dir, same idiom as TestReadyArgErrorsBeforePrereqs.
func TestListTracePrereqFailureStillSummarizes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	trace := &bytes.Buffer{}
	e := &Env{
		Repo:   "mlhamel/factory",
		LogDir: t.TempDir(),
	}
	e.Verbose = true
	e.TraceOut = trace
	_, err := List(e)
	if err == nil {
		t.Fatal("a prereq-less env must fail list")
	}
	assertTraceShape(t, trace.String(), "list", "prereqs")
}
