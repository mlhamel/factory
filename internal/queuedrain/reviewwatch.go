package queuedrain

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// WatchReviews runs the quasi-real-time review watcher: a loop that
// checks the open queue PRs for NEW human review input and launches
// one review session the moment something lands, instead of waiting up
// to five minutes for the next drain pass. With --once it runs one
// check cycle and exits. The tick holds the drain lock only long
// enough to claim the review (watermark advance included) and runs the
// session lock-free, mirroring Run — so the 5-minute drain passes are
// never blocked by a review in flight, and a drain in flight makes the
// tick a no-op (the records retry next tick).
func WatchReviews(e *Env, args []string) (string, error) {
	once := false
	for _, arg := range args {
		switch arg {
		case "--once":
			once = true
		default:
			return "", dieError{msg: fmt.Sprintf("unknown flag %q — watch-reviews takes only --once", arg)}
		}
	}
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	MigrateLegacy(e)
	repo, ok := repoSlug(e)
	if !ok {
		return "", dieError{msg: "cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo"}
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return "", err
	}
	if once {
		return reviewWatchTick(e, repo, effectiveTimeout(e))
	}
	watchSay(e, fmt.Sprintf("queue-drain: review watcher started — checking every %d seconds\n", e.watchSeconds()))
	for {
		if _, err := reviewWatchTick(e, repo, effectiveTimeout(e)); err != nil {
			watchSay(e, fmt.Sprintf("queue-drain: review watcher: tick failed (%v) — retrying in %d seconds\n", err, e.watchSeconds()))
		}
		time.Sleep(time.Duration(e.watchSeconds()) * time.Second)
	}
}

// reviewWatchTick runs one review check cycle: under the drain lock it
// syncs the checkout and claims one pending review (advancing the
// review-state.json watermark), then releases the lock and runs the
// session — exactly how Run composes its review pass, so a review in
// flight never blocks the 5-minute drain passes.
func reviewWatchTick(e *Env, repo string, secs int) (string, error) {
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	lock, err := acquireDrainLock(e)
	if err != nil {
		return b.String(), err
	}
	if lock == nil {
		say("queue-drain: another drain is running — skipping this review\n")
		return b.String(), nil
	}
	out, synced := syncCheckout(e)
	say(out)
	if !synced {
		say("queue-drain: checkout not ready — skipping this review\n")
		lock.Close()
		return b.String(), nil
	}
	t, pout, err := reviewPrepare(e, repo)
	say(pout)
	if err != nil {
		lock.Close()
		return b.String(), err
	}
	lock.Close()
	if t == nil {
		return b.String(), nil
	}
	if err := runReviewTask(e, repo, t, secs, say); err != nil {
		return b.String(), err
	}
	return b.String(), nil
}

func watchSay(e *Env, s string) {
	if e.Progress != nil {
		_, _ = io.WriteString(e.Progress, s)
	}
}
