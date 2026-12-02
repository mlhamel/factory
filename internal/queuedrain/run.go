package queuedrain

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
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
	MigrateLegacy(e)
	repo, ok := repoSlug(e)
	if !ok {
		return "", dieError{msg: "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"}
	}

	var b strings.Builder
	var mu sync.Mutex
	say := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}

	lock, err := acquireDrainLock(e)
	if err != nil {
		return "", err
	}
	if lock == nil {
		say("queue-drain: another drain is running — skipping this pass\n")
		return b.String(), nil
	}
	defer lock.Close()

	out, synced := syncCheckout(e)
	say(out)
	if !synced {
		say("queue-drain: checkout not ready — skipping this pass\n")
		return b.String(), nil
	}
	say(rebaseOpenPrs(e, repo))
	say(reapStaleIssues(e, repo, "apply"))
	say(pruneOrphanWorktrees(e))

	reviewTask, reviewOut, err := reviewPrepare(e, repo)
	say(reviewOut)
	if err != nil {
		return b.String(), err
	}
	var tasks []*drainTask
	if reviewTask == nil {
		tasks, err = claimDrainTasks(e, repo, say)
		if err != nil {
			return b.String(), err
		}
	}

	lock.Close()
	if reviewTask != nil {
		if err := runReviewTask(e, repo, reviewTask, effectiveTimeout(e), say); err != nil {
			return b.String(), err
		}
		say("queue-drain: review pass launched a session — skipping new issue pickup until the next pass\n")
		return b.String(), nil
	}
	if len(tasks) == 0 {
		say("queue-drain: queue empty — nothing to drain\n")
		return b.String(), nil
	}
	if err := runDrainTasks(e, repo, tasks, effectiveTimeout(e), say); err != nil {
		return b.String(), err
	}
	return b.String(), nil
}

type drainTask struct {
	slot    *os.File
	dir     string
	n       string
	title   string
	prompt  string
	stamp   string
	logFile string
}

func claimDrainTasks(e *Env, repo string, say func(string)) ([]*drainTask, error) {
	taker := &slotTaker{e: e, max: e.effectiveMaxParallel(), busy: map[int]bool{}}
	var tasks []*drainTask
	for {
		slot, idx, err := taker.take()
		if err != nil {
			return tasks, err
		}
		if slot == nil {
			if first, err := firstReadyIssue(e, repo); err == nil && first != "" {
				say("queue-drain: no free slot — skipping new issue pickup until the next pass\n")
			}
			break
		}
		taker.markUsed(idx)

		n, err := firstReadyIssue(e, repo)
		if err != nil {
			slot.Close()
			return tasks, err
		}
		if n == "" {
			slot.Close()
			break
		}
		say(fmt.Sprintf("queue-drain: draining issue #%s\n", n))

		payload, err := ghFatal(e, "issue", "view", n, "--repo", repo, "--json", "body,title",
			"--jq", `"\(.body // "")\n\(.title // "")"`)
		if err != nil {
			slot.Close()
			return tasks, err
		}
		body, title := payload, ""
		if i := strings.LastIndexByte(payload, '\n'); i >= 0 {
			body, title = payload[:i], strings.TrimRight(payload[i+1:], "\n")
		}
		if body == "" {
			slot.Close()
			say(fmt.Sprintf("queue-drain: issue #%s: body is empty — blocking for a human\n", n))
			if err := blockIssue(e, repo, n, "the issue body is empty — fill in the template, then label it "+e.Labels.Ready+" again."); err != nil {
				return tasks, err
			}
			continue
		}
		if err := claimIssue(e, repo, n); err != nil {
			slot.Close()
			return tasks, err
		}
		dir := e.slotWorktreePath(idx)
		if err := worktreeAdd(e, dir, e.EffectiveDefaultBranch()); err != nil {
			slot.Close()
			reason := fmt.Sprintf("queue-drainer could not set up the worktree %s — %v", dir, stderrOf(err))
			if err := blockIssue(e, repo, n, reason); err != nil {
				return tasks, err
			}
			say(fmt.Sprintf("queue-drain: issue #%s blocked: worktree setup failed — %v\n", n, err))
			continue
		}

		if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
			slot.Close()
			return tasks, dieError{msg: err.Error()}
		}
		stamp := time.Now().Format("20060102-150405")
		logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.log", n, stamp))
		tasks = append(tasks, &drainTask{
			slot:    slot,
			dir:     dir,
			n:       n,
			title:   sessionTitle(e, n, title),
			prompt:  buildPrompt(e, repo, n, body),
			stamp:   stamp,
			logFile: logFile,
		})
	}
	return tasks, nil
}

func firstReadyIssue(e *Env, repo string) (string, error) {
	owner, name, _ := strings.Cut(repo, "/")
	query := fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { issues(labels: [%s], states: [OPEN], first: 100, orderBy: { field: CREATED_AT, direction: ASC }) { nodes { number } } } }`,
		strconv.Quote(owner), strconv.Quote(name), strconv.Quote(e.Labels.Ready))
	n, err := ghFatal(e, "api", "graphql", "-f", "query="+query,
		"--jq", ".data.repository.issues.nodes[0].number // empty")
	if err != nil {
		return "", err
	}
	n, _, _ = strings.Cut(n, "\n")
	return n, nil
}

func runDrainTasks(e *Env, repo string, tasks []*drainTask, secs int, say func(string)) error {
	errs := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t *drainTask) {
			defer wg.Done()
			errs[i] = runDrainTask(e, repo, t, secs, say)
		}(i, t)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func runDrainTask(e *Env, repo string, t *drainTask, secs int, say func(string)) error {
	defer t.slot.Close()
	say(fmt.Sprintf("queue-drain: agent session for #%s — log: %s\n", t.n, t.logFile))
	rc, err := sessionRun(e, t.dir, t.logFile, t.title, t.prompt, secs)
	if err != nil {
		return err
	}
	say(uploadSessionLog(e, repo, t.n, t.logFile, t.stamp))
	if err := removeWorktreeForTask(e, t.dir); err != nil {
		say(fmt.Sprintf("queue-drain: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", t.dir, err))
	}
	if rc != 0 {
		reason := fmt.Sprintf("the agent session exited %d — see %s", rc, t.logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the agent session timed out after %ds — see %s", secs, t.logFile)
		}
		say(fmt.Sprintf("queue-drain: issue #%s failed: %s\n", t.n, reason))
		if tail := query("tail", "-n", "20", t.logFile); tail != "" {
			say(tail + "\n")
		}
		if err := blockIssue(e, repo, t.n, reason); err != nil {
			return err
		}
		return nil
	}

	prURL, err := ghFatal(e, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", "20", "--json", "body,url",
		"--jq", fmt.Sprintf(`.[] | select((.body // "") | contains("Closes #%s")) | .url`, t.n))
	if err != nil {
		return err
	}
	first, _, _ := strings.Cut(prURL, "\n")
	if first == "" {
		reason := fmt.Sprintf("the agent session finished but no open PR with Closes #%s was found — see %s", t.n, t.logFile)
		say(fmt.Sprintf("queue-drain: issue #%s: %s\n", t.n, reason))
		if err := blockIssue(e, repo, t.n, reason); err != nil {
			return err
		}
		return nil
	}
	say(fmt.Sprintf("queue-drain: issue #%s done: %s\n", t.n, first))
	return nil
}

func syncCheckout(e *Env) (string, bool) {
	var b strings.Builder
	if _, err := runOut("git", "-C", e.RepoDir, "remote", "get-url", "origin"); err != nil {
		b.WriteString(fmt.Sprintf("queue-drain: no origin remote in %s — skipping this pass\n", e.RepoDir))
		return b.String(), false
	}
	branch := e.EffectiveDefaultBranch()
	current, _ := runOut("git", "-C", e.RepoDir, "rev-parse", "--abbrev-ref", "HEAD")
	if current != branch {
		shown := current
		if shown == "" {
			shown = "unknown"
		}
		b.WriteString(fmt.Sprintf("queue-drain: checkout is on %s, not %s — skipping this pass\n", shown, branch))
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
	upstream, _ := runOut("git", "-C", e.RepoDir, "rev-parse", "origin/"+branch)
	if head != upstream {
		if _, err := runOut("git", "-C", e.RepoDir, "pull", "--ff-only", "origin", branch); err != nil {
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

func sessionTitle(e *Env, n, title string) string {
	title = strings.TrimSpace(title)
	if e.Slug == "" || (title == "" && n == "") {
		return ""
	}
	if title == "" {
		title = "issue #" + n
	}
	if len(title) > 60 {
		title = title[:60]
	}
	return e.Slug + " #" + n + ": " + title
}

func sessionRun(e *Env, dir, logFile, title, prompt string, secs int) (int, error) {
	args := []string{"run", "--standalone", "--auto", "--archived"}
	if title != "" {
		args = append(args, "--title", title)
	}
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
		"--remove-label", e.Labels.Ready, "--add-label", e.Labels.Working)
	return err
}

func blockIssue(e *Env, repo, n, reason string) error {
	if _, err := ghFatal(e, "issue", "edit", n, "--repo", repo,
		"--remove-label", e.Labels.Working, "--add-label", e.Labels.NeedsHuman); err != nil {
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
