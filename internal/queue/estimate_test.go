package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeEstimate(t *testing.T, logFile string, est stepEstimate) {
	t.Helper()
	raw, err := json.Marshal(est)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(estimateFile(logFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEstimateFilePairsWithSessionLog(t *testing.T) {
	logFile := filepath.Join("logs", "issue-9-20261208-120000.log")
	want := filepath.Join("logs", "issue-9-20261208-120000.estimate.json")
	if got := estimateFile(logFile); got != want {
		t.Errorf("estimateFile = %q, want %q", got, want)
	}
}

func TestEstimatePathForInjectsPromptPath(t *testing.T) {
	want := filepath.Join("qlogs", "issue-7-20260102-031204.estimate.json")
	if got := estimatePathFor(&Env{LogDir: "qlogs"}, "7", "20260102-031204"); got != want {
		t.Errorf("with LogDir: got %q, want %q", got, want)
	}
	want = "issue-7-20260102-031204.estimate.json"
	if got := estimatePathFor(&Env{}, "7", "20260102-031204"); got != want {
		t.Errorf("without LogDir: got %q, want %q", got, want)
	}
}

func TestLoadEstimateValidatesSchema(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "issue-5-20261208-120000.estimate.json")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"percent":40,"step":"2/5 — implement","updated_at":"2026-12-08T12:00:00Z"}`)
	est, ok := loadEstimate(path)
	if !ok || est.Percent != 40 || est.Step != "2/5 — implement" {
		t.Fatalf("valid schema: ok=%v est=%+v", ok, est)
	}
	for _, bad := range []string{
		`{not json`,
		`{"percent":101}`,
		`{"percent":-1}`,
		`{"percent":40.5}`,
	} {
		write(bad)
		if _, ok := loadEstimate(path); ok {
			t.Errorf("%s must not load", bad)
		}
	}
	write(`{"percent":0}`)
	if _, ok := loadEstimate(path); !ok {
		t.Error("percent 0 edge must load")
	}
	write(`{"percent":100}`)
	if _, ok := loadEstimate(path); !ok {
		t.Error("percent 100 edge must load")
	}
	if _, ok := loadEstimate(filepath.Join(dir, "absent.json")); ok {
		t.Error("missing file must not load")
	}
}

func TestReadEstimateLivenessAndPairing(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	logFile := writeLogFile(t, dir, "issue-5-20261208-115800.log", now.Add(-2*time.Minute))
	writeEstimate(t, logFile, stepEstimate{
		Percent:   40,
		Step:      "2/5 — implement",
		UpdatedAt: now.Add(-3 * time.Minute).Format(time.RFC3339),
	})
	got, at, ok := readEstimate(logFile, now)
	if !ok || got.Percent != 40 || got.Step != "2/5 — implement" {
		t.Fatalf("live estimate: ok=%v est=%+v", ok, got)
	}
	wantAt := now.Add(-3 * time.Minute)
	if !at.Equal(wantAt) {
		t.Errorf("updated_at preferred over sidecar mtime: got %v, want %v", at, wantAt)
	}

	stale := writeLogFile(t, dir, "issue-6-20261208-110000.log", now.Add(-20*time.Minute))
	writeEstimate(t, stale, stepEstimate{Percent: 90})
	if _, _, ok := readEstimate(stale, now); ok {
		t.Error("log quiet past the window must not render an estimate")
	}

	edge := writeLogFile(t, dir, "issue-7-20261208-114500.log", now.Add(-estimateQuietWindow))
	writeEstimate(t, edge, stepEstimate{Percent: 10})
	if _, _, ok := readEstimate(edge, now); !ok {
		t.Error("log at exactly the window edge is still live")
	}

	quiet := writeLogFile(t, dir, "issue-8-20261208-115500.log", now.Add(-time.Minute))
	if _, _, ok := readEstimate(quiet, now); ok {
		t.Error("missing sidecar must not render an estimate")
	}
	_, _, ok = readEstimate(filepath.Join(dir, "issue-4-20261208-120000.log"), now)
	if ok {
		t.Error("missing log must not render an estimate")
	}

	badStamp := writeLogFile(t, dir, "issue-9-20261208-115900.log", now.Add(-time.Minute))
	writeEstimate(t, badStamp, stepEstimate{Percent: 40, Step: "x", UpdatedAt: "nonsense"})
	unparsed := time.Date(2026, 12, 8, 11, 59, 30, 0, time.UTC)
	if err := os.Chtimes(estimateFile(badStamp), unparsed, unparsed); err != nil {
		t.Fatal(err)
	}
	if _, at, ok := readEstimate(badStamp, now); !ok || at.IsZero() {
		t.Errorf("unparseable updated_at falls back to sidecar mtime: ok=%v at=%v", ok, at)
	}
}

func TestEstimateTailSegmentContent(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	logFile := writeLogFile(t, dir, "issue-5-20261208-115800.log", now.Add(-time.Minute))

	writeEstimate(t, logFile, stepEstimate{
		Percent:   40,
		Step:      "2/5 — implement",
		UpdatedAt: now.Add(-5 * time.Minute).Format(time.RFC3339),
	})
	want := "~40% (estimate) · 2/5 — implement · updated 5m ago"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment: want %q, got %q", want, got)
	}

	writeEstimate(t, logFile, stepEstimate{
		Percent:   40,
		UpdatedAt: now.Add(-5 * time.Minute).Format(time.RFC3339),
	})
	want = "~40% (estimate) · updated 5m ago"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment without step: want %q, got %q", want, got)
	}

	writeEstimate(t, logFile, stepEstimate{Percent: 40})
	mtime := now.Add(-2 * time.Minute)
	if err := os.Chtimes(estimateFile(logFile), mtime, mtime); err != nil {
		t.Fatal(err)
	}
	want = "~40% (estimate) · updated 2m ago"
	if got := estimateTailSegment(logFile, now); got != want {
		t.Errorf("tail segment without age: want %q, got %q", want, got)
	}

	if err := os.Chtimes(logFile, now.Add(-30*time.Minute), now.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := estimateTailSegment(logFile, now); got != "" {
		t.Errorf("quiet log: want empty, got %q", got)
	}
}

func TestEstimateAgo(t *testing.T) {
	for _, tc := range []struct {
		d    time.Duration
		want string
	}{
		{0, "0m"},
		{-3 * time.Minute, "0m"},
		{90 * time.Second, "1m"},
		{45 * time.Minute, "45m"},
		{90 * time.Minute, "1h"},
		{25 * time.Hour, "25h"},
	} {
		if got := estimateAgo(tc.d); got != tc.want {
			t.Errorf("estimateAgo(%v) = %q, want %q", tc.d, got, tc.want)
		}
	}
}
