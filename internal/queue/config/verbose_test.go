package config

import (
	"bytes"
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
	tracer.Done("units", time.Now())
	tracer.ghLog([]string{"issue", "list"}, time.Now(), nil)
	tracer.Disk("stat /tmp/x")
	tracer.Summary()
}

func TestStartTraceGates(t *testing.T) {
	e := &Env{Verbose: true}
	if e.StartTrace("status") != nil {
		t.Fatal("a nil TraceOut must disable the tracer")
	}
	e = &Env{TraceOut: &bytes.Buffer{}}
	if e.StartTrace("status") != nil {
		t.Fatal("Verbose=false must disable the tracer")
	}
	buf := &bytes.Buffer{}
	e = &Env{Verbose: true, TraceOut: buf}
	tracer := e.StartTrace("status")
	if tracer == nil || e.trace != tracer {
		t.Fatal("Verbose plus a TraceOut must arm the tracer on the env")
	}
	if buf.String() != "queue: status: verbose\n" {
		t.Fatalf("start trace line mismatch: %q", buf.String())
	}
	// A fresh quiet run on a reused Env must drop the stale tracer,
	// or later call sites would still write through the old writer.
	e.Verbose = false
	if e.StartTrace("list") != nil || e.trace != nil {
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
