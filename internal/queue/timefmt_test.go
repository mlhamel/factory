package queue

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsoToDisplay(t *testing.T) {
	cases := []struct{ in, want string }{
		{"2026-11-30T14:30:00Z", "2026-11-30 14:30"},
		{"2026-11-30T21:30:00+03:00", "2026-11-30 18:30"},
		{"2026-11-30T14:30:45.123Z", "2026-11-30 14:30"},
		{"2026-11-30 14:30:00", "2026-11-30 14:30"},
		{"2026-11-30T14:30Z", "2026-11-30 14:30"},
		{"garbage", "unknown"},
		{"", "unknown"},
	}
	for _, tc := range cases {
		if got := isoToDisplay(tc.in); got != tc.want {
			t.Errorf("isoToDisplay(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestStampToDisplay(t *testing.T) {
	cases := []struct{ in, want string }{
		{"20261130-143000", "2026-11-30 14:30"},
		{"20260214-091505", "2026-02-14 09:15"},
		{"not-a-stamp", "unknown"},
		{"", "unknown"},
	}
	for _, tc := range cases {
		if got := stampToDisplay(tc.in); got != tc.want {
			t.Errorf("stampToDisplay(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func splitRow(line string) (string, string) {
	if i := strings.IndexByte(line, ' '); i >= 0 {
		return strings.TrimPrefix(line[:i], "#"), line[i+1:]
	}
	return strings.TrimPrefix(line, "#"), line
}

func TestSplitRow(t *testing.T) {
	cases := []struct{ in, n, title string }{
		{"#41 ship the thing", "41", "ship the thing"},
		{"#41", "41", "#41"},
		{"#41 ", "41", ""},
	}
	for _, tc := range cases {
		n, title := splitRow(tc.in)
		if n != tc.n || title != tc.title {
			t.Errorf("splitRow(%q) = (%q, %q), want (%q, %q)", tc.in, n, title, tc.n, tc.title)
		}
	}
}

func TestVersionBefore(t *testing.T) {
	if !versionBefore("2.102.9", ghArtifactMin) {
		t.Error("2.102.9 must be too old")
	}
	if versionBefore("2.103.0", ghArtifactMin) {
		t.Error("2.103.0 must pass")
	}
	if versionBefore("2.104.1", ghArtifactMin) {
		t.Error("2.104.1 must pass")
	}
	if !versionBefore("", ghArtifactMin) {
		t.Error("unknown version must be treated as too old")
	}
}

func TestPickNewestLogPrefersSessionOverReceipt(t *testing.T) {
	logDir := t.TempDir()
	session := filepath.Join(logDir, "issue-7-20261210-100000.log")
	receipt := filepath.Join(logDir, "issue-7-20261210-121500-resume.log")
	for _, p := range []string{session, receipt} {
		if err := os.WriteFile(p, []byte("log\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := pickNewestLog([]string{receipt, session}); got != session {
		t.Fatalf("session log must win over the receipt:\nwant: %q\ngot:  %q", session, got)
	}
}

func TestPickNewestLogFallsBackToReceipt(t *testing.T) {
	logDir := t.TempDir()
	receipt := filepath.Join(logDir, "issue-7-20261210-121500-resume.log")
	if err := os.WriteFile(receipt, []byte("log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := pickNewestLog([]string{receipt}); got != receipt {
		t.Fatalf("receipt-only dir has no session log to prefer:\nwant: %q\ngot:  %q", receipt, got)
	}
	if got := pickNewestLog([]string{missingLogPath(t)}); got != "" {
		t.Fatalf("unstatable candidates must fall out:\nwant: \"\"\ngot:  %q", got)
	}
}

func missingLogPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "issue-7-20261210-100000.log")
}
