package queuedrain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func Run(e *Env) (string, error) {
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	repo, ok := repoSlug(e)
	if !ok {
		return "", dieError{msg: "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"}
	}
	lock, err := acquireDrainLock(e)
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "queue-drain: another drain is running — skipping this pass\n", nil
	}
	defer lock.Close()

	var b strings.Builder
	out, synced := syncCheckout(e)
	b.WriteString(out)
	if !synced {
		b.WriteString("queue-drain: checkout not ready — skipping this pass\n")
		return b.String(), nil
	}
	b.WriteString(rebaseOpenPrs(e, repo))
	b.WriteString(reapStaleIssues(e, repo, "apply"))

	reviewOut, launched, err := reviewPassOnce(e, repo, effectiveTimeout(e))
	b.WriteString(reviewOut)
	if err != nil {
		return b.String(), err
	}
	if launched {
		b.WriteString("queue-drain: review pass launched a session — skipping new issue pickup until the next pass\n")
		return b.String(), nil
	}

	n, err := ghFatal(e, "issue", "list", "--repo", repo, "--label", "agent-ready",
		"--limit", "100", "--json", "number,createdAt",
		"--jq", "sort_by(.createdAt) | first | .number // empty")
	if err != nil {
		return b.String(), err
	}
	if n == "" {
		b.WriteString("queue-drain: queue empty — nothing to drain\n")
		return b.String(), nil
	}
	b.WriteString(fmt.Sprintf("queue-drain: draining issue #%s\n", n))

	body, err := ghFatal(e, "issue", "view", n, "--repo", repo, "--json", "body", "--jq", ".body")
	if err != nil {
		return b.String(), err
	}
	if body == "" {
		if err := blockIssue(e, repo, n, "the issue body is empty — fill in the template, then label it agent-ready again."); err != nil {
			return b.String(), err
		}
		return b.String(), nil
	}
	if err := claimIssue(e, repo, n); err != nil {
		return b.String(), err
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return b.String(), dieError{msg: err.Error()}
	}
	stamp := time.Now().Format("20060102-150405")
	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.log", n, stamp))
	prompt := buildPrompt(repo, n, body)
	b.WriteString(fmt.Sprintf("queue-drain: agent session for #%s — log: %s\n", n, logFile))

	secs := effectiveTimeout(e)
	rc, err := sessionRun(e, logFile, prompt, secs)
	if err != nil {
		return b.String(), err
	}
	b.WriteString(uploadSessionLog(e, repo, n, logFile, stamp))
	if _, err := runOut("git", "-C", e.RepoDir, "checkout", "master"); err != nil {
		b.WriteString("queue-drain: could not return to master — the next pass will skip until the tree is clean\n")
	}
	if rc != 0 {
		reason := fmt.Sprintf("the agent session exited %d — see %s", rc, logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the agent session timed out after %ds — see %s", secs, logFile)
		}
		b.WriteString(fmt.Sprintf("queue-drain: issue #%s failed: %s\n", n, reason))
		if tail := query("tail", "-n", "20", logFile); tail != "" {
			b.WriteString(tail + "\n")
		}
		if err := blockIssue(e, repo, n, reason); err != nil {
			return b.String(), err
		}
		return b.String(), nil
	}

	prURL, err := ghFatal(e, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", "20", "--json", "body,url",
		"--jq", fmt.Sprintf(`.[] | select((.body // "") | contains("Closes #%s")) | .url`, n))
	if err != nil {
		return b.String(), err
	}
	first, _, _ := strings.Cut(prURL, "\n")
	if first == "" {
		reason := fmt.Sprintf("the agent session finished but no open PR with Closes #%s was found — see %s", n, logFile)
		b.WriteString(fmt.Sprintf("queue-drain: issue #%s: %s\n", n, reason))
		if err := blockIssue(e, repo, n, reason); err != nil {
			return b.String(), err
		}
		return b.String(), nil
	}
	b.WriteString(fmt.Sprintf("queue-drain: issue #%s done: %s\n", n, first))
	return b.String(), nil
}

func syncCheckout(e *Env) (string, bool) {
	var b strings.Builder
	if _, err := runOut("git", "-C", e.RepoDir, "remote", "get-url", "origin"); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: no origin remote in %s — skipping this pass\n", e.RepoDir))
		return b.String(), false
	}
	branch, _ := runOut("git", "-C", e.RepoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if branch != "master" {
		shown := branch
		if shown == "" {
			shown = "unknown"
		}
		b.WriteString(fmt.Sprintf("queue-drain: checkout is on %s, not master — skipping this pass\n", shown))
		return b.String(), false
	}
	if _, err := runOut("git", "-C", e.RepoDir, "fetch", "origin"); err != nil {
		b.WriteString("queue-drain: git fetch origin failed — skipping this pass\n")
		return b.String(), false
	}
	status, _ := runOut("git", "-C", e.RepoDir, "status", "--porcelain")
	if strings.TrimSpace(status) != "" {
		b.WriteString("queue-drain: working tree is dirty — skipping this pass\n")
		return b.String(), false
	}
	head, ferr := runFatal("git", "-C", e.RepoDir, "rev-parse", "HEAD")
	if ferr != nil {
		return b.String(), false
	}
	upstream, _ := runOut("git", "-C", e.RepoDir, "rev-parse", "origin/master")
	if head != upstream {
		if _, err := runOut("git", "-C", e.RepoDir, "pull", "--ff-only", "origin", "master"); err != nil {
			b.WriteString("queue-drain: fast-forward pull failed — skipping this pass\n")
			return b.String(), false
		}
	}
	return b.String(), true
}

func effectiveTimeout(e *Env) int {
	secs, err := strconv.Atoi(e.timeoutSeconds())
	if err != nil || secs <= 0 {
		return 3600
	}
	return secs
}

func sessionRun(e *Env, logFile, prompt string, secs int) (int, error) {
	args := []string{"run", "--standalone", "--auto", "--archived"}
	if e.Model != "" {
		args = append(args, "-m", e.Model)
	}
	args = append(args, "--", prompt)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	logf, err := os.Create(logFile)
	if err != nil {
		return 0, dieError{msg: err.Error()}
	}
	defer logf.Close()
	cmd := exec.CommandContext(ctx, "opencode", args...)
	cmd.Stdout = logf
	cmd.Stderr = logf
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			fmt.Fprintf(logf, "timeout: failed to run command \"opencode\": %v\n", runErr)
		}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, nil
	}
	if runErr == nil {
		return 0, nil
	}
	return exitCodeOf(runErr), nil
}

func exitCodeOf(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal())
		}
		return exitErr.ExitCode()
	}
	return 127
}

func uploadSessionLog(e *Env, repo, n, logFile, stamp string) string {
	if _, err := os.Stat(logFile); err != nil {
		return ""
	}
	out, err := ghAppCombined(e, "issue", "artifact", "create", n, "--repo", repo,
		"--body-file", logFile, "--name", "Agent session log "+stamp)
	if err == nil {
		return fmt.Sprintf("queue-drain: issue #%s: session log attached as artifact 'Agent session log %s'\n", n, stamp)
	}
	return fmt.Sprintf("queue-drain: issue #%s: WARNING could not attach the session log as an issue artifact (%s) — the drain continues\n", n, out)
}

func claimIssue(e *Env, repo, n string) error {
	if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo,
		"--body", "Queue drainer picked this up — an agent session is working it now."); err != nil {
		return err
	}
	_, err := ghFatal(e, "issue", "edit", n, "--repo", repo,
		"--remove-label", "agent-ready", "--add-label", "agent-working")
	return err
}

func blockIssue(e *Env, repo, n, reason string) error {
	if _, err := ghFatal(e, "issue", "edit", n, "--repo", repo,
		"--remove-label", "agent-working", "--add-label", "needs-human"); err != nil {
		return err
	}
	_, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", "Queue drainer: blocked — "+reason)
	return err
}

func ghFatal(e *Env, args ...string) (string, error) {
	out, err := ghApp(e, args...)
	if err != nil {
		return "", dieError{msg: stderrOf(err)}
	}
	return out, nil
}

func runFatal(name string, args ...string) (string, error) {
	out, err := runOut(name, args...)
	if err != nil {
		return "", dieError{msg: stderrOf(err)}
	}
	return out, nil
}

func stderrOf(err error) string {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if msg := bytes.TrimRight(exitErr.Stderr, "\n"); len(msg) > 0 {
			return string(msg)
		}
	}
	return err.Error()
}
