package queue

import (
	"fmt"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"io"
	"os"
	"strings"
)

func isPRNumber(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func Review(e *Env, args []string) (string, error) {
	n := ""
	if len(args) == 1 {
		n = args[0]
	}
	if len(args) != 1 || !isPRNumber(n) {
		return "", ArgError("review", "review: expected a PR number")
	}
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{Msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return "", DieError{Msg: err.Error()}
	}
	lock, err := acquireDrainLock(e)
	if err != nil {
		return "", err
	}
	if lock == nil {
		return "queue: another drain is running — skipping this review\n", nil
	}
	defer lock.Close()

	var b strings.Builder
	out, synced := syncCheckout(e)
	b.WriteString(out)
	if !synced {
		b.WriteString("queue: checkout not ready — skipping this review\n")
		return b.String(), nil
	}
	warnModelUnset(e, &b)
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		prs = ""
	}
	queued := false
	for _, p := range strings.Fields(prs) {
		if p == n {
			queued = true
			break
		}
	}
	if prs != "" && !queued {
		b.WriteString(fmt.Sprintf("queue: warning: PR #%s is not an open queue PR right now — processing anyway\n", n))
	}
	entries := reviewFilterHuman(prReviewInputs(e, repo, n), e.BotUser)
	if entries == "" {
		b.WriteString(fmt.Sprintf("queue: no human review input on PR #%s — nothing to do\n", n))
		return b.String(), nil
	}
	b.WriteString(fmt.Sprintf("queue: manual review of PR #%s — reprocessing every human input\n", n))
	slot, dir, err := sandbox.TakeRespondSlot(e)
	if err != nil {
		return b.String(), err
	}
	if slot == nil {
		b.WriteString("queue: review: the respond slot is busy — skipping this review\n")
		return b.String(), nil
	}
	if e.Verbose {
		b.WriteString(fmt.Sprintf("queue: review: took the respond slot — worktree %s\n", dir))
	}
	task, out, err := prepareReviewLaunch(e, repo, n, entries, true, dir)
	b.WriteString(out)
	if err != nil || task == nil {
		slot.Close()
		return b.String(), err
	}
	task.slot = slot
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}

	lock.Close()
	err = runReviewTask(e, repo, task, EffectiveTimeout(e), say, nil)
	return b.String(), err
}
