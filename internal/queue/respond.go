package queue

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue/sandbox"
	"github.com/mlhamel/factory/internal/spinner"
)

// Respond is the queue drainer's PR-signal responder: one pass (or a
// --watch loop) that listens back on the open queue PRs it opened and
// launches one session per tick for the first actionable signal in
// tick order — merge conflicts with master (conflicts), failed CI
// checks (ci) or NEW human review input (reviews). The enabled signals
// come from QUEUE_SIGNALS (csv, default all three; flip is opt-in).
// The flip signal claims nothing — it flips tracked parent issues'
// acceptance-criterion checkboxes whose referenced sub-issues are all
// closed (issue #633) and its output stays in the tick's say-mix. Flip
// runs its whole pass inside the locked claim span — bounded gh I/O
// (one discovery list, at most three calls per matched parent), no
// session launch. The
// tick holds the drain lock only long enough to claim the signal
// (watermark advance included) and runs the session lock-free,
// mirroring Run — so
// the 1-minute drain passes are never blocked by a session in flight,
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
	signals, err := e.GetSignals()
	if err != nil {
		return "", err
	}
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	MigrateLegacy(e)
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{Msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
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
	respondSay(e, sp, fmt.Sprintf("queue: respond started — checking every %d seconds (signals: %s)\n", e.GetWatchSeconds(), strings.Join(signals, ", ")))
	binwatch := newBinaryWatch()
	for {
		if _, err := respondTick(e, sp, repo, signals, EffectiveTimeout(e)); err != nil {
			respondSay(e, sp, fmt.Sprintf("queue: respond: tick failed (%v) — retrying in %d seconds\n", err, e.GetWatchSeconds()))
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
		time.Sleep(time.Duration(e.GetWatchSeconds()) * time.Second)
	}
}

// respondTick runs one respond cycle: under the drain lock it syncs
// the checkout and claims the first actionable signal in tick order —
// conflicts, ci, reviews — advancing its watermark, then releases the
// lock and runs the session, exactly how Run composes its review pass,
// so a session in flight never blocks the 1-minute drain passes.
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
	say(updateClaimProgress(e, repo, time.Now()))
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
		case "flip":
			t, out, err = nil, respondFlip(e, repo), nil
		}
		if err != nil || t != nil {
			return t, b.String() + out, err
		}
		b.WriteString(out)
	}
	return nil, b.String(), nil
}

// flip-box grammar: the checkbox prefix, the accepted parenthesized
// ref groups and their inner shape — `#`+digits, comma-space separated,
// nothing else inside the parens. The trailing group is the LAST
// parenthesized group on the line (issue #633); the head group is the
// line's first tokens, before the criterion's own text (issue #1275):
// `- [ ] (#401, #402) ship the thing`. The head shape anchors to an
// unindented checkbox: an indented box is a nested checklist item, so
// its head-shaped refs fall to the degraded lane — the park quotes
// them, nothing is guessed. Anything else a ref any other shape is at
// most a logged skip.
var (
	flipBoxRe  = regexp.MustCompile(`^([ \t]*)- \[([ xX])\]`)
	flipTailRe = regexp.MustCompile(`^(.*)\(([^()]*)\)$`)
	flipHeadRe = regexp.MustCompile(`^- \[ \][ \t]*\((#[0-9]+(?:, #[0-9]+)*)\)[ \t]*\S`)
	flipRefsRe = regexp.MustCompile(`^#[0-9]+(, #[0-9]+)*$`)
	flipHashRe = regexp.MustCompile(`#[0-9]`)
)

// flipBoxState classifies one candidate AC line for the flip phase:
// "" — not a checkbox line at all; "checked" — an already-flipped box
// (an idempotent no-op); "ignored" — an unchecked box with no accepted
// ref group in either position and no ref-shaped #N anywhere;
// "degraded" — an unchecked box that mentions a ref-shaped #N but
// carries no accepted ref group in either position (logged-and-skipped);
// "mapped" — an unchecked box with a compliant ref group at the line's
// start (issue #1275) or its end (issue #633), returned with the parsed
// refs.
func flipBoxState(line string) (string, []int) {
	m := flipBoxRe.FindStringSubmatch(line)
	if m == nil {
		return "", nil
	}
	if m[2] != " " {
		return "checked", nil
	}
	if inner, ok := flipMappedRefs(line); ok {
		return "mapped", flipParseRefs(inner)
	}
	if flipHashRe.MatchString(line) {
		return "degraded", nil
	}
	return "ignored", nil
}

// flipMappedRefs extracts an accepted ref group's inner text from a
// checkbox line: the trailing `(refs)` group first — the #633
// convention, a tail shape always outranks a head shape — then the
// line-start `(#N) text` group (issue #1275), which must leave at
// least one more word on the line, the criterion's own text. ok false
// means no compliant group in either position.
func flipMappedRefs(line string) (string, bool) {
	if tail := flipTailRe.FindStringSubmatch(line); tail != nil && flipRefsRe.MatchString(tail[2]) {
		return tail[2], true
	}
	if head := flipHeadRe.FindStringSubmatch(line); head != nil {
		return head[1], true
	}
	return "", false
}

// flipParseRefs turns an accepted group's inner text — `#401, #402` —
// into the parsed refs. flipMappedRefs shape-checks the inner text on
// accept, so a parse failure here never rides a mapped verdict.
func flipParseRefs(inner string) []int {
	var refs []int
	for _, part := range strings.Split(inner, ", ") {
		n, err := strconv.Atoi(strings.TrimPrefix(part, "#"))
		if err != nil {
			return nil
		}
		refs = append(refs, n)
	}
	return refs
}

// flipChecked turns an unchecked box into a checked one in place: the
// first [ in a box line is the checkbox by construction, so the splice
// is byte-preserving.
func flipChecked(line string) string {
	open := strings.Index(line, "[")
	if open < 0 || open+2 > len(line) {
		return line
	}
	return line[:open+1] + "x" + line[open+2:]
}

// respondFlip flips tracked parents' acceptance-criterion checkboxes
// whose referenced sub-issues are all closed (issues #629, #633). One
// discovery list per pass finds the tracked parents — open issues whose
// bodies carry mapped box lines ending in a `(refs)` group — then each
// matched parent gets one sub_issues read; a line flips `- [ ]` →
// `- [x]` only when every ref it names is closed, a ref the response
// does not list counts as not-closed (logged once per pass), and the
// whole parent is rewritten in a single body edit via a staged temp
// file (fresh body read, re-parse, splice — the resume.go discipline).
// Unmapped lines stay untouched, a degraded-looking line is logged and
// skipped, and no failure here is fatal: flip claims nothing and its
// output stays in the tick's say-mix. No state is kept — a re-flip is
// a no-op because a checked box never matches the unchecked parser
// again.
func respondFlip(e *Env, repo string) string {
	var b strings.Builder
	raw, err := GhApp(e, "issue", "list", "--repo", repo, "--state", "open",
		"--limit", strconv.Itoa(listBatchMax), "--json", "number,title,labels,body")
	if err != nil {
		b.WriteString("queue: respond: could not list open queue issues — skipping the flip phase\n")
		return b.String()
	}
	var tracked []struct {
		Number int    `json:"number"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal([]byte(raw), &tracked); err != nil {
		b.WriteString("queue: respond: could not parse the open-issue list — skipping the flip phase\n")
		return b.String()
	}
	var parents []int
	for _, iss := range tracked {
		var mapped bool
		for _, line := range strings.Split(iss.Body, "\n") {
			state, _ := flipBoxState(line)
			switch state {
			case "mapped":
				mapped = true
			case "degraded":
				b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: unmapped ref line, skipping: %s\n", iss.Number, strings.TrimSpace(line)))
			}
		}
		if mapped {
			parents = append(parents, iss.Number)
		}
	}
	for _, p := range parents {
		apiOut, err := GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%d/sub_issues?per_page=100", repo, p))
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not list the sub-issues — skipping the parent this pass\n", p))
			continue
		}
		var subs []struct {
			Number int    `json:"number"`
			State  string `json:"state"`
		}
		if out := strings.TrimSpace(apiOut); out != "" {
			if err := json.Unmarshal([]byte(out), &subs); err != nil {
				b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not parse the sub-issue list — skipping the parent this pass\n", p))
				continue
			}
		}
		subState := map[int]string{}
		for _, s := range subs {
			subState[s.Number] = s.State
		}
		bodyOut, err := GhApp(e, "issue", "view", strconv.Itoa(p), "--repo", repo, "--json", "body")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not read the body — skipping the parent this pass\n", p))
			continue
		}
		var fresh struct {
			Body string `json:"body"`
		}
		if err := json.Unmarshal([]byte(bodyOut), &fresh); err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not parse the body — skipping the parent this pass\n", p))
			continue
		}
		lines := strings.Split(fresh.Body, "\n")
		flipped := 0
		loggedMiss := map[int]bool{}
		closedSeen := map[int]bool{}
		var closedRefs []int
		for i, line := range lines {
			state, refs := flipBoxState(line)
			if state != "mapped" {
				continue
			}
			all := true
			for _, r := range refs {
				st, known := subState[r]
				if !known {
					all = false
					if !loggedMiss[r] {
						loggedMiss[r] = true
						b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: ref #%d is not a sub-issue of the parent — treated as not closed\n", p, r))
					}
					continue
				}
				if st != "closed" {
					all = false
				}
			}
			if !all {
				continue
			}
			lines[i] = flipChecked(line)
			flipped++
			for _, r := range refs {
				if !closedSeen[r] {
					closedSeen[r] = true
					closedRefs = append(closedRefs, r)
				}
			}
		}
		if flipped == 0 {
			continue
		}
		tmp, err := os.CreateTemp("", "factory-flip-*.md")
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not stage the body — skipping the parent this pass\n", p))
			continue
		}
		bodyPath := tmp.Name()
		_, writeErr := tmp.WriteString(strings.Join(lines, "\n"))
		if closeErr := tmp.Close(); closeErr != nil && writeErr == nil {
			writeErr = closeErr
		}
		if writeErr != nil {
			os.Remove(bodyPath)
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not stage the body — skipping the parent this pass\n", p))
			continue
		}
		if _, err := ghFatal(e, "issue", "edit", strconv.Itoa(p), "--repo", repo, "--body-file", bodyPath); err != nil {
			os.Remove(bodyPath)
			b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: could not save the body — skipping the parent this pass\n", p))
			continue
		}
		os.Remove(bodyPath)
		names := make([]string, len(closedRefs))
		for i, r := range closedRefs {
			names[i] = "#" + strconv.Itoa(r)
		}
		b.WriteString(fmt.Sprintf("queue: respond: flip: issue #%d: flipped %d AC box(es) — %s closed\n", p, flipped, strings.Join(names, ", ")))
	}
	return b.String()
}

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
		state, sha, err := prMergeState(e, repo, n)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: PR #%s could not read the merge state — retrying on the next pass (%v)\n", n, err))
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
				if exh || done >= e.GetConflictMaxAttempts() {
					b.WriteString(fmt.Sprintf("queue: respond: PR #%s conflict attempts are exhausted for this head — needs a human\n", n))
					continue
				}
				if done == 0 {
					// A malformed count or the raw in-flight
					// sha: the first attempt's settled or lost
					// state, never relaunched (the raw sha also
					// never resolves itself by staying). This
					// stays silent: a watermarkless conflict
					// claim simply means "already handled", the
					// resting case the seen-PIR test pins.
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
			// Unsupported merge states (BLOCKED, DRAFT,
			// HAS_HOOKS, UNSTABLE owned by the CI phase, whatever
			// GitHub adds): nothing the conflicts responder can
			// act on — named so a PR idling here is diagnosable
			// from the tick log alone. CLEAN stays silent: it is
			// the resting green state between the rebase and
			// merge phases, not a skip.
			if state != "CLEAN" {
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s merge state %s is not actionable for the responder — skipping\n", n, state))
			}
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
// check runs — the conclusions ciFailingConclusions covers — skipping
// the heads already handled (ci-state.json, keyed "<pr>#:<sha>", the
// conflicts watermark dialect). A bare key records attempt 1 as
// claimed: a live session keeps the head undisturbed and a dead one
// earns the single retry, pinned "sha@1"; the "@k" tags count finished
// attempts, relaunchable while k is below QUEUE_CI_MAX_ATTEMPTS and
// pinned exhausted past it. Every skip names its reason in the tick
// log, so a PR with failing checks and no session diagnoses itself
// from the log alone (issue #1017).
func respondCI(e *Env, repo string) (*reviewTask, string, error) {
	var b strings.Builder
	prs, err := openQueuePrs(e, repo)
	if err != nil {
		b.WriteString("queue: respond: could not list open queue PRs — skipping the CI phase\n")
		return nil, b.String(), nil
	}
	for _, n := range strings.Fields(prs) {
		_, sha, err := prMergeState(e, repo, n)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: PR #%s could not read the merge state — retrying on the next pass (%v)\n", n, err))
			continue
		}
		rows, err := failingChecks(e, repo, sha)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: respond: PR #%s could not list the check runs — retrying on the next pass (%v)\n", n, err))
			continue
		}
		failing, unsupported := classifyCIChecks(rows)
		if len(failing) == 0 {
			if len(unsupported) > 0 {
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s has no CI-fixable check conclusions — %s — needs a human\n", n, strings.Join(unsupported, ", ")))
			}
			continue
		}
		key := n + "#:" + sha
		val := reviewWatermark(e.CIStateFile, key)
		max := e.GetCiMaxAttempts()
		claim := ""
		if val == "" {
			b.WriteString(fmt.Sprintf("queue: respond: PR #%s has failing CI checks — launching a CI-fix session\n", n))
			claim = sha
		} else {
			wmSha, done, exh := parseConflictWatermark(val)
			switch {
			case exh || done >= max:
				// Pinned exhausted — or a count that reached
				// the max without its pin, a settle that died
				// mid-advance: make the pin idempotent and
				// name the skip.
				if !exh {
					if rerr := reviewAdvance(e.CIStateFile, key, fmt.Sprintf("%s@%d!", wmSha, done)); rerr != nil {
						b.WriteString(fmt.Sprintf("queue: CI-fix: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", n))
					}
				}
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s CI-fix attempts are exhausted for this head — needs a human\n", n))
				continue
			case done == 0 && wmSha != sha:
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s has an unreadable CI watermark %q — needs a human\n", n, val))
				continue
			case done == 0:
				// The bare sha: attempt 1 was claimed. A live
				// session keeps the head undisturbed; a dead
				// one (crashed, timed out, or its drain was
				// killed mid-run) gets the single retry,
				// pinned "sha@1".
				if ciSessionRunning(e, repo, n) {
					b.WriteString(fmt.Sprintf("queue: respond: PR #%s CI-fix session is in flight — the head stays untouched\n", n))
					continue
				}
				if 1 >= max {
					if rerr := reviewAdvance(e.CIStateFile, key, sha+"@1!"); rerr != nil {
						b.WriteString(fmt.Sprintf("queue: CI-fix: WARNING could not pin the exhausted watermark for PR #%s — the drain continues\n", n))
					}
					b.WriteString(fmt.Sprintf("queue: respond: PR #%s CI-fix attempts are exhausted for this head — needs a human\n", n))
					continue
				}
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s CI-fix session is gone without settling — launching the retry (attempt %d of %d)\n", n, 2, max))
				claim = sha + "@1"
			default:
				b.WriteString(fmt.Sprintf("queue: respond: PR #%s still has failing CI checks — relaunching (attempt %d of %d)\n", n, done+1, max))
				claim = val
			}
		}
		t, out, err := signalLaunch(e, repo, n, "ci",
			func(head, closing string) string {
				return buildCIPrompt(e, repo, n, head, closing, sha, strings.Join(failing, "\n")+"\n")
			},
			&launchWatermark{file: e.CIStateFile, key: key, val: claim})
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

// signalLaunch claims the dedicated respond slot and prepares the
// session task for one actionable signal on PR n. On a failed prepare
// the slot is released again; with the slot busy it returns a line and
// no task — the signal retries next pass, like the review pass does.
// The announce (comment + label swap) rides the watermark claim, so a
// failed launch announces nothing and announces exactly once on
// success.
func signalLaunch(e *Env, repo, n, kind string, prompt func(head, closing string) string, wm *launchWatermark) (*reviewTask, string, error) {
	slot, dir, err := sandbox.TakeRespondSlot(e)
	if err != nil {
		return nil, "", err
	}
	if slot == nil {
		return nil, fmt.Sprintf("queue: respond: the respond slot is busy — PR #%s retries on the next pass\n", n), nil
	}
	t, out, err := prepareLaunch(e, repo, n, kind, prompt, wm, dir)
	if err != nil || t == nil {
		slot.Close()
		return nil, out, err
	}
	t.slot = slot
	if wm != nil && (t.kind == "conflicts" || t.kind == "ci") {
		t.sha, t.attempts, _ = parseConflictWatermark(wm.val)
	}
	out += announceLaunch(e, repo, t)
	return t, out, nil
}

// prMergeState reads one queue PR's merge-state status and head sha in
// a single gh call. Both values are "" when the call fails — the
// respond pass tolerates one bad PR and retries it on the next tick,
// and the error surfaces as a named skip line at every call site, so a
// PR whose merge state can never be read is diagnosable from the tick
// log alone instead of sitting silently idle.
func prMergeState(e *Env, repo, n string) (string, string, error) {
	out, err := GhApp(e, "pr", "view", n, "--repo", repo, "--json", "mergeStateStatus,headRefOid", "--jq", "[.mergeStateStatus, .headRefOid] | @tsv")
	if err != nil {
		return "", "", err
	}
	fields := strings.SplitN(strings.TrimSpace(out), "\t", 2)
	if len(fields) != 2 {
		return "", "", fmt.Errorf("unexpected merge-state output %q", out)
	}
	return fields[0], fields[1], nil
}

const jqFailingChecks = `.check_runs // [] | group_by(.name) | map(sort_by(.id) | last) | map(select(.conclusion and .conclusion != "success" and .conclusion != "neutral" and .conclusion != "skipped")) | map([(.name // "?"), (.conclusion // "?")] | @tsv) | .[]`

// The jq trim keeps, per check name, only the newest run (a re-run
// that went green must not keep reporting the stale failing run) and
// drops the rows that are not signals of a broken head: null
// conclusions (still running) and the green conclusions success,
// neutral and skipped. What survives is classified in Go.

// ciFailingConclusions is the set of check-run conclusions a CI-fix
// session can act on: plain failures plus the two the trim carries —
// cancelled (someone or something killed the run) and action_required
// (the run says it needs attention). Anything outside the set that
// survives the jq trim — stale today, whatever GitHub adds tomorrow —
// is an unsupported conclusion: a named skip, never a launch.
var ciFailingConclusions = map[string]bool{
	"failure":         true,
	"timed_out":       true,
	"startup_failure": true,
	"cancelled":       true,
	"action_required": true,
}

// failingChecks lists the check runs of one head commit that are
// neither green nor still running — name and conclusion, newest run
// per check name, one TSV row per check. The error means the listing
// call failed and the caller names the skip; the drain retries the
// read on the next tick.
func failingChecks(e *Env, repo, sha string) (string, error) {
	out, err := GhApp(e, "api", "repos/"+repo+"/commits/"+sha+"/check-runs", "--jq", jqFailingChecks)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// classifyCIChecks splits raw check-run rows (post jq, one per line:
// name TAB conclusion) into the rows a CI-fix session can act on and
// the unsupported remainder — a row whose conclusion is missing or
// outside ciFailingConclusions. The unsupported rows are never
// launched on; they surface as a named skip in the responding phase.
func classifyCIChecks(rows string) (failing, unsupported []string) {
	for _, row := range strings.Split(rows, "\n") {
		row = strings.TrimSpace(row)
		if row == "" {
			continue
		}
		fields := strings.SplitN(row, "\t", 2)
		conclusion := ""
		if len(fields) == 2 {
			conclusion = fields[1]
		}
		if conclusion == "" || !ciFailingConclusions[conclusion] {
			unsupported = append(unsupported, row)
			continue
		}
		failing = append(failing, row)
	}
	return failing, unsupported
}

// ciSessionRunning probes whether a CI-fix session is still alive for
// PR n: a live session process carries the prompt's fingerprint line
// ("running a CI-fix session for pull request #N in <repo>"), so a
// pgrep match on it means the first attempt is in flight and its
// bare-sha watermark must not be relaunched over. A pgrep that cannot
// even be resolved counts as not running — the dead-probe relaunch
// rule decides on the next tick.
func ciSessionRunning(e *Env, repo, n string) bool {
	pgrep := e.Pgrep
	if pgrep == "" {
		pgrep = "pgrep"
	}
	if !lookPath(pgrep) {
		return false
	}
	pattern := fmt.Sprintf(`running a CI-fix session for pull request #%s in %s`, n, regexp.QuoteMeta(repo))
	_, err := runOut(pgrep, "-f", pattern)
	return err == nil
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
