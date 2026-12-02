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
	"sync"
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
	b.WriteString(pruneOrphanWorktrees(e))

	reviewTask, reviewOut, err := reviewPrepare(e, repo)
	b.WriteString(reviewOut)
	if err != nil {
		return b.String(), err
	}
	var tasks []*drainTask
	if reviewTask == nil {
		var pickup string
		tasks, pickup, err = claimDrainTasks(e, repo)
		b.WriteString(pickup)
		if err != nil {
			return b.String(), err
		}
	}

	lock.Close()
	if reviewTask != nil {
		out, err := runReviewTask(e, repo, reviewTask, effectiveTimeout(e))
		b.WriteString(out)
		if err != nil {
			return b.String(), err
		}
		b.WriteString("queue-drain: review pass launched a session — skipping new issue pickup until the next pass\n")
		return b.String(), nil
	}
	if len(tasks) == 0 {
		b.WriteString("queue-drain: queue empty — nothing to drain\n")
		return b.String(), nil
	}
	{
		taskOut, err := runDrainTasks(e, repo, tasks, effectiveTimeout(e))
		b.WriteString(taskOut)
		return b.String(), err
	}
}

type drainTask struct {
	slot    *os.File
	dir     string
	n       string
	prompt  string
	stamp   string
	logFile string
}

func claimDrainTasks(e *Env, repo string) ([]*drainTask, string, error) {
	var b strings.Builder
	taker := &slotTaker{e: e, max: e.effectiveMaxParallel(), busy: map[int]bool{}}
	var tasks []*drainTask
	for {
		slot, idx, err := taker.take()
		if err != nil {
			return tasks, b.String(), err
		}
		if slot == nil {
			if first, err := firstReadyIssue(e, repo); err == nil && first != "" {
				b.WriteString("queue-drain: no free slot — skipping new issue pickup until the next pass\n")
			}
			break
		}
		taker.markUsed(idx)

		n, err := firstReadyIssue(e, repo)
		if err != nil {
			slot.Close()
			return tasks, b.String(), err
		}
		if n == "" {
			slot.Close()
			break
		}
		b.WriteString(fmt.Sprintf("queue-drain: draining issue #%s\n", n))

		body, err := ghFatal(e, "issue", "view", n, "--repo", repo, "--json", "body", "--jq", ".body")
		if err != nil {
			slot.Close()
			return tasks, b.String(), err
		}
		if body == "" {
			b.WriteString(fmt.Sprintf("queue-drain: issue #%s: body is empty — blocking for a human\n", n))
			if err := blockIssue(e, repo, n, "the issue body is empty — fill in the template, then label it agent-ready again."); err != nil {
				slot.Close()
				return tasks, b.String(), err
			}
			continue
		}
		if err := claimIssue(e, repo, n); err != nil {
			slot.Close()
			return tasks, b.String(), err
		}
		dir := e.slotWorktreePath(idx)
		if err := worktreeAdd(e, dir, "master"); err != nil {
			slot.Close()
			reason := fmt.Sprintf("queue-drainer could not set up the worktree %s — %v", dir, stderrOf(err))
			if err := blockIssue(e, repo, n, reason); err != nil {
				return tasks, b.String(), err
			}
			b.WriteString(fmt.Sprintf("queue-drain: issue #%s blocked: worktree setup failed — %v\n", n, err))
			continue
		}

		if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
			slot.Close()
			return tasks, b.String(), dieError{msg: err.Error()}
		}
		stamp := time.Now().Format("20060102-150405")
		logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.log", n, stamp))
		tasks = append(tasks, &drainTask{
			slot:    slot,
			dir:     dir,
			n:       n,
			prompt:  buildPrompt(repo, n, body),
			stamp:   stamp,
			logFile: logFile,
		})
	}
	return tasks, b.String(), nil
}

func firstReadyIssue(e *Env, repo string) (string, error) {
	n, err := ghFatal(e, "issue", "list", "--repo", repo, "--label", "agent-ready",
		"--limit", "100", "--json", "number,createdAt",
		"--jq", "sort_by(.createdAt) | first | .number // empty")
	if err != nil {
		return "", err
	}
	n, _, _ = strings.Cut(n, "\n")
	return n, nil
}

func runDrainTasks(e *Env, repo string, tasks []*drainTask, secs int) (string, error) {
	outs := make([]string, len(tasks))
	errs := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outs[i], errs[i] = runDrainTask(e, repo, t, secs)
		}()
	}
	wg.Wait()
	var b strings.Builder
	for _, o := range outs {
		b.WriteString(o)
	}
	for _, err := range errs {
		if err != nil {
			return b.String(), err
		}
	}
	return b.String(), nil
}

func runDrainTask(e *Env, repo string, t *drainTask, secs int) (string, error) {
	var b strings.Builder
	defer t.slot.Close()
	b.WriteString(fmt.Sprintf("queue-drain: agent session for #%s — log: %s\n", t.n, t.logFile))
	rc, err := sessionRun(e, t.dir, t.logFile, t.prompt, secs)
	if err != nil {
		return b.String(), err
	}
	b.WriteString(uploadSessionLog(e, repo, t.n, t.logFile, t.stamp))
	if err := removeWorktreeForTask(e, t.dir); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", t.dir, err))
	}
	if rc != 0 {
		reason := fmt.Sprintf("the agent session exited %d — see %s", rc, t.logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the agent session timed out after %ds — see %s", secs, t.logFile)
		}
		b.WriteString(fmt.Sprintf("queue-drain: issue #%s failed: %s\n", t.n, reason))
		if tail := query("tail", "-n", "20", t.logFile); tail != "" {
			b.WriteString(tail + "\n")
		}
		if err := blockIssue(e, repo, t.n, reason); err != nil {
			return b.String(), err
		}
		return b.String(), nil
	}

	prURL, err := ghFatal(e, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", "20", "--json", "body,url",
		"--jq", fmt.Sprintf(`.[] | select((.body // "") | contains("Closes #%s")) | .url`, t.n))
	if err != nil {
		return b.String(), err
	}
	first, _, _ := strings.Cut(prURL, "\n")
	if first == "" {
		reason := fmt.Sprintf("the agent session finished but no open PR with Closes #%s was found — see %s", t.n, t.logFile)
		b.WriteString(fmt.Sprintf("queue-drain: issue #%s: %s\n", t.n, reason))
		if err := blockIssue(e, repo, t.n, reason); err != nil {
			return b.String(), err
		}
		return b.String(), nil
	}
	b.WriteString(fmt.Sprintf("queue-drain: issue #%s done: %s\n", t.n, first))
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

func sessionRun(e *Env, dir, logFile, prompt string, secs int) (int, error) {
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
	cmd.Dir = dir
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
