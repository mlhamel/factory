package queuedrain

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFromEnvReviewDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_DRAIN_LOG_DIR", "")
	t.Setenv("QUEUE_DRAIN_BOT_USER", "")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "")

	e := FromEnv()
	if e.BotUser != "mlhamel-openhands-agent[bot]" {
		t.Errorf("BotUser = %q, want default mlhamel-openhands-agent[bot]", e.BotUser)
	}
	wantLog := filepath.Join(home, ".local", "share", "factory", "queue-drain")
	if e.LogDir != wantLog {
		t.Errorf("LogDir = %q, want %q", e.LogDir, wantLog)
	}
	if e.ReviewStateFile != filepath.Join(wantLog, "review-state.json") {
		t.Errorf("ReviewStateFile = %q, want <LogDir>/review-state.json", e.ReviewStateFile)
	}
}

func TestFromEnvReviewOverrides(t *testing.T) {
	home := t.TempDir()
	logDir := filepath.Join(home, "logs")
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_DRAIN_LOG_DIR", logDir)
	t.Setenv("QUEUE_DRAIN_BOT_USER", "other-agent[bot]")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "")

	e := FromEnv()
	if e.BotUser != "other-agent[bot]" {
		t.Errorf("BotUser = %q, want other-agent[bot]", e.BotUser)
	}
	if e.ReviewStateFile != filepath.Join(logDir, "review-state.json") {
		t.Errorf("ReviewStateFile = %q, want <QUEUE_DRAIN_LOG_DIR>/review-state.json", e.ReviewStateFile)
	}
}

func TestFromEnvReviewStateFileExplicit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_DRAIN_LOG_DIR", "")
	t.Setenv("QUEUE_DRAIN_BOT_USER", "")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "~/qstate.json")

	e := FromEnv()
	if e.ReviewStateFile != filepath.Join(home, "qstate.json") {
		t.Errorf("ReviewStateFile = %q, want ~ expanded to %q", e.ReviewStateFile, filepath.Join(home, "qstate.json"))
	}
}

func TestFromEnvReviewStateFileNoHome(t *testing.T) {
	home, had := os.LookupEnv("HOME")
	t.Setenv("QUEUE_DRAIN_LOG_DIR", "")
	t.Setenv("QUEUE_DRAIN_BOT_USER", "")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "")
	if had {
		os.Unsetenv("HOME")
		defer t.Setenv("HOME", home)
	}
	e := FromEnv()
	want := filepath.Join(".local", "share", "factory", "queue-drain", "review-state.json")
	if e.ReviewStateFile != want {
		t.Errorf("ReviewStateFile = %q, want %q", e.ReviewStateFile, want)
	}
}

func TestFromEnvPathPrefixMirrorsShell(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".opencode", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "usr/bin")
	t.Setenv("QUEUE_DRAIN_LOG_DIR", "")
	t.Setenv("QUEUE_DRAIN_BOT_USER", "")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "")

	FromEnv()
	localBin := filepath.Join(home, ".local", "bin")
	opencodeBin := filepath.Join(home, ".opencode", "bin")
	want := opencodeBin + ":" + localBin + ":usr/bin"
	if os.Getenv("PATH") != want {
		t.Errorf("PATH = %q, want %q (mirrors queue-drain.sh: .local/bin then .opencode/bin prepended)", os.Getenv("PATH"), want)
	}
}

func TestFromEnvPathAbsentDirsLeavePath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "usr/bin")
	t.Setenv("QUEUE_DRAIN_LOG_DIR", "")
	t.Setenv("QUEUE_DRAIN_BOT_USER", "")
	t.Setenv("QUEUE_DRAIN_REVIEW_STATE_FILE", "")

	FromEnv()
	if os.Getenv("PATH") != "usr/bin" {
		t.Errorf("PATH = %q, want untouched usr/bin when the bin dirs are absent", os.Getenv("PATH"))
	}
}
