package queuedrain

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	serviceName = "opencode-queue-drain.service"
	timerName   = "opencode-queue-drain.timer"
)

const (
	notInstalledLine = "queue drainer: not installed — re-run: make queue-drain-install"
	notRunningLine   = "queue drainer: not running — re-run: make queue-drain-install"
	runningLine      = "queue drainer: running (a pass every 5 minutes)"
)

type Env struct {
	Repo            string
	RepoDir         string
	LogDir          string
	TokenBin        string
	UnitDir         string
	LockFile        string
	WorktreeDir     string
	MaxParallel     string
	Pgrep           string
	StaleMinutes    string
	TimeoutSeconds  string
	Model           string
	BotUser         string
	ReviewStateFile string
	Progress        io.Writer
}

func (e *Env) timeoutSeconds() string {
	if e.TimeoutSeconds == "" {
		return "3600"
	}
	return e.TimeoutSeconds
}

func (e *Env) effectiveMaxParallel() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.MaxParallel))
	if err != nil || n <= 0 {
		return 2
	}
	return n
}

func (e *Env) slotLockPath(i int) string {
	return filepath.Join(filepath.Dir(e.LockFile), fmt.Sprintf("queue-drain-slot-%d.lock", i))
}

func Home() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func FromEnv() *Env {
	home := Home()
	pathPrefix(home)
	logDir := pathMaybeHome(os.Getenv("QUEUE_DRAIN_LOG_DIR"), filepath.Join(home, ".local", "share", "factory", "queue-drain"))
	botUser := os.Getenv("QUEUE_DRAIN_BOT_USER")
	if botUser == "" {
		botUser = "mlhamel-openhands-agent[bot]"
	}
	return &Env{
		Repo:            os.Getenv("QUEUE_DRAIN_REPO"),
		RepoDir:         pathMaybeHome(os.Getenv("QUEUE_DRAIN_REPO_DIR"), "."),
		LogDir:          logDir,
		TokenBin:        pathMaybeHome(os.Getenv("QUEUE_DRAIN_GH_APP_TOKEN"), filepath.Join(home, ".local", "bin", "gh-app-token")),
		UnitDir:         filepath.Join(home, ".config", "systemd", "user"),
		LockFile:        pathMaybeHome(os.Getenv("QUEUE_DRAIN_LOCK_FILE"), filepath.Join(home, ".local", "share", "factory", "queue-drain.lock")),
		WorktreeDir:     pathMaybeHome(os.Getenv("QUEUE_DRAIN_WORKTREE_DIR"), filepath.Join(home, ".local", "share", "factory", "queue-drain", "worktrees")),
		MaxParallel:     os.Getenv("QUEUE_DRAIN_MAX_PARALLEL"),
		Pgrep:           os.Getenv("QUEUE_DRAIN_PGREP"),
		StaleMinutes:    os.Getenv("QUEUE_DRAIN_REAP_STALE_MINUTES"),
		TimeoutSeconds:  os.Getenv("QUEUE_DRAIN_TIMEOUT_SECONDS"),
		Model:           os.Getenv("QUEUE_DRAIN_MODEL"),
		BotUser:         botUser,
		ReviewStateFile: pathMaybeHome(os.Getenv("QUEUE_DRAIN_REVIEW_STATE_FILE"), filepath.Join(logDir, "review-state.json")),
	}
}

func pathPrefix(home string) {
	if home == "" {
		return
	}
	for _, dir := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".opencode", "bin"),
	} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		if path := os.Getenv("PATH"); path != "" {
			os.Setenv("PATH", dir+":"+path)
		} else {
			os.Setenv("PATH", dir)
		}
	}
}

func pathMaybeHome(value, fallback string) string {
	if value == "" {
		return fallback
	}
	if value == "~" || strings.HasPrefix(value, "~/") {
		if home := Home(); home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(value, "~"), "/"))
		}
	}
	return value
}
