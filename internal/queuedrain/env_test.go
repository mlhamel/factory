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
