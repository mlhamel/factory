package queue

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
)

// Respond is the queue drainer's PR-signal responder: one pass (or a
// --watch loop) that listens back on the open queue PRs it opened and
// launches one session per tick for the first actionable signal in
// tick order — merge conflicts with master (conflicts), failed CI
// checks (ci) or NEW human review input (reviews). The enabled signals
// come from QUEUE_SIGNALS (csv, default all three). The tick
// holds the drain lock only long enough to claim the signal (watermark
// advance included) and runs the session lock-free, mirroring Run — so
// the 5-minute drain passes are never blocked by a session in flight,
// and a drain in flight makes the tick a no-op (the signals retry next
// tick).
func Respond(e *Env, args []string) (string, error) {
	watch := false
	for _, arg := range args {
		switch arg {
		case "--once":
			// one pass is the default; --once names it explicitly
		case "--watch":
			watch = true
		default:
			return "", ArgError("respond", fmt.Sprintf("unknown flag %q — respond takes only --once and --watch", arg))
		}
	}
	signals, err := e.signals()
	if err != nil {
		return "", err
	}
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	MigrateLegacy(e)
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return "", err
	}
	if !watch {
		sp := spinner.Start("checking the queue")
		defer sp.Stop()
		return respondTick(e, sp, repo, signals, EffectiveTimeout(e))
	}
	sp := spinner.Start("watching the queue")
	respondSay(e, sp, fmt.Sprintf("queue: respond started — checking every %d seconds (signals: %s)\n", e.watchSeconds(), strings.Join(signals, ", ")))
	binwatch := newBinaryWatch()
	for {
		if _, err := respondTick(e, sp, repo, signals, EffectiveTimeout(e)); err != nil {
			respondSay(e, sp, fmt.Sprintf("queue: respond: tick failed (%v) — retrying in %d seconds\n", err, e.watchSeconds()))
		}
		// Issue #511: between ticks — never mid-tick, so no response
		// session is in flight — an install that replaced the factory
		// binary ends this loop and systemd's Restart=always brings
		// the service back on the new file, in place of a manual
		// systemctl restart.
		switch binwatch.check() {
		case "exit":
			sp.Stop()
			respondSay(e, sp, "queue: the factory binary was replaced — restarting the respond service so it takes effect now\n")
			os.Exit(0)
		case "note":
			respondSay(e, sp, "queue: the factory binary was replaced — restart the respond service to run it\n")
		}
		time.Sleep(time.Duration(e.watchSeconds()) * time.Second)
	}
}

// respondTick runs one respond cycle: under the drain lock it syncs
// the checkout and claims the first actionable signal in tick order —
// conflicts, ci, reviews — advancing its watermark, then releases the
// lock and runs the session, exactly how Run composes its review pass,
// so a session in flight never blocks the 5-minute drain passes.
func respondTick(e *Env, sp *spinner.Spinner, repo string, signals []string, secs int) (string, error) {
	var b strings.Builder
	say := func(s string) {
		sp.Pause()
		defer sp.Resume()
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
		say("queue: another drain is running — skipping this respond pass\n")
		return b.String(), nil
	}
	if e.Verbose {
		say(fmt.Sprintf("queue: respond: tick — checking the signals in order: %s\n", strings.Join(signals, ", ")))
	}
	out, synced := syncCheckout(e)
	say(out)
	if !synced {
		say("queue: checkout not ready — skipping this respond pass\n")
		lock.Close()
		return b.String(), nil
	}
	t, claimOut, err := respondClaim(e, repo, signals)
	say(claimOut)
	if err != nil {
		lock.Close()
		return b.String(), err
	}
	lock.Close()
	if t == nil {
		if e.Verbose && claimOut == "" {
			say("queue: respond: no actionable signal this tick\n")
		}
		return b.String(), nil
	}
	if err := runReviewTask(e, repo, t, secs, say, nil); err != nil {
		return b.String(), err
	}
	return b.String(), nil
}

// respondClaim asks each enabled signal in tick order for an actionable
// queue PR and returns the first claim: the task of the signal that
// won (nil when nothing is actionable) plus the lines to say — the
// fall-through signals' output stays in the mix, so a PR the tick could
// not launch names itself (usually the slot shortage) instead of the
// tick staying silent (issue #516). Every claim is made under the drain
// lock the caller holds.
func respondClaim(e *Env, repo string, signals []string) (*reviewTask, string, error) {
	var b strings.Builder
	for _, signal := range signals {
		var t *reviewTask
		var out string
		var err error
		switch signal {
		case "conflicts":
			t, out, err = respondConflicts(e, repo)
		case "ci":
			t, out, err = respondCI(e, repo)
		case "reviews":
			t, out, err = reviewPrepare(e, repo)
		}
		if err != nil || t != nil {
			return t, b.String() + out, err
		}
		b.WriteString(out)
	}
	return nil, b.String(), nil
}

// respondConflicts claims the first queue PR whose merge state says it
// needs a master merge (mergeStateStatus DIRTY or BEHIND): pairs
// already handled for that exact head sha (conflicts-state.json,
// keyed "<pr>#:<sha>") are skipped, so a pushed fix re-arms the signal
// on the new head. The watermark value carries the attempts-finished
// count ("<sha>@<k>"): an in-flight first attempt (or one lost after a
// crash) is never relaunched, k finished attempts below the max give
// another session on the next tick and an exhausted "<sha>@<k>!"
// never launches again — the relaunch is bounded (issue #328).
//
// GitHub's UNKNOWN merge state is a transient read, so it is observed
// before it is trusted (issue #478): while the head has no claim
// history each pass below the threshold records the marker
// "unknown:<n>" on the same key, and the pass that reads the marker at
// the threshold treats the PR as a conflict candidate and launches it
// through the normal claim flow (the marker is replaced by the
// in-flight sha). A recorded claim keeps the watermark authority on an
// UNKNOWN head — exhausted, in-flight and maxed heads are skipped
// untouched and no marker is written over a real watermark value. A
// confirmed DIRTY/BEHIND state launches immediately, also over a
// marker; the UNKNOWN wait never delays a state the API already
// reports as conflicted.
func respondConflicts(e *Env, repo string) (*reviewTask, string, error) {
	var b strings.Builder
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		b.WriteString("queue: respond: could not list open queue PRs — skipping the conflicts phase\n")
		return nil, b.String(), nil
	}
	for _, n := range strings.Fields(prs) {
		state, sha := prMergeState(e, repo, n)
		if sha == "" {
			continue
		}
		key := n + "#:" + sha
		val := reviewWatermark(e.ConflictsStateFile, key)
		claim := ""
		switch {
		case state == "UNKNOWN":
			if unknownSightings(val) == 0 && val != "" {
				// A real watermark keeps its authority on an
				// UNKNOWN head: the claim rules decide on the
				// next DIRTY/BEHIND read, not on a transit
				// state.
				continue
			}
			seen := unknownSightings(val) + 1
			if seen < unknownClaimThreshold {
				if err := reviewAdvance(e.ConflictsStateFile, key, fmt.Sprintf("unknown:%d", seen)); err != nil {
					b.WriteString(fmt.Sprintf("queue: conflict: WARNING could not record the UNKNOWN sighting for PR #%s — the drain continues\n", n))
				}
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s merge state UNKNOWN — pass %d of %d, observing\n", n, seen, unknownClaimThreshold))
				continue
			}
			b.WriteString(fmt.Sprintf("queue: respond: PR #%s merge state UNKNOWN on %d passes on the same head — treating it as a conflict candidate, launching a conflict session\n", n, seen))
			claim = sha
		case state == "DIRTY" || state == "BEHIND":
			if unknownSightings(val) > 0 {
				// The confirmed conflict state launches at
				// once; the claim overwrites the marker.
				claim = sha
			} else if val != "" {
				_, done, exh := parseConflictWatermark(val)
				if exh || done == 0 || done >= e.conflictMaxAttempts() {
					continue
				}
				claim = val
			} else {
				claim = sha
			}
			if state == "BEHIND" {
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s is behind master — launching a conflict session\n", n))
			} else {
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s conflicts with master — launching a conflict session\n", n))
			}
		default:
			continue
		}
		t, out, err := signalLaunch(e, repo, n, "conflicts",
			func(head, closing string) string {
				return buildConflictsPrompt(e, repo, n, head, closing, sha)
			},
			&launchWatermark{file: e.ConflictsStateFile, key: key, val: claim})
		if err != nil {
			return nil, b.String(), err
		}
		if t == nil {
			b.WriteString(out)
			return nil, b.String(), nil
		}
		return t, b.String() + out, nil
	}
	return nil, b.String(), nil
}

// respondCI claims the first queue PR whose head commit has failed
// check runs (conclusion failure, timed_out or startup_failure),
// skipping the pairs already handled for that head sha (ci-state.json,
// keyed "<pr>#:<sha>").
func respondCI(e *Env, repo string) (*reviewTask, string, error) {
	var b strings.Builder
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		b.WriteString("queue: respond: could not list open queue PRs — skipping the CI phase\n")
		return nil, b.String(), nil
	}
	for _, n := range strings.Fields(prs) {
		_, sha := prMergeState(e, repo, n)
		if sha == "" {
			continue
		}
		checks := failingChecks(e, repo, sha)
		if checks == "" {
			continue
		}
		if reviewWatermark(e.CIStateFile, n+"#:"+sha) != "" {
			continue
		}
		b.WriteString(fmt.Sprintf("queue: respond: PR #%s has failing CI checks — launching a CI-fix session\n", n))
		t, out, err := signalLaunch(e, repo, n, "ci",
			func(head, closing string) string {
				return buildCIPrompt(e, repo, n, head, closing, sha, checks)
			},
			&launchWatermark{file: e.CIStateFile, key: n + "#:" + sha, val: sha})
		if err != nil {
			return nil, b.String(), err
		}
		if t == nil {
			b.WriteString(out)
			return nil, b.String(), nil
		}
		return t, b.String() + out, nil
	}
	return nil, b.String(), nil
}

// signalLaunch claims a free slot and prepares the session task for
// one actionable signal on PR n. On a failed prepare the slot is
// released again; with no slot free it returns a line and no task —
// the signal retries next pass, like the review pass does. The
// announce (comment + label swap) rides the watermark claim, so a
// failed launch announces nothing and announces exactly once on
// success.
func signalLaunch(e *Env, repo, n, kind string, prompt func(head, closing string) string, wm *launchWatermark) (*reviewTask, string, error) {
	slot, idx, err := takeAnySlot(e)
	if err != nil {
		return nil, "", err
	}
	if slot == nil {
		return nil, fmt.Sprintf("queue: respond: no free slot for PR #%s — the next pass retries\n", n), nil
	}
	dir := e.slotWorktreePath(idx)
	t, out, err := prepareLaunch(e, repo, n, kind, prompt, wm, dir)
	if err != nil || t == nil {
		slot.Close()
		return nil, out, err
	}
	t.slot = slot
	if wm != nil && t.kind == "conflicts" {
		t.sha, t.attempts, _ = parseConflictWatermark(wm.val)
	}
	out += announceLaunch(e, repo, t)
	return t, out, nil
}

// prMergeState reads one queue PR's merge-state status and head sha in
// a single gh call. Both values are "" when the call fails — the
// respond pass tolerates one bad PR and retries it on the next tick.
func prMergeState(e *Env, repo, n string) (string, string) {
	out := strings.TrimSpace(GhQuery(e, "pr", "view", n, "--repo", repo, "--json", "mergeStateStatus,headRefOid", "--jq", "[.mergeStateStatus, .headRefOid] | @tsv"))
	fields := strings.SplitN(out, "\t", 2)
	if len(fields) != 2 {
		return "", ""
	}
	return fields[0], fields[1]
}

const jqFailingChecks = `.check_runs[] | select(.conclusion=="failure" or .conclusion=="timed_out" or .conclusion=="startup_failure") | [(.name // "?"), (.conclusion // "?")] | @tsv`

// failingChecks lists the failed check runs of one head commit — name
// and conclusion, one TSV row per check, "" when none failed or the
// listing failed.
func failingChecks(e *Env, repo, sha string) string {
	return strings.TrimSpace(GhQuery(e, "api", "repos/"+repo+"/commits/"+sha+"/check-runs", "--jq", jqFailingChecks))
}

func respondSay(e *Env, sp *spinner.Spinner, s string) {
	sp.Pause()
	defer sp.Resume()
	if e.Progress != nil {
		_, _ = io.WriteString(e.Progress, s)
	}
}

// signalNeedsHumanRule renders the failure path shared by the
// conflicts and CI prompts: with a closing issue the session relabels
// it NeedsHuman, without one the PR comment has to carry the news.
func signalNeedsHumanRule(e *Env, repo, closing string) string {
	if closing == "" {
		return "say so in the PR comment (no Closes #N line is found in the PR body, so there is no closing issue)"
	}
	return fmt.Sprintf("relabel the PR's closing issue: gh-app-token gh issue edit %s --repo %s --remove-label %s --add-label %s, and comment there what is blocked", closing, repo, e.Labels.Done, e.Labels.NeedsHuman)
}

// buildConflictsPrompt renders the prompt of one conflict-resolution
// session: merge master into the PR head branch, resolve every
// conflict, push, and report back with ONE PR comment.
func buildConflictsPrompt(e *Env, repo, n, head, closing, sha string) string {
	needsHumanRule := signalNeedsHumanRule(e, repo, closing)
	return fmt.Sprintf(`You are the factory's agent running a conflict-resolution session for pull request #%s in %s. The pull request the queue drainer's agent opened now conflicts with master or sits behind it; merge master in, resolve the conflicts, and push.

The checkout in this session is on the PR head branch (%s, commit %s). Bring it up to date first: git fetch origin && git pull --ff-only origin %s. Then merge master in: git fetch origin master && git merge origin/master, and resolve every conflict it reports.

Rules for this session:
- Resolve each conflict file by file, preserving the intent of both sides — the changes the PR carries and the changes master carries are both real work. Never resolve by deleting one side wholesale.
- Never push to master, never merge the pull request (merging is the human's action), never rebase and never force-push.
- Commit the merge with a normal merge message, run the repo's documented test subset and linter (the full suite is CI's gate), then push to %s. Never claim done without verifying.
- Load the planning skill if the resolution is non-trivial.
- When the merge is resolved and pushed, post ONE summary comment on the pull request (gh-app-token gh pr comment %s --body "...") that starts with the exact prefix "queue: conflict: ": which files conflicted, how you resolved each one, what to double-check. It is a summary, not a dump — never paste the session log.
- A conflict that needs a real design decision (features that truly collide, or files deleted or moved on both sides) is the human's call, not yours: run git merge --abort, post ONE comment on the pull request naming the exact files and the decision needed, then %s. Do not implement a guess, do not silently scope-creep.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still post the one comment with what failed, then %s, and stop. Do not loop, do not force-push, do not merge.
`, n, repo, head, sha, head, head, n, needsHumanRule, needsHumanRule)
}

// buildCIPrompt renders the prompt of one CI-fix session: reproduce
// the failing checks, fix the code minimally, push, and report back
// with ONE PR comment.
func buildCIPrompt(e *Env, repo, n, head, closing, sha, checks string) string {
	needsHumanRule := signalNeedsHumanRule(e, repo, closing)
	checks = strings.TrimRight(checks, "\n")
	return fmt.Sprintf(`You are the factory's agent running a CI-fix session for pull request #%s in %s. CI is red on the pull request the queue drainer's agent opened; diagnose the failing checks, fix them, and push.

The checkout in this session is on the PR head branch (%s, commit %s). Bring it up to date first: git fetch origin && git pull --ff-only origin %s; if the remote rejects the pull, work with the branch as it is.

Failing checks (name and conclusion, one per line):

---
%s
---

Rules for this session:
- Diagnose before editing: gh-app-token gh pr checks %s lists the per-check state and gh-app-token gh run view <run-id> --log-failed shows the actual failures. Reproduce the failures locally in the checkout before changing code.
- Fix minimally: change only what the failing checks need. Do not refactor opportunistically, never rebase and never force-push, never merge the pull request (merging is the human's action).
- A failure that is not your code — a flaky external service, a missing secret, permissions, an upstream outage — is not yours to fix: post ONE comment on the pull request (gh-app-token gh pr comment %s --body "...") naming the checks and why they are infrastructure-bound, then %s. Do not retry-loop a failing external service.
- Load the planning skill if the fixes are non-trivial; run the repo's documented test subset and linter before pushing (the full suite is CI's gate); push to %s; never claim done without verifying.
- When the fix is pushed, post ONE summary comment on the pull request (gh-app-token gh pr comment %s --body "...") that starts with the exact prefix "queue: CI-fix: ": which checks failed, what you changed, what re-ran green. It is a summary, not a dump — never paste the session log.
- If you cannot do the work at all (auth failure, missing branch, broken checkout), still post the one comment with what failed, then %s, and stop. Do not retry-loop.
`, n, repo, head, sha, head, checks, n, n, needsHumanRule, head, n, needsHumanRule)
}
