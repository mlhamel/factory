package queue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mlhamel/factory/internal/labelstate"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"github.com/mlhamel/factory/internal/spinner"
)

// queueModelWarn is the one say-line emitted when QUEUE_MODEL is
// unset: sessions run on the default model and costs.jsonl records an
// empty model field — visible here, the selection itself stays a
// separate decision.
const queueModelWarn = "queue: QUEUE_MODEL is unset — sessions run on the default model and are billed as such\n"

// warnModelUnset is best-effort observability for drain/review passes
// that proceed past checkout sync: it never changes what runs nor what
// model a session uses.
func warnModelUnset(e *Env, b *strings.Builder) {
	if e.Model != "" {
		return
	}
	b.WriteString(queueModelWarn)
	if e.Progress != nil {
		_, _ = io.WriteString(e.Progress, queueModelWarn)
	}
}

func Run(e *Env) (string, error) {
	if err := checkPrereqs(e); err != nil {
		// #942: the pass died before anything ran — stamp the sentinel
		// so the failed pass is visible beyond the timer's success.
		return "", runStamp(e, "", err, nil)
	}
	MigrateLegacy(e)
	repo, ok := RepoSlug(e)
	if !ok {
		dieErr := DieError{Msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
		return "", runStamp(e, "", dieErr, nil)
	}

	var b strings.Builder
	sp := new(spinner.Spinner)
	var mu sync.Mutex
	say := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		sp.Pause()
		defer sp.Resume()
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
		teeDrainLog(e, s)
	}

	lock, err := acquireDrainLock(e)
	if err != nil {
		return "", runStamp(e, repo, err, say)
	}
	if lock == nil {
		say("queue: another drain is running — skipping this pass\n")
		return b.String(), nil
	}
	defer lock.Close()
	// #1218: a limiter-red installation holds the whole pass — no
	// checkout sync, no rebase, no claim, no renders; the only API
	// spend a red pass could make is the mint every refusal already
	// refuses. The skip is said, not silent: the pass log names the
	// window.
	if hold, holdReason := limiterHoldNote(e); hold {
		say(fmt.Sprintf("queue: installation rate limited — skipping this pass (%s)\n", holdReason))
		return b.String(), nil
	}
	sp = spinner.Start("draining the queue")
	defer sp.Stop()

	out, synced := syncCheckout(e)
	say(out)
	if !synced {
		say("queue: checkout not ready — skipping this pass\n")
		return b.String(), nil
	}
	if e.Model == "" {
		say(queueModelWarn)
	}
	if e.Verbose {
		say("queue: run pass: housekeeping — rebase the open queue PRs\n")
	}
	say(rebaseOpenPrs(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — ensure the open queue PRs carry Closes #N\n")
	}
	say(ensurePrClosingRefs(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — align needs-human on the open queue PRs that declare a human handoff\n")
	}
	say(ensurePrHandoffLabels(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — reconcile the queue state labels on the repo's issues and pull requests\n")
	}
	// #907: the label reconcile runs every pass — the drain lock keeps
	// the respond watcher out of the label write path, and a quiet pass
	// (every state-labelled object already valid) writes nothing.
	say(reconcileLabelState(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — gc the conflicts ledger\n")
	}
	say(gcConflictsClaims(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — gc the CI-fix ledger\n")
	}
	say(gcCIFixClaims(e, repo))
	if e.Verbose {
		say("queue: run pass: housekeeping — reap stale claims\n")
	}
	say(reapStaleIssues(e, repo, "apply"))
	if e.Verbose {
		say("queue: run pass: housekeeping — prune orphan worktrees\n")
	}
	say(sandbox.PruneOrphanWorktrees(e))
	if e.Verbose {
		say("queue: run pass: housekeeping — prune orphan sandbox fences\n")
	}
	say(pruneOrphanFences(e))
	if e.Verbose {
		say("queue: run pass: housekeeping — lint the origin master head\n")
	}
	lintOut, lintHead := lintProbe(e)
	say(lintOut)

	if e.Verbose {
		say("queue: run pass: housekeeping — check the open queue PRs for human review input\n")
	}
	reviewTask, reviewOut, err := reviewPrepare(e, repo)
	say(reviewOut)
	if err != nil {
		return b.String(), runStamp(e, repo, err, say)
	}
	var tasks []*drainTask
	frozen := false
	if reviewTask == nil {
		// The master lint sensor gates the claim step (#666): a fresh
		// red verdict pauses new claims until a green one — review
		// passes above are untouched, and every fail-open path only
		// warns. The freeze doubles as the pass's announcement and is
		// pinned to the head the probe resolved above (lintHead).
		if line, freeze := lintFreeze(e, lintHead); line != "" {
			say(line)
			frozen = freeze
		}
		if !frozen {
			tasks, err = claimDrainTasks(e, repo, say)
			if err != nil {
				return b.String(), runStamp(e, repo, err, say)
			}
		}
	}

	sp.Stop()
	lock.Close()
	if reviewTask != nil {
		if err := runReviewTask(e, repo, reviewTask, EffectiveTimeout(e), say, sessionStream(e, 1)); err != nil {
			return b.String(), err
		}
		say("queue: review pass launched a session — skipping new issue pickup until the next pass\n")
		return b.String(), nil
	}
	if len(tasks) == 0 {
		// A frozen pass announced the pause above; the plain
		// empty-queue line would read as a contradiction. It stays for
		// a genuinely empty, unfrozen queue.
		if !frozen {
			say("queue: queue empty — nothing to drain\n")
		}
		return b.String(), nil
	}
	if err := runDrainTasks(e, repo, tasks, EffectiveTimeout(e), say, sessionStream(e, len(tasks))); err != nil {
		// A per-task site already stamped its sentinel; unstamped
		// task-origin errors (refill failures) stamp here, once.
		return b.String(), runStamp(e, repo, err, say)
	}
	return b.String(), nil
}

// RunTargeted runs one drain session for the issue the operator
// named — `factory run 42` — with the timer pass's label rule
// lifted: any open issue no live child is working can be picked up
// whatever labels it carries, and the session streams live to the
// terminal the way a --verbose single-session pass does. It holds at
// most one slot and binds only on that slot pool (exit 1 when every
// slot is busy): it never takes the drain lock — an explicit run
// proceeds while a timer pass holds it — and leaves the checkout sync,
// rebase, reap and prune housekeeping to the next scheduled pass.
// RunIssueArgError validates the targeted form of `factory run`: exactly
// one bare issue number. RunTargeted calls it before any prereq check
// and the dispatcher pre-validates with it, so a malformed argument
// keeps the context line as the first thing on stdout.
func RunIssueArgError(args []string) error {
	if len(args) != 1 || !isPRNumber(args[0]) {
		return ArgError("run", "run: expected one issue number")
	}
	return nil
}

func RunTargeted(e *Env, args []string) (string, error) {
	if err := RunIssueArgError(args); err != nil {
		return "", err
	}
	n := args[0]
	if err := checkPrereqs(e); err != nil {
		return "", err
	}
	MigrateLegacy(e)
	repo, ok := RepoSlug(e)
	if !ok {
		return "", DieError{Msg: "cannot determine the repo — set QUEUE_REPO=owner/repo"}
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

	// #1086: the targeted pickup is a claim entry like the drain and
	// the refill, so the open breaker holds it too — a targeted run
	// during the outage would spend a slot on a session that dies
	// pre-container. Nothing claimed, nothing labeled, clean exit.
	if hold, holdReason := breakerOpenNote(e); hold {
		say(fmt.Sprintf("queue: infra breaker OPEN — targeted run held (%s)\n", holdReason))
		return b.String(), nil
	}
	if hold, holdReason := limiterHoldNote(e); hold {
		say(fmt.Sprintf("queue: installation rate limited — targeted run held (%s)\n", holdReason))
		return b.String(), nil
	}

	warnModelUnset(e, &b)

	payload, err := ghFatal(e, "issue", "view", n, "--repo", repo,
		"--json", "state,title,labels,body",
		"--jq", `[.state, (.title // ""), ([.labels[].name] | join(",")), (.body // "")] | @tsv`)
	if err != nil {
		return b.String(), err
	}
	// Same @tsv normalization as resume: real `gh --jq` prints the
	// string raw, the test stub's plain jq JSON-encodes it (quotes,
	// literal \t/\n) — trim, unescape, then split.
	p := strings.TrimPrefix(strings.TrimRight(payload, "\n"), "\"")
	fields := strings.SplitN(tsvUnescape(strings.TrimSuffix(p, "\"")), "\t", 4)
	if len(fields) < 4 {
		return "", DieError{Msg: fmt.Sprintf("run: issue #%s: gh returned no body", n)}
	}
	title, body := fields[1], tsvUnescape(fields[3])
	labels := tsvUnescape(fields[2])
	hasLabel := func(want string) bool {
		for _, l := range strings.Split(labels, ",") {
			if l == want {
				return true
			}
		}
		return false
	}
	// Real gh exports state as "OPEN"/"CLOSED"; fold the case — the
	// message below would otherwise fire for every open issue.
	if !strings.EqualFold(fields[0], "open") {
		return b.String(), DieError{Msg: fmt.Sprintf("run: issue #%s is %s — only an open issue can be run", n, fields[0])}
	}
	if hasLabel(e.Labels.Working) {
		return b.String(), DieError{Msg: fmt.Sprintf("run: issue #%s is labeled %s — a live child is working it", n, e.Labels.Working)}
	}
	if body == "" {
		say(fmt.Sprintf("queue: issue #%s: body is empty — blocking for a human\n", n))
		if err := blockIssue(e, repo, n, "the issue body is empty — fill in the template, then label it "+e.Labels.Ready+" again.", ""); err != nil {
			return b.String(), err
		}
		return b.String(), DieError{Msg: fmt.Sprintf("run: issue #%s has an empty body — it is blocked for a human", n)}
	}
	// #1132: the team-mode route is a label query on the claim read —
	// the comment ledger is not read for it. An issue already labeled
	// tracker is parked here, before any slot is taken; the team-mode
	// label routes the scout, and the episode recording whichever
	// verdict also strips the label, so a later targeted run of the
	// same issue goes by the recorded outcome instead of re-scouting.
	if hasLabel(string(labelstate.LabelTracker)) {
		say(fmt.Sprintf("queue: issue #%s: team-verdict already recorded — tracker-parked for the team expansion, pickup skips it\n", n))
		return b.String(), nil
	}
	teamMode := hasLabel(string(labelstate.LabelTeamMode))
	// #1135: the integration route is another label query on the
	// claim read — the guard's arm recorded team-integrate when the
	// slice children had all landed, and the claim routes the parent
	// through the integrator (branch assembly, one PR) instead of a
	// work pass. The integration lane wins when the scout's opt-in
	// is somehow also present: an armed parent is past scouting, so
	// the scout say-line stays silent as well — one routing, one line.
	integrate := hasLabel(string(labelstate.LabelTeamIntegrate))
	if teamMode && !integrate {
		say(fmt.Sprintf("queue: issue #%s: team-mode opt-in — routing the read-only team-plan scout\n", n))
	}
	if integrate {
		say(fmt.Sprintf("queue: issue #%s: integration armed — routing the team integrator (branch assembly, one PR)\n", n))
	}

	if err := ensureOpenCodeDirs(e); err != nil {
		return b.String(), DieError{Msg: err.Error()}
	}
	taker := &sandbox.SlotTaker{E: e, Max: e.GetEffectiveMaxParallel(), Busy: map[int]bool{}}
	slot, idx, err := taker.Take()
	if err != nil {
		return b.String(), err
	}
	if slot == nil {
		return b.String(), DieError{Msg: "run: no free slot — another session holds the pool; retry once it finishes"}
	}

	dir := e.SlotWorktreePath(idx)
	stamp := time.Now().Format("20060102-150405")
	branch, baseSha, baseRef := claimBaseInfo(e)
	logbook := logbookPathFor(dir, n, stamp)
	say(fmt.Sprintf("queue: draining issue #%s\n", n))
	rescue, err := sandbox.PrepSlotForClaim(e, dir, n)
	if err != nil {
		slot.Close()
		msg := fmt.Sprintf("run: slot %d worktree %s is dirty and could not be rescued — issue #%s stays %s unclaimed: %v", idx, dir, n, e.Labels.Ready, err)
		if rescue != "" {
			msg += " — wip snapshot kept at " + rescue
		}
		return b.String(), DieError{Msg: msg}
	}
	if rescue != "" {
		say(fmt.Sprintf("queue: issue #%s: slot %d dirty worktree rescued before the claim — snapshot %s\n", n, idx, rescue))
	}
	if err := claimIssue(e, repo, n, stamp, claimContext(n, idx, dir, branch, baseSha, baseRef, EgressClaimLine(), logbook), idx, dir); err != nil {
		slot.Close()
		return b.String(), err
	}
	base := baseSha
	if base == "" {
		base = baseRef
	}
	staked, err := sandbox.AddWorktreeForClaim(e, dir, "refs/remotes/origin/"+e.EffectiveDefaultBranch(), n)
	if err != nil {
		slot.Close()
		var dirty *sandbox.DirtyWorktreeError
		if errors.As(err, &dirty) {
			note := dirtyWorkingTreeHint(dir, dirty.Status)
			if dirty.Snapshot != "" {
				note += "\nA snapshot of the uncommitted work was saved to " + dirty.Snapshot + "."
			}
			freezeClaimProgress(e, repo, claimPathFor(e, n, stamp), "blocked — "+dirty.Error())
			if err := blockIssue(e, repo, n, dirty.Error(), note); err != nil {
				return b.String(), err
			}
			if dirty.Snapshot != "" {
				say(fmt.Sprintf("queue: issue #%s blocked: %v — snapshot %s\n", n, dirty, dirty.Snapshot))
			} else {
				say(fmt.Sprintf("queue: issue #%s blocked: %v\n", n, dirty))
			}
			return b.String(), DieError{Msg: fmt.Sprintf("run: issue #%s is blocked for a human — the worktree was dirty", n)}
		}
		reason := fmt.Sprintf("queue drainer could not set up the worktree %s — %v", dir, stderrOf(err))
		freezeClaimProgress(e, repo, claimPathFor(e, n, stamp), "blocked — "+reason)
		if err := blockIssue(e, repo, n, reason, ""); err != nil {
			return b.String(), err
		}
		say(fmt.Sprintf("queue: issue #%s blocked: worktree setup failed — %v\n", n, err))
		return b.String(), DieError{Msg: fmt.Sprintf("run: issue #%s is blocked for a human — worktree setup failed: %v", n, stderrOf(err))}
	}
	if staked != "" {
		say(fmt.Sprintf("queue: issue #%s: slot %d worktree went dirty during the claim — rescued with a labeled stash and reseeded, snapshot %s\n", n, idx, staked))
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		slot.Close()
		return b.String(), DieError{Msg: err.Error()}
	}
	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.log", n, stamp))
	if e.Verbose {
		say(fmt.Sprintf("queue: run pass: issue #%s claimed — slot %d · worktree %s · log %s\n", n, idx, dir, logFile))
	}

	var stream io.Writer = os.Stdout
	if e.Progress != nil {
		stream = e.Progress
	}
	prompt := buildPrompt(e, repo, n, body, stamp)
	if integrate {
		prompt = buildIntegratorPrompt(e, repo, n, body, stamp)
	} else if teamMode {
		prompt = buildScoutPrompt(e, repo, n, body, stamp)
	}
	// #1240 hook 1: one plan consult before the work session starts;
	// its reply rides into the prompt as a clearly marked section.
	if reply := advisePlan(e, n, stamp, body, prompt, say); reply != "" {
		prompt += "\n\n" + reply + "\n"
	}
	task := &drainTask{
		slot:    slot,
		slotIdx: idx,
		dir:     dir,
		n:       n,
		body:    body,
		title:   sessionTitle(e, n, title),
		prompt:  prompt,
		stamp:   stamp,
		logFile: logFile,
		branch:  branch,
		base:    base,
		logbook: logbook,
		scout:   teamMode && !integrate,
	}
	_, err = runDrainTask(e, repo, task, EffectiveTimeout(e), say, stream)
	task.slot.Close()
	if err != nil {
		return b.String(), err
	}
	return b.String(), nil
}

// sessionStream is the terminal sink for a launched session's live
// stdout/stderr, or nil when the session is log-only: only a --verbose
// run with exactly one session in the pass streams — parallel sessions
// would interleave unreadably, timer-driven passes run detached, and
// every session keeps writing its full transcript to the log either
// way.
func sessionStream(e *Env, n int) io.Writer {
	if !e.Verbose || n != 1 {
		return nil
	}
	if e.Progress == nil {
		return os.Stdout
	}
	return e.Progress
}

type drainTask struct {
	slot    *os.File
	slotIdx int
	dir     string
	n       string
	body    string
	title   string
	prompt  string
	stamp   string
	logFile string
	branch  string
	base    string
	logbook string
	scout   bool
	// #1241: the escalated redemption pass rides the advisor pair —
	// claimNextTask sets it when the claim-time gate saw a tallied
	// issue with a live escalation marker.
	escalated bool
}

func claimDrainTasks(e *Env, repo string, say func(string)) ([]*drainTask, error) {
	// #1086: the infra breaker holds every claim while open — the
	// pause is repo-wide (this drain claim, the slot refill and the
	// targeted pickup each hold at their own gate) and nothing is
	// labeled: a launcher death pauses the press instead of parking
	// issues it never ran.
	// The hold returns the empty shape Run reads as an empty queue,
	// with the recorded reason for the hold said once here.
	if hold, holdReason := breakerOpenNote(e); hold {
		say(fmt.Sprintf("queue: infra breaker OPEN — holding all claims (%s)\n", holdReason))
		// #1087: the hold pass still advances the probe schedule —
		// a due probe asks the substrate once, claims nothing, and
		// a yes closes the record so the next pass drains without
		// any relabel. This pass stands held either way.
		breakerProbeTick(e, say)
		return nil, nil
	}
	// Pre-create the opencode startup dirs before any claim (#254): a
	// pre-create failure must die here, loudly and without claiming, not
	// orphan a freshly claimed issue with a session log that will never
	// exist. SessionRun still ensures right before exec.
	if err := ensureOpenCodeDirs(e); err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	// Same pre-claim discipline for the sandbox knob: an unsupported
	// QUEUE_SANDBOX dies before any issue is claimed, and SessionRun
	// validates again right before exec.
	if err := sandboxValidate(e.Sandbox); err != nil {
		return nil, err
	}
	// Preflight the sandbox before claiming (#646): with QUEUE_SANDBOX
	// set, the same checks `sandbox check` runs gate the pass the way
	// the knob validation does — a broken sandbox aborts the pass with
	// the report logged and nothing claimed, instead of claiming into
	// sessions that die seconds into docker setup. The report is said
	// on both outcomes so the drain log always carries what was tested.
	if e.Sandbox != "" {
		report, err := SandboxCheck(e, false)
		say(report)
		if err != nil {
			return nil, err
		}
		// #1087: substrate preflight at claim entry — the #646 report
		// above proves the sandbox plumbing answers; the canary asks
		// the one question it cannot: can the daemon still start a
		// fence network? A refusal fails the pass closed: nothing
		// claimed, no label moves, and the breaker opens with the
		// reason so the probe schedule takes over from the hold.
		if err := breakerPreflight(e, say); err != nil {
			return nil, err
		}
	}
	taker := &sandbox.SlotTaker{E: e, Max: e.GetEffectiveMaxParallel(), Busy: map[int]bool{}}
	var tasks []*drainTask
	for {
		slot, idx, err := taker.Take()
		if err != nil {
			return tasks, err
		}
		if slot == nil {
			if first, err := firstReadyIssue(e, repo, say); err == nil && first != "" {
				say("queue: no free slot — skipping new issue pickup until the next pass\n")
				if e.Verbose {
					say(fmt.Sprintf("queue: run pass: issue #%s is ready and waiting — the next pass picks it up\n", first))
				}
			}
			break
		}
		taker.MarkUsed(idx)

		task, blocked, err := claimNextTask(e, repo, say, slot, idx)
		if err != nil {
			slot.Close()
			return tasks, err
		}
		if task == nil {
			slot.Close()
			if blocked {
				// claim-phase block (say + blockIssue already
				// ran): the pool, not the taken slot, decides
				// whether pickup keeps going.
				continue
			}
			if e.Verbose {
				say(fmt.Sprintf("queue: run pass: slot %d — no agent-ready issue left, pickup ends\n", idx))
			}
			break
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

// claimNextTask claims the next agent-ready issue onto an already-taken
// slot (caller owns slot). It never closes the slot: a claimed task
// carries it open, and the caller closes it on (nil task) or error.
//
//   - (nil, false, nil) — nothing agent-ready left: the scan came up
//     empty, or dependency-aware pickup holds back every candidate
//     (#815) and the pass ends quietly.
//   - (nil, false, err) — a plain, non-blocking error: the ready-issue
//     scan (candidates or blocker states), the issue body read, the
//     claim or the log-dir pre-create failed and the pass surfaces it.
//   - (nil, true, nil) — this slot yields its round while the pool
//     keeps pickup going: the issue was claim-phase blocked for a
//     human (empty body, dirty worktree or worktree-setup failure —
//     the say + blockIssue already ran), its worktree could not be
//     rescued before the claim (nothing was claimed; the issue stays
//     agent-ready), or the unproductive gate parked it for a human
//     (the guarded diagnosis comment + relabel already ran, #919).
//   - (nil, true, err) — that claim-phase blockIssue write or the
//     unproductive park write itself failed.
func claimNextTask(e *Env, repo string, say func(string), slot *os.File, idx int) (task *drainTask, blocked bool, err error) {
	// #1086: slot refill inherits the breaker hold — claimRefillTask
	// lands here, so a freed slot refills nothing while the breaker is
	// open, and the plain (nil, false, nil) shape keeps the
	// empty-queue contract for the caller.
	if hold, holdReason := breakerOpenNote(e); hold {
		say(fmt.Sprintf("queue: slot refill held — infra breaker OPEN (%s)\n", holdReason))
		return nil, false, nil
	}
	n, err := firstReadyIssue(e, repo, say)
	if err != nil {
		return nil, false, err
	}
	if n == "" {
		return nil, false, nil
	}
	say(fmt.Sprintf("queue: draining issue #%s\n", n))

	payload, err := ghFatal(e, "issue", "view", n, "--repo", repo,
		"--json", "body,title,labels",
		"--jq", `[(.body // ""), (.title // ""), ([.labels[]?.name] | join(","))] | @tsv`)
	if err != nil {
		return nil, false, err
	}
	// Same @tsv normalization as resume and the targeted claim read:
	// real `gh --jq` prints the string raw, the test stub's plain jq
	// JSON-encodes it (quotes, literal \t/\n) — trim, unescape, then
	// split. `labels[]?` keeps object fixtures without a labels key
	// readable, and a short payload pads to empty fields so an
	// unreadable read still takes the empty-body block below.
	p := strings.TrimPrefix(strings.TrimRight(payload, "\n"), "\"")
	fields := strings.SplitN(tsvUnescape(strings.TrimSuffix(p, "\"")), "\t", 3)
	for len(fields) < 3 {
		fields = append(fields, "")
	}
	title, body := fields[1], tsvUnescape(fields[0])
	labels := tsvUnescape(fields[2])
	hasLabel := func(want string) bool {
		for _, l := range strings.Split(labels, ",") {
			if l == want {
				return true
			}
		}
		return false
	}
	if body == "" {
		say(fmt.Sprintf("queue: issue #%s: body is empty — blocking for a human\n", n))
		if err := blockIssue(e, repo, n, "the issue body is empty — fill in the template, then label it "+e.Labels.Ready+" again.", ""); err != nil {
			return nil, true, err
		}
		return nil, true, nil
	}
	// #1132: the team-mode route is a label query on the claim read,
	// the same query the targeted claim read runs — the comment ledger
	// is not read for it. The graphql scan already skips
	// tracker-parked issues (a recorded team-verdict), so the
	// team-mode label is the only routing signal here; the strip is
	// the episode's, on whichever verdict it records, and a recorded
	// fallback lands right back here on the ordinary drain.
	teamMode := hasLabel(string(labelstate.LabelTeamMode))
	// #1135: same integration routing as the targeted claim — the
	// arm's team-integrate label routes the branch-assembly session
	// and wins over a lingering team-mode opt-in; the scout line
	// stays silent when it loses, one routing one line.
	integrate := hasLabel(string(labelstate.LabelTeamIntegrate))
	if teamMode && !integrate {
		say(fmt.Sprintf("queue: issue #%s: team-mode opt-in — routing the read-only team-plan scout\n", n))
	}
	if integrate {
		say(fmt.Sprintf("queue: issue #%s: integration armed — routing the team integrator (branch assembly, one PR)\n", n))
	}
	// #919: before any slot prep, the unproductive gate decides
	// whether this claim round proceeds at all. A tallied issue
	// parks here — one guarded diagnosis comment, then the relabel
	// to needs-human — and an already-parked issue found agent-ready
	// again reads as the human's re-arm: the tally drops and the
	// claim runs fresh.
	parked, escalated, gerr := unproductiveGate(e, repo, n, body, say)
	if gerr != nil {
		return nil, true, gerr
	}
	if parked {
		return nil, true, nil
	}
	dir := e.SlotWorktreePath(idx)
	stamp := time.Now().Format("20060102-150405")
	branch, baseSha, baseRef := claimBaseInfo(e)
	logbook := logbookPathFor(dir, n, stamp)
	rescue, err := sandbox.PrepSlotForClaim(e, dir, n)
	if err != nil {
		skipped := fmt.Sprintf("queue: issue #%s skipped: slot %d worktree %s is dirty and could not be rescued — the issue stays %s: %v", n, idx, dir, e.Labels.Ready, err)
		if rescue != "" {
			skipped += " — wip snapshot kept at " + rescue
		}
		say(skipped + "\n")
		return nil, true, nil
	}
	if rescue != "" {
		say(fmt.Sprintf("queue: issue #%s: slot %d dirty worktree rescued before the claim — snapshot %s\n", n, idx, rescue))
	}
	if err := claimIssue(e, repo, n, stamp, claimContext(n, idx, dir, branch, baseSha, baseRef, EgressClaimLine(), logbook), idx, dir); err != nil {
		return nil, false, err
	}
	base := baseSha
	if base == "" {
		base = baseRef
	}
	staked, err := sandbox.AddWorktreeForClaim(e, dir, "refs/remotes/origin/"+e.EffectiveDefaultBranch(), n)
	if err != nil {
		var dirty *sandbox.DirtyWorktreeError
		if errors.As(err, &dirty) {
			note := dirtyWorkingTreeHint(dir, dirty.Status)
			if dirty.Snapshot != "" {
				note += "\nA snapshot of the uncommitted work was saved to " + dirty.Snapshot + "."
			}
			freezeClaimProgress(e, repo, claimPathFor(e, n, stamp), "blocked — "+dirty.Error())
			if berr := blockIssue(e, repo, n, dirty.Error(), note); berr != nil {
				return nil, true, berr
			}
			if dirty.Snapshot != "" {
				say(fmt.Sprintf("queue: issue #%s blocked: %v — snapshot %s\n", n, dirty, dirty.Snapshot))
			} else {
				say(fmt.Sprintf("queue: issue #%s blocked: %v\n", n, dirty))
			}
			return nil, true, nil
		}
		reason := fmt.Sprintf("queue drainer could not set up the worktree %s — %v", dir, stderrOf(err))
		freezeClaimProgress(e, repo, claimPathFor(e, n, stamp), "blocked — "+reason)
		if berr := blockIssue(e, repo, n, reason, ""); berr != nil {
			return nil, true, berr
		}
		say(fmt.Sprintf("queue: issue #%s blocked: worktree setup failed — %v\n", n, err))
		return nil, true, nil
	}
	if staked != "" {
		say(fmt.Sprintf("queue: issue #%s: slot %d worktree went dirty during the claim — rescued with a labeled stash and reseeded, snapshot %s\n", n, idx, staked))
	}
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return nil, false, DieError{Msg: err.Error()}
	}
	logFile := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s.log", n, stamp))
	if e.Verbose {
		say(fmt.Sprintf("queue: run pass: issue #%s claimed — slot %d · worktree %s · log %s\n", n, idx, dir, logFile))
	}
	prompt := buildPrompt(e, repo, n, body, stamp)
	if integrate {
		prompt = buildIntegratorPrompt(e, repo, n, body, stamp)
	} else if teamMode {
		prompt = buildScoutPrompt(e, repo, n, body, stamp)
	}
	// #1240 hook 1: one plan consult before the work session starts;
	// its reply rides into the prompt as a clearly marked section.
	if reply := advisePlan(e, n, stamp, body, prompt, say); reply != "" {
		prompt += "\n\n" + reply + "\n"
	}
	return &drainTask{
		slot:      slot,
		slotIdx:   idx,
		dir:       dir,
		n:         n,
		body:      body,
		title:     sessionTitle(e, n, title),
		prompt:    prompt,
		stamp:     stamp,
		logFile:   logFile,
		branch:    branch,
		base:      base,
		logbook:   logbook,
		scout:     teamMode && !integrate,
		escalated: escalated,
	}, false, nil
}

// firstReadyIssue returns the number of the next issue the drainer may
// claim, or "" when there is nothing to claim. One graphql round-trip
// scans two open label collections oldest-first with their bodies —
// agent-ready and, since #862, agent-blocked (both CREATED_AT ASC —
// #615: claim #610 before #597 when all are ready) — merged into one
// number-ASC walk; as long as no candidate body carries a "Blocked by
// #N" phrase (ParseBlockedBy — the single shared parser) the oldest
// candidate claims, exactly the pre-#815 behavior. When blockers
// appear, a second round-trip resolves their states and the walk
// claims the first candidate whose blockers are all resolved, one
// say-line per held candidate so the pass log shows why the queue's
// head stayed behind:
//
//	queue: issue #42 skipped — blocked by open #44
//	queue: issue #42 skipped — blocker #44 state unknown — treated as open
//
// The walk also maintains the blocked label (#862): a held candidate
// still on ready parks on agent-blocked —
//
//	queue: issue #42 held — relabeled agent-blocked
//
// — while a held candidate already on it skips relabel-free, so no
// pass lines up churn; when a parked candidate's blockers all land it
// arms back to ready and claims the same pass —
//
//	queue: issue #42 unblocked — relabeled agent-ready
//
// A blocker that resolves to nothing at all counts as open (fail
// closed) — every cited issue stays a hard gate until it is verifiably
// landed. A failed relabel never fails the scan: a park failure keeps
// the candidate held, an arm-back failure skips that claim for the
// pass. When every candidate is held the scan returns "" and the pass
// ends in the nothing-left lane, quietly.
//
// #1041: a candidate that transiently carries the tracker label beside
// its state label is not work — the document's third collection
// (tracked:) flags those rows and the walk skips them before any
// blocker evaluation, with one line —
//
//	queue: issue #42 skipped — tracker-labeled, not queue work
func firstReadyIssue(e *Env, repo string, say func(string)) (string, error) {
	owner, name, _ := strings.Cut(repo, "/")
	page := `states: [OPEN], first: 100, orderBy: { field: CREATED_AT, direction: ASC }`
	query := fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { ready: issues(labels: [%s], %s) { nodes { number body } } blocked: issues(labels: [%s], %s) { nodes { number body } } tracked: issues(labels: [%s], %s) { nodes { number body } } gated: issues(labels: [%s], %s) { nodes { number body } } } }`,
		strconv.Quote(owner), strconv.Quote(name), strconv.Quote(e.Labels.Ready), page, strconv.Quote(e.Labels.Blocked), page, strconv.Quote(string(labelstate.LabelTracker)), page, strconv.Quote(string(labelstate.LabelHumanVerification)), page)
	raw, err := GhApp(e, "api", "graphql", "-f", "query="+query)
	if err != nil {
		return "", err
	}
	var resp ghReadyResp
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return "", fmt.Errorf("ready-issue scan: %v", err)
	}
	if len(resp.Errors) > 0 {
		msgs := make([]string, len(resp.Errors))
		for i, gqlErr := range resp.Errors {
			msgs[i] = gqlErr.Message
		}
		return "", fmt.Errorf("ready-issue scan: graphql errors[]: %s", strings.Join(msgs, "; "))
	}
	if resp.Data.Repository == nil {
		return "", errors.New("ready-issue scan: graphql response has no repository")
	}
	// Merge the two label collections into one oldest-first walk (#862):
	// issue numbers are globally monotonic, so number ASC == CREATED_AT
	// ASC across both. An issue surfaced by both collections (a relabel
	// failed mid-repair, leaving both labels on it) keeps the ready
	// origin — the claimable side. Blockers parse once per candidate.
	merged := make([]readyIssue, 0, len(resp.Data.Repository.Ready.Nodes)+len(resp.Data.Repository.Blocked.Nodes))
	mergedSeen := map[int]bool{}

	// #1041: the third collection lists every open issue carrying the
	// tracker label. By #1039 such an issue is not queue work, but one
	// can sit transiently beside agent-ready or agent-blocked (label
	// churn mid-reconcile) and surface in a claimable collection — its
	// numbers flag the walk-side skip below.
	tracked := map[int]bool{}
	for _, nd := range resp.Data.Repository.Tracked.Nodes {
		tracked[nd.Number] = true
	}

	// #1106: the fourth collection lists every open issue carrying the
	// human-verification gate. The gate is not a queue state and the
	// machine never moves it, but a triage slip can park one beside a
	// state label, so the scan flags it exactly like tracker and the
	// walk skips it before any blocker evaluation.
	gated := map[int]bool{}
	for _, nd := range resp.Data.Repository.Gated.Nodes {
		gated[nd.Number] = true
	}

	blockers := map[int]bool{}
	appendCandidates := func(nodes []readyIssue, fromBlocked bool) {
		for _, nd := range nodes {
			if mergedSeen[nd.Number] {
				continue
			}
			mergedSeen[nd.Number] = true
			nd.BlockedOrigin = fromBlocked
			nd.Tracked = tracked[nd.Number]
			nd.Gated = gated[nd.Number]
			if !nd.Tracked && !nd.Gated {
				// Tracker and gate rows skip before any
				// blocker evaluation, so their citations
				// never reach the blocker-state scan.
				nd.Blockers = ParseBlockedBy(nd.Body)
				for _, b := range nd.Blockers {
					blockers[b] = true
				}
			}
			merged = append(merged, nd)
		}
	}
	appendCandidates(resp.Data.Repository.Ready.Nodes, false)
	appendCandidates(resp.Data.Repository.Blocked.Nodes, true)
	sort.Slice(merged, func(i, j int) bool { return merged[i].Number < merged[j].Number })
	states := map[int]string{}
	if len(blockers) > 0 {
		nums := make([]int, 0, len(blockers))
		for n := range blockers {
			nums = append(nums, n)
		}
		sort.Ints(nums)
		if states, err = blockerIssueStates(e, repo, nums); err != nil {
			return "", err
		}
	}
	for _, nd := range merged {
		if nd.Gated {
			// Not work (#1106): a gate is a human's manual
			// verification, never queue work — skip before any
			// blocker evaluation, even when a triage slip left a
			// state label beside it. Never parked, never armed
			// back, never claimed.
			say(fmt.Sprintf("queue: issue #%d skipped — verification gate, not queue work\n", nd.Number))
			continue
		}
		if nd.Tracked {
			// Not work (#1041): skip before any blocker
			// evaluation — no park relabel, no arm-back, no
			// claim, and the walk keeps its number order.
			// #1133 sharpens the skip with the team guard: a
			// tracker whose ledger holds a validated team plan
			// expands it into sub-issues; a tracker holding
			// open team slices is merely spoken as the team
			// tracker it is. Either way the walk continues.
			teamTrackerGuard(e, repo, nd.Number, say)
			continue
		}
		claimable := true
		for _, b := range nd.Blockers {
			if blockerIssueResolved(states[b]) {
				continue
			}
			if states[b] == "" {
				say(fmt.Sprintf("queue: issue #%d skipped — blocker #%d state unknown — treated as open\n", nd.Number, b))
			} else {
				say(fmt.Sprintf("queue: issue #%d skipped — blocked by open #%d\n", nd.Number, b))
			}
			claimable = false
		}
		if !claimable {
			// Held and still labeled ready — the drainer owns the
			// wait state: park it on the blocked label so a future
			// pass (and `factory list`) shows the hold without
			// re-deriving it. A held issue already on the blocked
			// label needs no relabel — no per-pass churn. A relabel
			// failure never fails the scan: the candidate stays
			// held either way.
			if nd.BlockedOrigin {
				continue
			}
			if err := RelabelIssue(e, repo, strconv.Itoa(nd.Number), e.Labels.Blocked, e.Labels.Ready); err != nil {
				say(fmt.Sprintf("queue: WARNING could not relabel issue #%d to %s — the scan continues\n", nd.Number, e.Labels.Blocked))
				continue
			}
			say(fmt.Sprintf("queue: issue #%d held — relabeled %s\n", nd.Number, e.Labels.Blocked))
			continue
		}
		if nd.BlockedOrigin {
			// Its blockers all landed while it sat label-parked:
			// arm it back to ready before the claim — the winner
			// is always ready-labeled, claimIssue unchanged. A
			// failed relabel skips the claim (never claim onto a
			// both-souped issue); the next pass retries.
			if err := RelabelIssue(e, repo, strconv.Itoa(nd.Number), e.Labels.Ready, e.Labels.Blocked); err != nil {
				say(fmt.Sprintf("queue: WARNING could not relabel issue #%d to %s — skipping it\n", nd.Number, e.Labels.Ready))
				continue
			}
			say(fmt.Sprintf("queue: issue #%d unblocked — relabeled %s\n", nd.Number, e.Labels.Ready))
		}
		return strconv.Itoa(nd.Number), nil
	}
	return "", nil
}

// ghReadyResp mirrors ghTreeResp: the ready-issue scan's document
// wrapper, degraded loudly — errors[] surface (a bad label document is
// a claim-path error, never a silently empty queue). The document
// carries the ready and blocked label collections side by side (#862),
// each aliased off issues(), plus the tracker-collection numbers the
// #1041 walk skips by and the gate-collection numbers the walk skips
// by the same route (#1106).
type ghReadyResp struct {
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
	Data struct {
		Repository *struct {
			Ready   ghCandidates `json:"ready"`
			Blocked ghCandidates `json:"blocked"`
			Tracked ghCandidates `json:"tracked"`
			Gated   ghCandidates `json:"gated"`
		} `json:"repository"`
	} `json:"data"`
}

type ghCandidates struct {
	Nodes []readyIssue `json:"nodes"`
}

// readyIssue is one open candidate from the pickup scan — a ready
// issue or a held, label-parked blocked issue — with walk annotations:
// the blockers its body cited, whether it arrived through the blocked
// collection (which steers the relabel direction), whether it also
// carries the #1039 tracker label — flagged by the document's tracked
// collection so the walk skips it before any blocker evaluation (#1041):
// never parked, never armed back, never claimed — and whether it
// carries the #1106 human-verification gate, flagged identically and
// skipped ahead of the tracker check: the gate is not a state, so not
// even the tracked-parent machinery applies to it.
type readyIssue struct {
	Number        int    `json:"number"`
	Body          string `json:"body"`
	BlockedOrigin bool   `json:"-"`
	Tracked       bool   `json:"-"`
	Gated         bool   `json:"-"`
	Blockers      []int  `json:"-"`
}

// blockerIssueResolved reports a blocker the drainer may claim past:
// a CLOSED issue is landed or decided-away, and a MERGED pull request
// is landed code — the queue's edges cite PRs (the #810 → #809 "must
// land first" link) as often as issues. Anything else — an OPEN one,
// or a number whose state could not be resolved at all — keeps the
// candidate behind, fail closed.
func blockerIssueResolved(state string) bool {
	return state == "CLOSED" || state == "MERGED"
}

// blockerIssueStates resolves the state of every cited blocker in one
// graphql round-trip, through the issue alias AND the pull-request
// alias: a number only resolves as one of the two, so GitHub answers
// per-alias NOT_FOUND errors[] over the document while returning the
// resolving field's data. Those errors[] are expected — gh exits
// non-zero on them yet leaves the partial document on stdout for the
// scan to decode, so only a missing or unreadable document fails the
// scan (unlike fetchTreeWave, the errors[] shape never fails the
// walk) — and a number that resolves to neither keeps "" below, fail
// closed in the walk above.
func blockerIssueStates(e *Env, repo string, numbers []int) (map[int]string, error) {
	owner, name, _ := strings.Cut(repo, "/")
	issues := make([]string, len(numbers))
	for i, n := range numbers {
		issues[i] = fmt.Sprintf(
			`i%d: issue(number: %d) { state } p%d: pullRequest(number: %d) { state }`,
			n, n, n, n)
	}
	query := fmt.Sprintf(
		`{ repository(owner: %s, name: %s) { %s } }`,
		strconv.Quote(owner), strconv.Quote(name), strings.Join(issues, " "))
	raw, ghErr := GhApp(e, "api", "graphql", "-f", "query="+query)
	var resp ghBlockerResp
	decodeErr := json.Unmarshal([]byte(raw), &resp)
	if ghErr != nil && (decodeErr != nil || resp.Data.Repository == nil) {
		return nil, ghErr
	}
	if decodeErr != nil {
		return nil, fmt.Errorf("blocker state scan: %v", decodeErr)
	}
	if resp.Data.Repository == nil {
		return nil, errors.New("blocker state scan: graphql response has no repository")
	}
	states := make(map[int]string, len(numbers))
	for _, n := range numbers {
		states[n] = aliasBlockerState(resp.Data.Repository, "i"+strconv.Itoa(n))
		if states[n] == "" {
			states[n] = aliasBlockerState(resp.Data.Repository, "p"+strconv.Itoa(n))
		}
	}
	return states, nil
}

type ghBlockerResp struct {
	Data struct {
		Repository map[string]json.RawMessage `json:"repository"`
	} `json:"data"`
}

// aliasBlockerState reads one aliased state node: a missing or null
// alias (the unresolving side of an issue/pullRequest pair) is "".
func aliasBlockerState(repo map[string]json.RawMessage, alias string) string {
	raw, ok := repo[alias]
	if !ok || string(raw) == "null" {
		return ""
	}
	var node struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &node); err != nil {
		return ""
	}
	return strings.TrimSpace(node.State)
}

// refillMax bounds how many refill rounds a slot gets per pass: when a
// drained task ends — a `Closes #N` PR opened, or a needs-human block —
// the freed slot re-claims and drains the next agent-ready issue once:
// a bounded refill, not a loop. A refilled task never earns another
// refill; the round cap is the only bound. The pass lock is re-taken
// for each refill claim (Run released it before the sessions) and one
// drained task inherits the pass's streaming choice.
const refillMax = 1

func refillSlot(e *Env, repo string, t *drainTask, secs int, say func(string), stream io.Writer) error {
	for round := 0; round < refillMax; round++ {
		task, err := claimRefillTask(e, repo, say, t.slot, t.slotIdx)
		if err != nil {
			// A failed refill claim must not fail the pass: the
			// drained task was already handled — pickup ends.
			say(fmt.Sprintf("queue: slot %d refill: %v — pickup ends\n", t.slotIdx, err))
			return nil
		}
		if task == nil {
			// Nothing agent-ready left (or another drain holds the
			// pool) — pickup quietly ends.
			return nil
		}
		say(fmt.Sprintf("queue: slot %d refilled — draining issue #%s\n", t.slotIdx, task.n))
		if _, err := runDrainTask(e, repo, task, secs, say, stream); err != nil {
			return err
		}
	}
	return nil
}

// claimRefillTask claims the next agent-ready issue onto a freed slot,
// re-taking the pass drain lock first: the pool mutations here would
// otherwise run while Run long released the lock. A nil lock means
// another drain owns the pool — the caller treats (nil, nil) as a quiet
// end. It never closes the slot.
func claimRefillTask(e *Env, repo string, say func(string), slot *os.File, idx int) (*drainTask, error) {
	lock, err := acquireDrainLock(e)
	if err != nil {
		return nil, err
	}
	if lock == nil {
		return nil, nil
	}
	defer lock.Close()
	task, _, err := claimNextTask(e, repo, say, slot, idx)
	return task, err
}

// drainKind names the costs.jsonl sentinel recorded for a drain
// failure: a pass that died before its session could run (spawn
// failure) or a pass killed before it reached the normal outcome
// record — the wedge the timer chain reports as success (#942).
const drainKind = "drain"

// drainStamp records that sentinel. Best-effort like every cost
// record: a missing or unset cost file silently no-ops, so a wedge
// never grows teeth of its own.
func drainStamp(e *Env, repo, issue, reason string, say func(string)) {
	recordCost(e, costRecord{
		Time:    time.Now().UTC().Format(time.RFC3339),
		Repo:    repo,
		Issue:   issue,
		Kind:    drainKind,
		Outcome: "error",
		Reason:  reason,
	}, say)
}

// drainStampedError marks an error whose costs.jsonl sentinel is
// already durable (its site called drainStamp), so the aggregate
// return up through Run never re-stamps the same failure.
type drainStampedError struct{ err error }

func (e drainStampedError) Error() string { return e.err.Error() }
func (e drainStampedError) Unwrap() error { return e.err }

func wrapDrainStamped(err error) error {
	if err == nil {
		return nil
	}
	return drainStampedError{err: err}
}

// isDrainStamped reports whether the error's sentinel is already
// recorded.
func isDrainStamped(err error) bool {
	var se drainStampedError
	return errors.As(err, &se)
}

// runStamp records the run-level sentinel for an error that aborts a
// pass before (or across) its tasks — preflight deaths, claim
// failures, the aggregate of unstamped task errors. An error the
// per-task sites already stamped passes through unchanged, so one
// failure yields one sentinel.
func runStamp(e *Env, repo string, err error, say func(string)) error {
	if err == nil || isDrainStamped(err) {
		return err
	}
	drainStamp(e, repo, "", err.Error(), say)
	return err
}

func runDrainTasks(e *Env, repo string, tasks []*drainTask, secs int, say func(string), stream io.Writer) error {
	// Parallel sessions never stream: their raw transcripts would
	// interleave into unreadable noise on one terminal.
	if len(tasks) != 1 {
		stream = nil
	}
	errs := make([]error, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t *drainTask) {
			defer wg.Done()
			_, err := runDrainTask(e, repo, t, secs, say, stream)
			errs[i] = err
			if err == nil {
				errs[i] = refillSlot(e, repo, t, secs, say, stream)
			}
			t.slot.Close()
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

// runDrainTask runs one agent session for the task. A nil err is a
// completed task — the `Closes #N` PR opened, or the issue needs-human
// blocked — and the drain-loop caller may refill the freed slot either
// way, so the slot must not be closed here; the targeted run closes
// its own slot and refills nothing.
func runDrainTask(e *Env, repo string, t *drainTask, secs int, say func(string), stream io.Writer) (blocked bool, err error) {
	say(fmt.Sprintf("queue: agent session for #%s — log: %s\n", t.n, t.logFile))
	// #1241: the escalated redemption pass runs as a whole strong-model
	// session — Provider/Model swap to the advisor pair before any
	// launch (both SessionRun routes resolve the key and the -m model
	// from those two strings), and the marker is consumed here so
	// exactly one escalated pass rides per episode: the next tallied
	// claim parks normally, and consult() stops refusing once the
	// marker is gone. The swap rides a fresh env — newEnv is the
	// canonical constructor (process env + repo config + fresh caches;
	// a struct copy of the Env is not available, it carries sync.Once
	// fields). The construction re-reads only inputs unchanged since
	// dispatch, so every knob matches the claim's env — the worker
	// provider/model are the only two fields that differ.
	if t.escalated {
		copied := newEnv(e.Repo, e.RepoDir)
		copied.Provider = strings.ToLower(strings.TrimSpace(e.Advisor))
		copied.Model = strings.TrimSpace(e.AdvisorModel)
		clearEscalationMarker(e, t.n)
		if copied.Provider == "" || copied.Model == "" {
			// #1241 review fix: belt and braces behind the
			// arm-site gate — with the advisor pair missing
			// there is no strong model to hand the pass to, and
			// launching would silently ride the regular worker
			// model under an escalated-shaped claim. Fail
			// closed: needs-human, not a mis-modelled session.
			say(fmt.Sprintf("queue: issue #%s: WARNING escalated episode with no advisor pair configured — needs-human\n", t.n))
			reason := fmt.Sprintf("escalated episode could not resolve the advisor session model (%s/%s) — set the advisor provider and model, see %s", copied.Provider, copied.Model, t.logFile)
			if err := blockIssue(e, repo, t.n, reason, ""); err != nil {
				return false, err
			}
			return true, nil
		}
		say(fmt.Sprintf("queue: issue #%s: escalated episode — one strong-model pass (%s/%s)\n", t.n, copied.Provider, copied.Model))
		e = copied
	}
	sandbox.MarkSlot(t.slot, "#"+t.n)
	start := time.Now()
	rc, usage, err := SessionRun(e, t.dir, t.logFile, t.title, t.prompt, secs, stream)
	if err != nil {
		note := claimStateNote(e, t)
		reason := fmt.Sprintf("the agent session failed before finishing — %v — see %s", err, t.logFile)
		// #1033: a pass that never ran still gets its autopsy —
		// gathered best-effort from the slot checkpoint and the
		// logbook (no salvage sweep: this path returns before one
		// would run), recorded as an observed pass, and folded into
		// the block reason. The tally is not advanced: this path
		// blocks instead of requeueing, and it must not shorten the
		// road to the park threshold (#1021).
		errAutopsy := autopsyGather(e, t.n, t.dir, t.stamp, 0, "", err.Error(), t.logFile, salvageInfo{}, start)
		errClass, errEvidence := autopsyClassify(errAutopsy)
		unproductiveObserve(e, t.n, unproductivePass{
			Stamp:    t.stamp,
			Verdict:  errAutopsy.Verdict,
			LogFile:  t.logFile,
			Worktree: t.dir,
			Class:    errClass,
			Evidence: errEvidence,
		})
		// #1064: a pass that never ran still leaves its durable
		// transcript on the issue — the log when the launcher wrote
		// anything, a bounded diagnostic bundle when it did not —
		// stamped with the startup-error outcome, and the block
		// comment cites it. Best-effort: the attach warns and
		// continues when GitHub refuses it.
		att := attachPassArtifact(e, repo, t.n, t.logFile, "startup-error", t.stamp, passDiag{
			Exit:     err.Error(),
			Class:    errClass,
			Evidence: errEvidence,
		}, say)
		reason += autopsyReasonClause(errClass, errEvidence)
		say(fmt.Sprintf("queue: issue #%s failed: %s\n", t.n, reason))
		freezeClaimProgress(e, repo, claimFile(t.logFile), "blocked — "+reason)
		if berr := blockIssue(e, repo, t.n, reason, joinNotes(note, artifactNote(att))); berr != nil {
			say(fmt.Sprintf("queue: issue #%s: exit note also failed to post: %v\n", t.n, berr))
		}
		// #942: the session never ran, so no outcome record is coming —
		// stamp the wedge sentinel so status/stats can surface the
		// failed pass instead of the timer chain reporting success.
		drainStamp(e, repo, t.n, reason, say)
		return false, wrapDrainStamped(err)
	}
	if t.scout {
		// #1132: a scout pass judges, it does not work — the episode
		// re-reads the ledger, records the gate's judgment and the
		// relabel, and returns before the PR scan: no salvage, no
		// autopsy, no provenance, no PR scanning to do.
		return teamScoutEpisode(e, repo, t, usage, costSeconds(time.Since(start).Seconds()), say)
	}
	prURL, err := ghFatal(e, "pr", "list", "--repo", repo, "--state", "open",
		"--limit", "20", "--json", "body,url",
		// #884: accept every close-keyword alias GitHub's own scanner
		// honors (closes/fixes/resolves, case-insensitive, \b-anchored
		// both ends — the reClosingRef inventory in closeref.go:21), not
		// just the literal "Closes #N"; a mention like "see #N" still
		// selects nothing. The \\b pair in this raw string is the jq
		// string escape that decodes into the regex word boundary.
		"--jq", fmt.Sprintf(`.[] | select((.body // "") | test("\\b(?:close[sd]?|fix(?:es|ed)?|resolve[sd]?) #%s\\b"; "i")) | .url`, t.n))
	if err != nil {
		// #942: the scan died after the session but before the normal
		// outcome record — the pass outcome is lost without a sentinel.
		// #1064: no outcome was decided, but the session ran and its
		// transcript is still durable — attach it under the scan-error
		// outcome so the wedge is diagnosable on the issue alone. No
		// comment rides this path (the stamp records to costs.jsonl);
		// the attach's say line is the visibility.
		attachPassArtifact(e, repo, t.n, t.logFile, "scan-error", t.stamp, passDiag{Exit: err.Error()}, say)
		drainStamp(e, repo, t.n, fmt.Sprintf("the open-PR scan failed before the outcome record — %v", err), say)
		return false, wrapDrainStamped(err)
	}
	first, _, _ := strings.Cut(prURL, "\n")

	outcome := "pr"
	reason := ""
	switch {
	case rc == 124:
		outcome = "timeout"
		reason = fmt.Sprintf("timed out after %ds — see %s", secs, t.logFile)
	case rc == SessionStalledRC:
		outcome = "stalled"
		reason = StallReason(e, usage, t.logFile) + " — see " + t.logFile
	case rc != 0:
		outcome = "error"
		reason = fmt.Sprintf("session exited %d — see %s", rc, t.logFile)
	case first == "":
		outcome = "needs-human"
		reason = fmt.Sprintf("no open PR with Closes #%s — see %s", t.n, t.logFile)
	}
	// #1066: one wall-clock figure feeds both the cost record and the
	// provenance block row — the PR body's duration always agrees
	// with costs.jsonl.
	duration := costSeconds(time.Since(start).Seconds())
	recordCost(e, costRecord{
		Time:      time.Now().UTC().Format(time.RFC3339),
		Repo:      repo,
		Issue:     t.n,
		Kind:      "pass",
		Model:     e.Model,
		TokensIn:  usage.tokensIn,
		TokensOut: usage.tokensOut,
		DurationS: duration,
		Outcome:   outcome,
		Reason:    reason,
	}, say)
	if rc != SessionStalledRC {
		// A run that ended other than stalled returns the issue's
		// stall grace: the count is a per-limp-mode retry budget,
		// not a lifetime tally (#760).
		stallAttemptsDrop(e, t.n)
	}
	if first != "" {
		// #919: a pass that leaves an open PR is production — the
		// unproductive tally resets whatever else went sideways,
		// including a session that crashed after opening its PR.
		unproductiveDrop(e, t.n)
		// #1066: the session stamps its provenance on the PR it
		// left — the agent/model label pair and the body's session
		// block row (what ran, how long, what it billed). Best-
		// effort: any refusal warns and the drain continues with
		// its outcome unchanged.
		if n := prNumberOfURL(first); n > 0 {
			// The trail read keys the (t.n, t.stamp) every consult
			// hook minted under (#1242): the pass's own plan consult
			// sits beside its log; a requeue consult rides the
			// requeued-away pass's stamp, never this fresh one.
			tagSessionProvenance(e, repo, n, provenanceSessionFor(e, t.n, t.stamp, duration, usage), say)
		}
	}

	stateNote := claimStateNote(e, t)
	var note string
	var salvage salvageInfo
	var autopsy autopsyInfo
	var class, evidence string
	if rc != 0 || first == "" {
		found, info := salvageSlot(e, repo, t.n, t.dir, t.stamp, t.logFile, say)
		note = joinNotes(stateNote, found)
		salvage = info
		// #1033: the post-pass autopsy — classified from evidence
		// that already exists (slot checkpoint, salvage sweep,
		// logbook phase) while the worktree is still on disk, before
		// removeWorktreeForTask below destroys it. The success path
		// below never touches it.
		autopsy = autopsyGather(e, t.n, t.dir, t.stamp, rc, first, "", t.logFile, salvage, start)
		if (rc == 0 && first == "") || (rc != 0 && first != "") {
			// #1092: a finished pass with no PR may have parked the
			// issue deliberately — the park comment and the needs-human
			// label live on the issue, so the GitHub trail, not the
			// worktree's, is the verdict. Probe before classifying:
			// the empty-trail provider-stall rung reads a park as a
			// transport failure otherwise.
			//
			// #1280: the delivered path probes too (rc != 0 with the PR
			// open). autopsyClassify's PR rung outranks ParkStop, so a
			// parked trail under a shipped PR is still delivered — the
			// class, evidence and done comment stay byte-identical. The
			// no-PR failure shape (rc != 0 && first == "") deliberately
			// keeps its original behavior: no probe, class unchanged.
			// TestRunAgentFailsWithParkStopUnderPR and
			// TestBreakerPRShippedNeverTrips pin the two rung choices.
			autopsy.ParkStop = sessionParkStop(e, repo, t.n)
		}
		class, evidence = autopsyClassify(autopsy)
	}
	// #1064: every decided pass outcome leaves its durable transcript
	// on the issue — the session log when the runner wrote output, a
	// bounded diagnostic bundle when it did not — named with the
	// outcome, and the pass's comment cites the artifact. Best-effort:
	// a refused attach warns and the drain continues.
	att := attachPassArtifact(e, repo, t.n, t.logFile, outcome, t.stamp, passDiag{
		Exit:     fmt.Sprintf("exit %d", rc),
		Class:    class,
		Evidence: evidence,
	}, say)
	if att.Name != "" {
		note = joinNotes(note, artifactNote(att))
	}
	if err := sandbox.RemoveWorktreeForTask(e, t.dir); err != nil {
		say(fmt.Sprintf("queue: worktrees: WARNING could not remove %s (%s) — the next pass will prune it\n", t.dir, err))
	}
	if rc != 0 {
		reason := fmt.Sprintf("the agent session exited %d — see %s", rc, t.logFile)
		if rc == 124 {
			reason = fmt.Sprintf("the agent session timed out after %ds — see %s", secs, t.logFile)
		}
		exitReason := reason
		// #1033: the classification rides on every verdict below —
		// the freeze files, the requeue comments and the plain block
		// reason all name the class and its evidence.
		reason += autopsyReasonClause(class, evidence)
		// #1086: the infra-breaker trip check precedes every per-issue
		// verdict: exit 3 with a near-empty log and a seconds-long pass
		// is a pre-container launcher death, not an agent failure —
		// the pass requeues to Ready (never needs-human) and opens the
		// breaker, and the next claim holds repo-wide until the probe
		// sibling closes the breaker. The tally is skipped with it:
		// this branch returns before unproductiveAdvance below, so
		// the tripping pass is the breaker's evidence, not the
		// issue's resume. The outcome record, artifact attach and
		// autopsy above already rendered — the trail stays durable.
		if why := breakerTripVerdict(e, rc, t.logFile, time.Since(start), first != ""); why != "" {
			infraReason := "infra failure: " + why + autopsyReasonClause(class, evidence)
			say(fmt.Sprintf("queue: issue #%s failed: %s\n", t.n, infraReason))
			// The record's state at entry splits first tripper from
			// co-victim: the trip verdict keys on raw evidence, so
			// every matching pass of one outage re-enters here. The
			// first tripper opens the record and posts the episode's
			// ONE alert; a co-victim requeues silently — relabel
			// only, no requeue note, no alert (#1088: exactly one
			// comment per outage episode).
			wasOpen := breakerOpen(e)
			if terr := breakerTrip(e, infraReason); terr != nil {
				say(fmt.Sprintf("queue: infra breaker: WARNING could not record the open state (%v) — the next matching pass re-trips\n", terr))
			}
			if tail := query("tail", "-n", "20", t.logFile); tail != "" {
				say(colorizeLogText(tail, e.HUD) + "\n")
			}
			freezeClaimProgress(e, repo, claimFile(t.logFile), "requeued — "+infraReason)
			if wasOpen {
				say(fmt.Sprintf("queue: infra breaker OPEN — issue #%s requeued under the existing hold\n", t.n))
				if rerr := RelabelIssue(e, repo, t.n, e.Labels.Ready, e.Labels.Working); rerr != nil {
					return false, rerr
				}
				return true, nil
			}
			say(fmt.Sprintf("queue: infra breaker OPEN — tripped by issue #%s\n", t.n))
			postInfraOutageAlert(e, repo, t.n, infraReason, say)
			if rerr := requeueIssue(e, repo, t.n, infraReason, note); rerr != nil {
				return false, rerr
			}
			return true, nil
		}
		if rc == SessionStalledRC {
			// A stall is retried, not parked — the drain
			// requeues the issue until stall_max_attempts
			// burns out, then hands it to a human with the
			// stall named (#760). The killed session's
			// salvage (the pushed WIP branch or the patch
			// artifact, in `note`) rides along either way.
			count, ok := stallAttemptsAdvance(e, t.n)
			say(fmt.Sprintf("queue: issue #%s failed: %s — stall attempt %d\n", t.n, StallReason(e, usage, t.logFile), count))
			if tail := query("tail", "-n", "20", t.logFile); tail != "" {
				say(colorizeLogText(tail, e.HUD) + "\n")
			}
			if ok && count < e.GetStallMaxAttempts() {
				stallReason := StallReason(e, usage, t.logFile) + fmt.Sprintf(" (stall attempt %d of %d)", count, e.GetStallMaxAttempts()) + " — see " + t.logFile
				say(fmt.Sprintf("queue: issue #%s stalls under the cap — requeued for a fresh session\n", t.n))
				freezeClaimProgress(e, repo, claimFile(t.logFile), "requeued — "+stallReason)
				if err := requeueIssue(e, repo, t.n, stallReason, note); err != nil {
					return false, err
				}
				return true, nil
			}
			if !ok {
				say(fmt.Sprintf("queue: issue #%s: WARNING could not record the stall attempt — fail-closed to needs-human\n", t.n))
			}
			stallReason := StallReason(e, usage, t.logFile) + " — see " + t.logFile
			freezeClaimProgress(e, repo, claimFile(t.logFile), "blocked — "+stallReason)
			if err := blockIssue(e, repo, t.n, stallReason, note); err != nil {
				return false, err
			}
			teamAutopsyPark(e, repo, t.n, t.body, class, evidence, say)
			return true, nil
		}
		// #1276: an exit or a timeout that still ships the issue's
		// "Closes #N" pull request is a delivered pass, not an
		// unproductive one — the PR is open on GitHub awaiting
		// review and CI, so the pass records done with the PR and
		// what remains cited, and review.go's own pass owns the
		// labels. The breaker skipped this exit (an open PR never
		// trips it) and the stall rung requeued ahead of it (rc 125
		// still requeues, #760).
		if first != "" {
			say(fmt.Sprintf("queue: issue #%s done: %s — %s; %s\n", t.n, first, exitReason, pendingReviewNote))
			freezeClaimProgress(e, repo, claimFile(t.logFile), "finished — "+first)
			if err := doneIssue(e, repo, t.n, first, joinNotes(note, evidence)); err != nil {
				return false, err
			}
			return false, nil
		}
		say(fmt.Sprintf("queue: issue #%s failed: %s\n", t.n, reason))
		if tail := query("tail", "-n", "20", t.logFile); tail != "" {
			say(colorizeLogText(tail, e.HUD) + "\n")
		}
		// #919: an exit or a timeout with no open PR is an
		// unproductive pass. The tally decides between one more
		// requeue and parking the issue on the next claim attempt;
		// on the under-threshold pass the pass first reads its own
		// transcript and blocks on a named session error instead,
		// when the log carries one (#952).
		// A failed tally write falls through to the plain block —
		// an untrackable pass must not requeue forever. A session
		// that crashed but did open a PR is production, not
		// unproductive: the drop above already removed the tally and
		// the advance below is skipped, so nothing is recorded and
		// the plain block keeps its legacy shape.
		verdict := fmt.Sprintf("exit %d", rc)
		if rc == 124 {
			verdict = "timeout"
		}
		count, ok := 0, false
		if first == "" {
			count, ok = unproductiveAdvance(e, t.n, unproductivePass{
				Stamp:    t.stamp,
				Verdict:  verdict,
				LogFile:  t.logFile,
				Worktree: t.dir,
				Branch:   salvage.Branch,
				Artifact: salvage.Artifact,
				Files:    salvage.Files,
				Class:    class,
				Evidence: evidence,
			})
		}
		if ok {
			if count < unproductiveMaxAttempts {
				// #952: the first unproductive pass diagnoses
				// itself before the session is recycled: when
				// the transcript carries an opencode error
				// event, the pass blocks needs-human on that
				// named verdict instead of requeueing to hit
				// the same wall with a fresh session. Best
				// effort — a missing, unreadable or error-free
				// log keeps the plain requeue below; the cap
				// pass above keeps its deferred-park shape, so
				// the next claim attempt parks the issue
				// exactly as before. The tally stands at this
				// count: a human re-approval re-enters the
				// episode with one unproductive pass still
				// against its budget.
				if found := sessionLogError(t.logFile); found != "" {
					diagnosisReason := fmt.Sprintf("%s: %s%s — see %s", verdict, found, autopsyReasonClause(class, evidence), t.logFile)
					say(fmt.Sprintf("queue: issue #%s: unproductive pass %d of %d — the session log reports %s; blocked for a human instead of requeued\n", t.n, count, unproductiveMaxAttempts, found))
					freezeClaimProgress(e, repo, claimFile(t.logFile), "blocked — "+diagnosisReason)
					if err := blockIssue(e, repo, t.n, diagnosisReason, note); err != nil {
						return false, err
					}
					teamAutopsyPark(e, repo, t.n, t.body, class, evidence, say)
					return true, nil
				}
				say(fmt.Sprintf("queue: issue #%s: unproductive pass %d of %d — requeued for a fresh session\n", t.n, count, unproductiveMaxAttempts))
				freezeClaimProgress(e, repo, claimFile(t.logFile), "requeued — "+reason)
				// #1240 hook 2: one consult on the repeated-error
				// evidence before the fresh requeue; its reply rides
				// the requeue note so the next pass reads it on the
				// issue. Evidence is the bounded tail of the session
				// log — never the whole transcript.
				noteWithAdvice := note
				if reply := adviseRequeue(e, t.n, t.stamp, reason, consultFileTail(t.logFile, consultEvidenceMaxBytes), say); reply != "" {
					if noteWithAdvice != "" {
						noteWithAdvice += "\n\n"
					}
					noteWithAdvice += reply
				}
				if err := requeueIssue(e, repo, t.n, reason+fmt.Sprintf(" (unproductive pass %d of %d)", count, unproductiveMaxAttempts), noteWithAdvice); err != nil {
					return false, err
				}
				return true, nil
			}
			// #1241 stop rule: before the plain
			// requeue, the advisory ledger decides whether
			// this episode escalates to the strong model. A
			// strike is one applied advisor plan that failed
			// to change an outcome; the freshest applied plan
			// is still under judgment (it rode this pass in),
			// so observed contradictions are applied−1. The
			// marker turns the next tallied claim into one
			// escalated redemption pass instead of the park and
			// consult() refuses everything in between; a
			// threshold of zero keeps the rule off, and a
			// ledger read failure degrades to never escalating.
			escStrikes, escalate := consultEscalationArmed(e, t.n)
			if escalate && !consultEscalationPossible(e) {
				// #1241 review fix: arming is an advisor act —
				// with the advisor provider or its model gone
				// the marker would steer a regular worker pass
				// as if it were the strong model, so the rule
				// stays off and the tallied claim parks.
				escalate = false
			}
			if escalate && !consultRedemptionAvailable(e, t.n) {
				// #1241 review fix: the arm decision re-fires on
				// every tallied requeue off the advisory ledger,
				// so the episode's redemption cap
				// (advisor_redemptions) is what keeps the park —
				// the human escape — reachable when the advisor
				// keeps contradicting.
				escalate = false
			}
			if escalate {
				writeEscalationMarker(e, t.n, t.stamp, escStrikes, e.GetAdvisorStrikes(), say)
				// writeEscalationMarker reports nothing, so the
				// redemption is spent only after the marker is
				// verified on disk; a denied redemption parks
				// this episode instead of promising a strong
				// model the queue cannot name.
				if !escalationMarkerExists(e, t.n) || !unproductiveGrantRedemption(e, t.n) {
					say(fmt.Sprintf("queue: issue #%s: WARNING could not record the advisor escalation — parking instead\n", t.n))
					escalate = false
				}
			}
			escNote := note
			nextClaim := "the next claim attempt parks it"
			if escalate {
				say(fmt.Sprintf("queue: issue #%s: %d applied advisor plans failed to change the outcome — escalation armed: the next tallied claim runs the strong model (%s) instead of parking; advisor consults are refused from here\n", t.n, escStrikes, consultModel(e)))
				escNote = strings.TrimSpace(note)
				if escNote != "" {
					escNote += "\n\n"
				}
				escNote += fmt.Sprintf("Advisor escalation (consult budget): %d applied advisor plans failed to change the outcome — the next tallied claim escalates this episode to the strong model instead of parking.\n", escStrikes)
				nextClaim = "the next claim escalates to the strong model instead"
			}
			// The fallback say-line keeps the pre-#1241 wording
			// exactly; only the escalated episode rewords it.
			nextClaimSay := nextClaim + " for a human"
			if escalate {
				nextClaimSay = nextClaim
			}
			say(fmt.Sprintf("queue: issue #%s: unproductive pass %d of %d — requeued; %s\n", t.n, count, unproductiveMaxAttempts, nextClaimSay))
			freezeClaimProgress(e, repo, claimFile(t.logFile), "requeued — "+reason)
			if err := requeueIssue(e, repo, t.n, reason+" ("+nextClaim+")", escNote); err != nil {
				return false, err
			}
			return true, nil
		}
		// #1086: (0,false) is the breaker's hold, not a failed tally
		// write — the guard inside unproductiveAdvance returns the
		// same shape on exactly this gate. The pass that tripped the
		// breaker returns earlier, but a claimed sibling can finish
		// unproductive into the open hold: the trip owns the episode
		// and the tally stands frozen, so the pass requeues for a
		// fresh session exactly like a plain under-cap pass instead
		// of parking needs-human on a verdict the breaker never
		// blamed it for. An unwritable tally does not pass this gate
		// and keeps the fail-closed block below.
		if first == "" && unproductiveEnabled(e) && breakerOpen(e) {
			say(fmt.Sprintf("queue: issue #%s: unproductive tally frozen — infra breaker open; requeued for a fresh session\n", t.n))
			freezeClaimProgress(e, repo, claimFile(t.logFile), "requeued — "+reason)
			if err := requeueIssue(e, repo, t.n, reason+" (unproductive tally frozen — infra breaker open)", note); err != nil {
				return false, err
			}
			return true, nil
		}
		if first == "" && unproductiveEnabled(e) {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not record the unproductive pass — fail-closed to needs-human\n", t.n))
		}
		freezeClaimProgress(e, repo, claimFile(t.logFile), "blocked — "+reason)
		if err := blockIssue(e, repo, t.n, reason, note); err != nil {
			return false, err
		}
		teamAutopsyPark(e, repo, t.n, t.body, class, evidence, say)
		return true, nil
	}
	if first == "" {
		reason := fmt.Sprintf("the agent session finished but no open PR with Closes #%s was found — see %s", t.n, t.logFile)
		// #1033: a no-PR finish is an observed pass — recorded with
		// its classification, but the tally is neither advanced nor
		// re-pinned (#1021: this path blocks instead of requeueing
		// and must not multiply passes toward the park threshold).
		unproductiveObserve(e, t.n, unproductivePass{
			Stamp:    t.stamp,
			Verdict:  autopsy.Verdict,
			LogFile:  t.logFile,
			Worktree: t.dir,
			Branch:   salvage.Branch,
			Artifact: salvage.Artifact,
			Files:    salvage.Files,
			Class:    class,
			Evidence: evidence,
		})
		reason += autopsyReasonClause(class, evidence)
		say(fmt.Sprintf("queue: issue #%s: %s\n", t.n, reason))
		freezeClaimProgress(e, repo, claimFile(t.logFile), "blocked — "+reason)
		if err := blockIssue(e, repo, t.n, reason, note); err != nil {
			return false, err
		}
		teamAutopsyPark(e, repo, t.n, t.body, class, evidence, say)
		return true, nil
	}
	say(fmt.Sprintf("queue: issue #%s done: %s\n", t.n, first))
	freezeClaimProgress(e, repo, claimFile(t.logFile), "finished — "+first)
	if err := doneIssue(e, repo, t.n, first, joinNotes(stateNote, artifactNote(att))); err != nil {
		return false, err
	}
	return false, nil
}

func syncCheckout(e *Env) (string, bool) {
	var b strings.Builder
	if _, err := runOut("git", "-C", e.RepoDir, "remote", "get-url", "origin"); err != nil {
		b.WriteString(fmt.Sprintf("queue: no origin remote in %s — skipping this pass\n", e.RepoDir))
		return b.String(), false
	}
	branch := e.EffectiveDefaultBranch()
	if _, err := runOut("git", "-C", e.RepoDir, "fetch", "origin"); err != nil {
		b.WriteString("queue: git fetch origin failed — skipping this pass\n")
		return b.String(), false
	}
	current, _ := runOut("git", "-C", e.RepoDir, "branch", "--show-current")
	if current == "" {
		if sha, err := runOut("git", "-C", e.RepoDir, "rev-parse", "HEAD"); err == nil && sha != "" {
			current = "detached HEAD (" + sha + ")"
		} else {
			current = "HEAD"
		}
	}
	if current != branch {
		b.WriteString(fmt.Sprintf("queue: WARNING the checkout is on %s, not %s — proceeding from origin/%s\n", current, branch, branch))
		return b.String(), true
	}
	status, _ := runOut("git", "-C", e.RepoDir, "status", "--porcelain")
	if trimmed := strings.TrimSpace(status); trimmed != "" {
		b.WriteString("queue: WARNING the checkout tree is dirty — skipping the fast-forward pull\n")
		b.WriteString(dirtyWorkingTreeHint(e.RepoDir, status))
		return b.String(), true
	}
	head, ferr := runFatal("git", "-C", e.RepoDir, "rev-parse", "HEAD")
	if ferr != nil {
		b.WriteString(fmt.Sprintf("queue: WARNING could not read the local HEAD — proceeding from origin/%s\n", branch))
		return b.String(), true
	}
	upstream, _ := runOut("git", "-C", e.RepoDir, "rev-parse", "origin/"+branch)
	if upstream != "" && head != upstream {
		if _, err := runOut("git", "-C", e.RepoDir, "pull", "--ff-only", "origin", branch); err != nil {
			b.WriteString(fmt.Sprintf("queue: WARNING fast-forward pull failed — proceeding from origin/%s\n", branch))
		}
	}
	return b.String(), true
}

func EffectiveTimeout(e *Env) int {
	secs, err := strconv.Atoi(e.GetTimeoutSeconds())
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

// sessionUsage is a finished session's best-effort token accounting.
// The zero value means the runner exposed no usable usage — extraction
// must degrade to unknown, never fail a session. stall carries the
// #1120 evidence a stall-killed run rode out (silence shape, session,
// transport probe, recovery marker); nil for every other ending.
type sessionUsage struct {
	tokensIn, tokensOut *int64
	stall               *stallRide
}

// ocStepUsage mirrors the token counts of an `opencode run --format
// json` step_finish event (verified against opencode 2.4.1, where the
// usage nests under event.part; older binaries emit it top-level).
type ocStepUsage struct {
	Input  *float64 `json:"input"`
	Output *float64 `json:"output"`
	Total  *float64 `json:"total"`
}

type ocStepEvent struct {
	Type   string       `json:"type"`
	Part   *ocStepPart  `json:"part"`
	Tokens *ocStepUsage `json:"tokens"`
}

type ocStepPart struct {
	Tokens *ocStepUsage `json:"tokens"`
}

// extractSessionUsage sums the step_finish token usage in a session
// transcript, mirroring eval/run.mjs: prefer part.tokens, fall back to
// the top level, never sum both; a total-only event counts as input.
// Only fields the runner actually reported become non-nil: a total-only
// transcript yields tokens_out nil, not a faked 0. The transcript may be
// truncated (timeout: the steps that did finish still count) or
// interlaced with stderr — malformed lines, missing files and unusable
// shapes all degrade to the zero value, and all-zero totals do too:
// opencode's top-level tokens reported 0 on every 2.4.1 run, so zeros
// are the unreliable-output signal that stays null. Counts sum as
// JSON numbers and truncate to int64 at the end — opencode emits
// integers, far below float64's exact-integer range, so a fractional
// count (if a runner ever emits one) truncates honestly rather than
// failing the session.
func extractSessionUsage(transcriptPath string) sessionUsage {
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return sessionUsage{}
	}
	var in, out float64
	var sawIn, sawOut bool
	for _, line := range strings.Split(string(data), "\n") {
		var ev ocStepEvent
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		if ev.Type != "step_finish" {
			continue
		}
		var t *ocStepUsage
		if ev.Part != nil {
			t = ev.Part.Tokens
		}
		if t == nil {
			t = ev.Tokens
		}
		if t == nil {
			continue
		}
		if t.Input != nil {
			in += *t.Input
			sawIn = true
		}
		if t.Output != nil {
			out += *t.Output
			sawOut = true
		}
		if t.Input == nil && t.Output == nil && t.Total != nil {
			in += *t.Total
			sawIn = true
		}
	}
	if (!sawIn && !sawOut) || (in <= 0 && out <= 0) {
		return sessionUsage{}
	}
	var tokIn, tokOut *int64
	if sawIn {
		v := int64(in)
		tokIn = &v
	}
	if sawOut {
		v := int64(out)
		tokOut = &v
	}
	return sessionUsage{tokensIn: tokIn, tokensOut: tokOut}
}

// ocErrorEvent mirrors the opencode error event an `opencode run
// --format json` transcript can close on: the session's terminal
// failure, with its class and the reader's message nested under
// event.error.
type ocErrorEvent struct {
	Type  string        `json:"type"`
	Error *ocErrorCause `json:"error"`
}

type ocErrorCause struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// sessionLogError extracts the first opencode error event in a session
// transcript as one quotable string — "<error.type>: <error.message>".
// #952's first-unproductive-pass diagnosis is best effort: a missing,
// unreadable or error-free transcript, and every line that parses to
// something else, all return "" and the caller keeps its regular
// routing. The transcript may be truncated (timeout: earlier events
// still count) or interlaced with stderr, so a line that fails to
// unmarshal is skipped rather than fatal — the same discipline
// extractSessionUsage applies. A typed but message-less event still
// counts: the class alone is the quoteable verdict.
func sessionLogError(transcriptPath string) string {
	data, err := os.ReadFile(transcriptPath)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		var ev ocErrorEvent
		if json.Unmarshal([]byte(strings.TrimSpace(line)), &ev) != nil {
			continue
		}
		if ev.Type != "error" || ev.Error == nil {
			continue
		}
		kind := strings.TrimSpace(ev.Error.Type)
		msg := strings.TrimSpace(ev.Error.Message)
		switch {
		case kind == "" && msg == "":
			continue
		case kind == "":
			return msg
		case msg == "":
			return kind
		default:
			return kind + ": " + msg
		}
	}
	return ""
}

// sessionParkStop recognizes the deliberate needs-human stop a
// finished session left on the issue (#1092): the park comment the
// prompts spell (starting with the clarification marker — #104,
// #919) or the needs-human label the park's relabel leaves behind.
// The park's trail lives on GitHub, not in the worktree, so a parked
// pass otherwise reads as the empty-trail shape the provider-stall
// rung mislabels. The park comment's evidence is its first content
// line past the marker line itself — a #1054-style park explains the
// stop right after the marker — and the label alone still counts,
// relabel failures at 403 lanes included. Best effort by
// construction: an unreadable thread or label inventory parks
// nothing, and the classification falls back to the worktree
// evidence.
func sessionParkStop(e *Env, repo, n string) string {
	out, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "comments", "--jq", "[.comments[].body]")
	if err != nil {
		return ""
	}
	var bodies []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &bodies); err != nil {
		return ""
	}
	for i := len(bodies) - 1; i >= 0; i-- {
		if !strings.Contains(bodies[i], clarificationMarker) {
			continue
		}
		for _, raw := range strings.Split(bodies[i], "\n") {
			line := strings.TrimSpace(raw)
			if line == clarificationMarker {
				continue
			}
			line = strings.TrimSpace(strings.TrimPrefix(line, clarificationMarker))
			if line == "" {
				continue
			}
			return autopsyClamp(line)
		}
	}
	labels, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "labels", "--jq", "[.labels[].name]")
	if err == nil {
		var names []string
		if json.Unmarshal([]byte(strings.TrimSpace(labels)), &names) == nil {
			for _, name := range names {
				if name == e.Labels.NeedsHuman {
					return "the session relabeled the issue to " + e.Labels.NeedsHuman
				}
			}
		}
	}
	return ""
}

// queueLogFileRe matches the transcripts the passes name by
// construction: `issue-<n>-<stamp>.log` from claimDrainTasks and the
// `issue-<n>-<stamp>-<kind>.log` variants the review pass writes, both
// stamped with the drainer's dashed format. Sandbox mode re-mounts the
// container transcript at exactly that file; anything else dies rather
// than guessing where the transcript lands.
var queueLogFileRe = regexp.MustCompile(`^issue-(\d+)-(\d{8}-\d{6})(?:-\w+)?\.log$`)

// sandboxValidate accepts the QUEUE_SANDBOX knob values. Empty keeps the
// host opencode path identical to the pre-knob behavior; "docker" and
// "gvisor" route sessions through docker/session-run.sh (gvisor asks the
// script for the runsc runtime, see sessionRunDocker). An unknown value
// dies at entry so a typo cannot silently fall back to the host path.
func sandboxValidate(v string) error {
	switch v {
	case "", "docker", "gvisor":
		return nil
	default:
		return DieError{Msg: fmt.Sprintf("queue: QUEUE_SANDBOX=%q is not supported (want empty, \"docker\" or \"gvisor\")", v)}
	}
}

// overrideEnv drops an inherited key from a command environment and
// appends the override. exec keeps the last duplicate, so the drop is
// what makes the override authoritative over a stray inherited QUEUE_*.
func overrideEnv(env []string, key, val string) []string {
	prefix := key + "="
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, prefix) {
			out = append(out, kv)
		}
	}
	return append(out, key+"="+val)
}

// sessionRunDocker is the QUEUE_SANDBOX=docker|gvisor fork of
// SessionRun: the session runs through docker/session-run.sh, which binds the
// container transcript at exactly logFile — the drain stamp and the log basename
// are handed over via QUEUE_DOCKER_STAMP and QUEUE_DOCKER_LOG_NAME — so
// the review loop, extractSessionUsage and attachPassArtifact see the same
// artifact the host path writes. Under QUEUE_SANDBOX=gvisor the Go side
// injects QUEUE_DOCKER_RUNTIME=runsc as the default (an explicit
// QUEUE_DOCKER_RUNTIME wins): docker runs the same hardened profile on the
// gVisor Sentry instead of runc, and a daemon that has not registered the
// runsc runtime rejects the run before any container exists. The prompt
// travels by --prompt-file
// argv from a 0600 temp file removed after the run, never inline text
// that would print into process lists. Exit codes match the host
// contract: the container `timeout` fires first and the script relays
// its 124; the drainer-side context with SIGTERM+WaitDelay stays for
// parity with the host path and as the belt for a runaway docker run.
// Script chatter (session dir, token mint, container lifecycle) goes to
// stream, the same terminal surface it reaches on the host path.
func sessionRunDocker(e *Env, dir, logFile, title, prompt string, secs int, stream io.Writer) (int, sessionUsage, error) {
	base := filepath.Base(logFile)
	parts := queueLogFileRe.FindStringSubmatch(base)
	if parts == nil {
		return 0, sessionUsage{}, DieError{Msg: fmt.Sprintf("queue: QUEUE_SANDBOX=%s requires a transcript named issue-<n>-<dashed-stamp>[-<kind>].log, got %q", e.Sandbox, base)}
	}
	script, err := sandboxDockerScript(e, e.Sandbox, os.Getenv("QUEUE_DOCKER_SCRIPT"))
	if err != nil {
		return 0, sessionUsage{}, err
	}
	// The provider branch (#859) resolves the key and composes the -m
	// model BEFORE the prompt temp file exists, so a missing or invalid
	// key stops the launch with zero side effects. The key then travels
	// in the launcher subprocess env under its standard var name —
	// session-run.sh carves it into the container name-only (docker
	// resolves the value from the script env; #860) — and QUEUE_MODEL
	// carries the composed model the script already forwards as -m.
	provider := strings.ToLower(strings.TrimSpace(e.Provider))
	var launchModel string
	var keyRes providerKeyResolution
	if provider != "" {
		var err error
		keyRes, err = resolveProviderKey(provider, e.Model)
		if err != nil {
			return 0, sessionUsage{}, DieError{Msg: err.Error()}
		}
		launchModel, err = providerLaunchModel(provider, keyRes.Model)
		if err != nil {
			return 0, sessionUsage{}, DieError{Msg: err.Error()}
		}
	}
	promptFile, err := os.CreateTemp("", "queue-prompt-*.md")
	if err != nil {
		return 0, sessionUsage{}, DieError{Msg: err.Error()}
	}
	defer os.Remove(promptFile.Name())
	if _, err := promptFile.WriteString(prompt); err != nil {
		promptFile.Close()
		return 0, sessionUsage{}, DieError{Msg: err.Error()}
	}
	if err := promptFile.Close(); err != nil {
		return 0, sessionUsage{}, DieError{Msg: err.Error()}
	}
	cmdEnv := os.Environ()
	for _, kv := range [][2]string{
		{"QUEUE_DOCKER_STAMP", parts[2]},
		{"QUEUE_DOCKER_LOG_NAME", base},
		{"QUEUE_LOG_DIR", filepath.Dir(logFile)},
		{"QUEUE_WORKTREE_DIR", e.WorktreeDir},
		{"QUEUE_REPO", e.Repo},
		{"QUEUE_REPO_DIR", e.RepoDir},
		{"QUEUE_TIMEOUT_SECONDS", strconv.Itoa(secs)},
		{"QUEUE_EGRESS_ALLOW_HOSTS", e.EgressAllowHosts},
		{"QUEUE_DOCKER_IMAGE", e.DockerImage},
	} {
		cmdEnv = overrideEnv(cmdEnv, kv[0], kv[1])
	}
	// QUEUE_SANDBOX=gvisor asks docker for the runsc runtime. Only the
	// default is injected — an explicit QUEUE_DOCKER_RUNTIME passes
	// through untouched (LookupEnv so an explicit QUEUE_DOCKER_RUNTIME=
	// is honored as set-empty, not filled with the default), and docker
	// mode stays flag-free so the daemon default runc behavior is
	// unchanged.
	if e.Sandbox == "gvisor" {
		if _, set := os.LookupEnv("QUEUE_DOCKER_RUNTIME"); !set {
			cmdEnv = overrideEnv(cmdEnv, "QUEUE_DOCKER_RUNTIME", "runsc")
		}
	}
	if provider != "" {
		// The composed model rides QUEUE_MODEL (the script forwards it
		// as -m unchanged), the provider name is an explicit contract
		// for the sandbox layer (#860), and the API key rides the
		// launcher env under its standard var — never argv, prompt or
		// transcript.
		cmdEnv = overrideEnv(cmdEnv, "QUEUE_MODEL", launchModel)
		cmdEnv = overrideEnv(cmdEnv, "QUEUE_PROVIDER", provider)
		cmdEnv = overrideEnv(cmdEnv, keyRes.EnvVar, keyRes.Key)
	} else {
		// Same model-name resolution the host path applies before "-m":
		// the cloud config-content env does NOT propagate — the container
		// never sees OPENCODE_CONFIG_CONTENT (it would leak the provider
		// settings into docker inspect, against the secrets contract).
		model := e.Model
		if model != "" && os.Getenv("OLLAMA_API_KEY") != "" && strings.HasPrefix(model, "ollama/") {
			model = resolveCloudModel(model)
		}
		if model != "" {
			cmdEnv = overrideEnv(cmdEnv, "QUEUE_MODEL", model)
		}
	}
	// #1239: the advisor rides name-only — the provider name and model
	// id for the sandbox layer's advisor carve, never a credential (the
	// advisor key is validated at dispatch time and consumed by the
	// later advisor slices; #1240 owns any key plumbing). An unset
	// advisor injects nothing: the default pass keeps today's exact
	// env assembly.
	if advisor := strings.ToLower(strings.TrimSpace(e.Advisor)); advisor != "" {
		cmdEnv = overrideEnv(cmdEnv, "QUEUE_ADVISOR", advisor)
		if strings.TrimSpace(e.AdvisorModel) != "" {
			cmdEnv = overrideEnv(cmdEnv, "QUEUE_ADVISOR_MODEL", strings.TrimSpace(e.AdvisorModel))
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	args := []string{parts[1], "--prompt-file", promptFile.Name()}
	if os.Getenv("QUEUE_DOCKER_DRY_RUN") != "" {
		args = append(args, "--dry-run")
	}
	cmd := exec.CommandContext(ctx, script, args...)
	cmd.Dir = dir
	cmd.Env = cmdEnv
	// #1074: the launcher's own stdout/stderr — sandbox setup, fence
	// network creation, gateway and proxy wiring — must survive even
	// when the drain runs passes in parallel and no stream is tailing
	// the child: a launcher that dies before docker run (rc 3, empty
	// transcript) leaves this sidecar as the only evidence. The
	// transcript .log stays pure --format json for extractSessionUsage,
	// so the tee lands on a .diag.sh sidecar next to it.
	sidecar, serr := os.OpenFile(logFile+".diag.sh", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if serr == nil {
		defer sidecar.Close()
		if stream != nil {
			stream = io.MultiWriter(stream, sidecar)
		} else {
			stream = sidecar
		}
	}
	cmd.Stdout = stream
	cmd.Stderr = stream
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	// The stall watcher (#760) tails the transcript in the
	// background and cancels ctx when the log stops showing
	// meaningful activity; cancel feeds the cmd.Cancel SIGTERM +
	// WaitDelay kill, so a stalled session dies exactly like a
	// timed-out one and Fired() distinguishes the two below. The
	// #1120 evidence (silence shape, session, transport probe) rides
	// the same watcher; the docker session store dies with the
	// container, so no recovery turn is attempted here.
	stall := startStallWatcher(ctx, logFile, time.Duration(e.GetStallSeconds())*time.Second, stallProbeTarget(e, provider), cancel)
	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			// The transcript file may not exist at all when the script
			// never started (missing docker, bad prerequisites) — leave
			// the failure on logFile so the upstream `tail -n 20` of the
			// transcript has something to show.
			if logf, ferr := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); ferr == nil {
				fmt.Fprintf(logf, "docker session: failed to run command %q: %v\n", script, runErr)
				logf.Close()
			}
		}
	}
	usage := extractSessionUsage(logFile)
	if stall.Fired() {
		ride := stall.ride()
		usage.stall = &ride
		return SessionStalledRC, usage, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, usage, nil
	}
	if runErr == nil {
		return 0, usage, nil
	}
	return exitCodeOf(runErr), usage, nil
}

// providerLaunchModel composes the -m argument for a provider-backed
// session launch (#859): a bare model rides as provider/<model>, a
// <provider>/-prefixed model rides as-is (no double prefix) and a
// foreign prefix (e.g. ollama/ under provider=anthropic) is a
// configuration misalignment that errors instead of silently launching
// another provider's model. An empty model errors naming the provider
// with the setup default suggested — never an implicit fallback.
func providerLaunchModel(provider, model string) (string, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		if suggest := providerModelDefault(provider); suggest != "" {
			return "", fmt.Errorf("%s is configured as the provider but no model is set — set model = %q in factory.toml (factory setup)", provider, suggest)
		}
		return "", fmt.Errorf("%s is configured as the provider but no model is set — set model = <model> in factory.toml (factory setup)", provider)
	}
	if strings.HasPrefix(model, provider+"/") {
		return model, nil
	}
	if slash := strings.Index(model, "/"); slash < 0 {
		return provider + "/" + model, nil
	} else if slash == 0 {
		return provider + model, nil
	}
	return "", fmt.Errorf("model %q is prefixed with a different provider than the configured one (%s) — align the two or drop the prefix", model, provider)
}

// SessionRun launches one agent session with `opencode run` and waits
// for it under the pass timeout. The session transcript (stdout+stderr)
// always goes to logFile as --format-json events (one JSON object per
// line, the same shape eval/run.mjs parses); when stream is non-nil —
// a --verbose run with exactly one session — the same bytes also
// stream to the terminal. The returned usage is best-effort: the zero
// value means the runner exposed no usable token counts.
func SessionRun(e *Env, dir, logFile, title, prompt string, secs int, stream io.Writer) (int, sessionUsage, error) {
	if err := sandboxValidate(e.Sandbox); err != nil {
		return 0, sessionUsage{}, err
	}
	if e.Sandbox == "docker" || e.Sandbox == "gvisor" {
		return sessionRunDocker(e, dir, logFile, title, prompt, secs, stream)
	}
	// The provider branch (#859) resolves the key and composes the -m
	// model BEFORE anything touches disk: a missing or invalid key must
	// stop the launch with zero side effects. Without a provider
	// configured, args and env stay exactly as before.
	provider := strings.ToLower(strings.TrimSpace(e.Provider))
	var launchModel string
	var keyRes providerKeyResolution
	if provider != "" {
		var err error
		keyRes, err = resolveProviderKey(provider, e.Model)
		if err != nil {
			return 0, sessionUsage{}, DieError{Msg: err.Error()}
		}
		launchModel, err = providerLaunchModel(provider, keyRes.Model)
		if err != nil {
			return 0, sessionUsage{}, DieError{Msg: err.Error()}
		}
	}
	if err := ensureOpenCodeDirs(e); err != nil {
		return 0, sessionUsage{}, DieError{Msg: err.Error()}
	}
	args := sessionRunBaseArgs()
	if title != "" {
		args = append(args, "--title", title)
	}
	var cmdEnv []string
	// modelFlag is the -m the original turn launched with; the
	// recovery turn re-uses it verbatim so both turns address the
	// same model (issue #1120).
	var modelFlag []string
	if provider != "" {
		// The key travels on the session environment under the
		// provider's standard env var — never argv, prompt or
		// transcript. A store-sourced key is an injection here; an
		// env-sourced key is a same-value override.
		modelFlag = []string{"-m", launchModel}
		args = append(args, modelFlag...)
		cmdEnv = overrideEnv(os.Environ(), keyRes.EnvVar, keyRes.Key)
	} else if e.Model != "" {
		if os.Getenv("OLLAMA_API_KEY") != "" && strings.HasPrefix(e.Model, "ollama/") {
			model := resolveCloudModel(e.Model)
			content, err := cloudConfigJSON(model)
			if err != nil {
				return 0, sessionUsage{}, DieError{Msg: err.Error()}
			}
			modelFlag = []string{"-m", model}
			args = append(args, modelFlag...)
			cmdEnv = cloudSubprocessEnv(string(content))
		} else {
			modelFlag = []string{"-m", e.Model}
			args = append(args, modelFlag...)
		}
	}
	// #1239: the advisor rides name-only — provider + model ids for the
	// later advisor slices and the sandbox layer's advisor carve, never
	// a credential (validated at dispatch; #1240 owns key plumbing). An
	// unset advisor changes nothing: args and env are byte-identical.
	if advisor := strings.ToLower(strings.TrimSpace(e.Advisor)); advisor != "" {
		if cmdEnv == nil {
			cmdEnv = os.Environ()
		}
		cmdEnv = overrideEnv(cmdEnv, "QUEUE_ADVISOR", advisor)
		if strings.TrimSpace(e.AdvisorModel) != "" {
			cmdEnv = overrideEnv(cmdEnv, "QUEUE_ADVISOR_MODEL", strings.TrimSpace(e.AdvisorModel))
		}
	}
	args = append(args, "--", prompt)
	launchDeadline := time.Now().Add(time.Duration(secs) * time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(secs)*time.Second)
	defer cancel()
	logf, err := os.Create(logFile)
	if err != nil {
		return 0, sessionUsage{}, DieError{Msg: err.Error()}
	}
	defer logf.Close()
	var transcript io.Writer = logf
	if stream != nil {
		transcript = io.MultiWriter(logf, stream)
	}
	cmd := exec.CommandContext(ctx, "opencode", args...)
	cmd.Dir = dir
	if cmdEnv != nil {
		cmd.Env = cmdEnv
	}
	cmd.Stdout = transcript
	cmd.Stderr = transcript
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 10 * time.Second
	// The stall watcher (#760) tails the transcript in the
	// background and cancels ctx when the log stops showing
	// meaningful activity; cancel feeds the cmd.Cancel SIGTERM +
	// WaitDelay kill, so a stalled session dies exactly like a
	// timed-out one and Fired() distinguishes the two below. The
	// #1120 evidence (silence shape, session, transport probe) rides
	// the same watcher, and the native session store survives the
	// kill — a recovery turn can try to save the pass before the
	// requeue ladder starts.
	stall := startStallWatcher(ctx, logFile, time.Duration(e.GetStallSeconds())*time.Second, stallProbeTarget(e, provider), cancel)
	runErr := cmd.Run()
	if runErr != nil {
		var exitErr *exec.ExitError
		if !errors.As(runErr, &exitErr) {
			fmt.Fprintf(logf, "timeout: failed to run command \"opencode\": %v\n", runErr)
		}
	}
	usage := extractSessionUsage(logFile)
	if stall.Fired() {
		ride := stall.ride()
		// The recovery turn is the last word on this attempt's
		// session: if it finishes, the pass is saved — the final
		// transcript re-extracted and a plain 0, no stall attempt
		// burned; if it fails, `recovered` marks the ride so the
		// verdict and the claim comment say a rescue was tried.
		usage.stall = &ride
		rc, attempted := sessionStallRecovery(e, sessionRecoveryTurn{
			dir:        dir,
			logFile:    logFile,
			transcript: transcript,
			env:        cmdEnv,
			modelFlag:  modelFlag,
			deadline:   launchDeadline,
		}, ride)
		if attempted && rc == 0 {
			return 0, extractSessionUsage(logFile), nil
		}
		if attempted {
			ride.recovered = true
			usage.stall = &ride
		}
		return SessionStalledRC, usage, nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return 124, usage, nil
	}
	if runErr == nil {
		return 0, usage, nil
	}
	return exitCodeOf(runErr), usage, nil
}

func exitCodeOf(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if code, signaled := signalExited(exitErr.ProcessState); signaled {
			return code
		}
		return exitErr.ExitCode()
	}
	return 127
}

// passArtifact is the durable GitHub artifact a pass leaves on its
// issue (#1064): the session log when it carries output, else the
// bounded diagnostic bundle. Name is the artifact name on the issue;
// Number and Issue feed the download command a citation carries; Local
// is the pass's local log path, the secondary handle (the slot — and
// the log with it — is reclaimed by the next pass).
type passArtifact struct {
	Name   string
	Number string
	Issue  string
	Local  string
	Bundle bool // true when the artifact is a diagnostic bundle, not the raw log
}

// passDiag is the bounded diagnostic content a bundle carries: the
// launcher outcome (exec error, exit code, runner-limit notice) and the
// autopsy classification when the pass gathered one. Every field is
// best-effort — empty when the pass never knew.
type passDiag struct {
	Exit     string
	Class    string
	Evidence string
}

func attachPassArtifact(e *Env, repo, n, logFile, outcome, stamp string, diag passDiag, say func(string)) passArtifact {
	// #1074: artifact names are dash-case — GitHub rejects the old
	// space-and-parenthesis spelling on attach, which dropped the
	// evidence exactly when a pass needed it on record. Prose keeps
	// its wording; only the --name values are dash-case. #1092's
	// paren-free form stays satisfied: dash-case is the stricter
	// charset of the two empirical claims.
	name, src, noun := "session-log-"+stamp+"-"+outcome, logFile, "session log"
	att := passArtifact{Issue: n, Local: logFile}
	if stat, err := os.Stat(logFile); err != nil || stat.Size() == 0 {
		name, noun = "session-diag-"+stamp+"-"+outcome, "session diagnostic"
		att.Bundle = true
		src = logFile + ".diag.md"
		if err := writeSessionDiag(src, n, outcome, stamp, logFile, e, diag); err != nil {
			say(fmt.Sprintf("queue: issue #%s: WARNING could not write the session diagnostic bundle (%s) — the drain continues\n", n, err))
			return passArtifact{}
		}
	}
	out, err := ghAppCombined(e, "issue", "artifact", "create", n, "--repo", repo,
		"--body-file", src, "--name", name)
	if err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not attach the %s as an issue artifact (%s) — the drain continues\n", n, noun, out))
		return passArtifact{}
	}
	say(fmt.Sprintf("queue: issue #%s: %s attached as artifact '%s'\n", n, noun, name))
	att.Name = name
	att.Number = artifactNumber(out)
	return att
}

// artifactNote renders the durable-artifact citation a pass's comment
// carries (#1064): the artifact is the primary handle — its name, its
// number and a download command when the attach returned one — and the
// local log path the secondary, best-effort note.
func artifactNote(att passArtifact) string {
	if att.Name == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Session transcript attached as issue artifact '%s'", att.Name)
	target := "transcript.log"
	if att.Bundle {
		target = "transcript.md"
	}
	if att.Number != "" {
		fmt.Fprintf(&b, " (#%s) — download with `gh issue artifact download %s %s -O %s`", att.Number, att.Issue, att.Number, target)
	} else {
		fmt.Fprintf(&b, " — download with `gh issue artifact download %s -O %s`", att.Issue, target)
	}
	if att.Local != "" {
		fmt.Fprintf(&b, "; the session's local log file is %s", att.Local)
	}
	return b.String()
}

// attachMaxDetail caps the bundle's free-form fields so a diagnostic
// bundle stays a fixed-field summary, never a raw log dump (#1064).
const attachMaxDetail = 4096

func attachDetail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) > attachMaxDetail {
		return s[:attachMaxDetail] + "\n… (truncated)"
	}
	return s
}

// writeSessionDiag renders the bounded diagnostic bundle for a pass
// whose session log is missing or empty (#1064): the outcome and stamp,
// the runner/model/sandbox trio, the launcher outcome, the local log
// path and its state (never created, or created but empty), and the
// autopsy classification when the pass gathered one.
func writeSessionDiag(path, n, outcome, stamp, logFile string, e *Env, diag passDiag) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Agent session diagnostic %s (%s)\n\n", stamp, outcome)
	fmt.Fprintf(&b, "- issue: #%s\n- outcome: %s — this attachment holds the pass diagnostics because the session log carried no output\n", n, outcome)
	fmt.Fprintf(&b, "- stamp: %s\n- runner: provider %s, model %s, sandbox %s\n", stamp, e.Provider, e.Model, e.Sandbox)
	logState := "exists but empty (the runner wrote no output)"
	if _, err := os.Stat(logFile); err != nil {
		logState = "missing (the runner never created it)"
	}
	fmt.Fprintf(&b, "- session log: %s — %s\n", logFile, logState)
	exit := attachDetail(diag.Exit)
	if exit == "" {
		exit = "none — the session finished without a launcher error"
	}
	fmt.Fprintf(&b, "- launcher outcome: %s\n", exit)
	if diag.Class != "" {
		fmt.Fprintf(&b, "- classification: %s — %s\n", diag.Class, attachDetail(diag.Evidence))
	}
	// #1074: the launcher's tee'd stdout/stderr — the .diag.sh sidecar
	// sessionRunDocker writes even when the drain cannot tail a stream
	// — is the only evidence a pre-docker-run death leaves behind. Its
	// tail rides in the bundle so the attachment travels off the slot.
	if raw, rerr := os.ReadFile(logFile + ".diag.sh"); rerr == nil && strings.TrimSpace(string(raw)) != "" {
		fmt.Fprintf(&b, "\n## launcher output (session-run.sh stdout/stderr)\n\n```\n%s\n```\n", attachDetail(strings.TrimRight(strings.TrimSpace(string(raw)), "\n")))
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

const salvageMaxPatch = 4 << 20

// salvageInfo is what a salvage sweep rescued from a failed session's
// slot — the pushed WIP branch, the artifact fallback, and a taste of
// the dirty paths it covered. The #919 unproductive diagnosis cites it
// per pass; an empty salvage note always rides with zero info.
type salvageInfo struct {
	Branch   string
	Artifact string
	Files    []string
}

func salvageSlot(e *Env, repo, n, dir, stamp, logFile string, say func(string)) (string, salvageInfo) {
	status, _ := runOut("git", "-C", dir, "status", "--porcelain")
	if strings.TrimSpace(status) == "" {
		return "", salvageInfo{}
	}
	dirty := unproductiveDirtyNames(status)
	say(fmt.Sprintf("queue: issue #%s: uncommitted work found in %s — salvaging before the worktree is removed\n", n, dir))
	if _, err := runOut("git", "-C", dir, "add", "-A"); err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work — git add failed (%s) — the drain continues\n", n, stderrOf(err)))
		return "", salvageInfo{}
	}
	patch, err := runOut("git", "-C", dir, "diff", "--cached", "--binary", "--full-index")
	if err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work — git diff failed (%s) — the drain continues\n", n, stderrOf(err)))
		return "", salvageInfo{}
	}
	// Preferred salvage (#760): commit the staged tree and push it
	// as its own session branch — git survives binaries and any
	// patch-apply fragility the artifact round-trip has. The patch
	// captured above stays as the fallback for when the push is not
	// possible (no push creds, an egress-blocked slot); it is read
	// before the commit so a failed push still has real content.
	if branch := salvageWipPush(e, repo, n, dir, stamp, say); branch != "" {
		return fmt.Sprintf("uncommitted work was salvaged as the pushed branch '%s' — restore it with: git fetch origin && git checkout %s", branch, branch),
			salvageInfo{Branch: branch, Files: dirty}
	}
	body := fmt.Sprintf("WIP snapshot %s — uncommitted work the queue drainer salvaged from the slot for issue #%s before the worktree was removed.\n\nRestore with: gh issue artifact download %s <artifact-number> -O wip.patch && git apply --binary wip.patch\n\n", stamp, n, n)
	if len(body)+len(patch) > salvageMaxPatch {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work — the snapshot is %d bytes, over the %d-byte limit — the worktree will be removed as-is\n", n, len(body)+len(patch), salvageMaxPatch))
		return "", salvageInfo{}
	}
	wipFile := logFile + ".wip.md"
	if err := os.WriteFile(wipFile, []byte(body+patch), 0o644); err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work (%s) — the drain continues\n", n, err))
		return "", salvageInfo{}
	}
	out, err := ghAppCombined(e, "issue", "artifact", "create", n, "--repo", repo,
		"--body-file", wipFile, "--name", "wip-snapshot-"+stamp)
	if err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not attach the WIP snapshot as an issue artifact (%s) — the drain continues\n", n, out))
		return "", salvageInfo{}
	}
	say(fmt.Sprintf("queue: issue #%s: WIP snapshot attached as artifact 'wip-snapshot-%s'\n", n, stamp))
	recovered := salvageInfo{Artifact: "wip-snapshot-" + stamp, Files: dirty}
	if num := artifactNumber(out); num != "" {
		return fmt.Sprintf("uncommitted work was salvaged as issue artifact 'wip-snapshot-%s' — restore it with: `gh issue artifact download %s %s -O wip.patch && git apply --binary wip.patch`", stamp, n, num), recovered
	}
	return fmt.Sprintf("uncommitted work was salvaged as issue artifact 'wip-snapshot-%s' — restore it with: `gh issue artifact download %s -O .` then `git apply --binary <wip.patch>`", stamp, n), recovered
}

func artifactNumber(out string) string {
	fields := strings.SplitN(strings.TrimSpace(out), "\t", 3)
	if len(fields) >= 2 && fields[0] == "created" && fields[1] != "" {
		return fields[1]
	}
	return ""
}

// salvageWipPush commits the slot's staged tree and pushes it as a
// dedicated session branch `queue/wip/issue-<n>-<stamp>` (#760) — a
// killed or timed-out session's work comes back as a fetchable branch,
// which survives the binary/patch round-trip the artifact fallback
// carries. The commit author is the configured bot (e.BotUser) with a
// synthetic noreply address; it is never hardcoded to one repo's bot.
// No-op on every failure: the caller falls back to the patch artifact.
func salvageWipPush(e *Env, repo, n, dir, stamp string, say func(string)) string {
	branch := fmt.Sprintf("queue/wip/issue-%s-%s", n, stamp)
	name := e.BotUser
	if name == "" {
		name = defaultBotUser
	}
	msg := fmt.Sprintf("WIP snapshot %s — uncommitted work the queue drainer salvaged from the slot for issue #%s before the worktree was removed.", stamp, n)
	if _, err := runOut("git", "-C", dir, "-c", "user.name="+name,
		"-c", "user.email="+name+"@users.noreply.github.com",
		"commit", "-m", msg); err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work as a WIP branch — git commit failed (%s) — falling back to the patch artifact\n", n, stderrOf(err)))
		return ""
	}
	if _, err := runOut("git", "-C", dir, "push", "-u", "origin", branch); err != nil {
		say(fmt.Sprintf("queue: issue #%s: WARNING could not salvage uncommitted work as a WIP branch — the push of '%s' failed (%s) — falling back to the patch artifact\n", n, branch, stderrOf(err)))
		return ""
	}
	say(fmt.Sprintf("queue: issue #%s: WIP snapshot pushed as branch '%s'\n", n, branch))
	return branch
}

func dirtyWorkingTreeHint(dir, status string) string {
	entries := strings.Split(status, "\n")
	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry == "" {
			continue
		}
		file := entry
		if len(file) > 3 {
			file = file[3:]
		}
		files = append(files, file)
	}
	shown := files
	if len(shown) > 5 {
		shown = shown[:5]
	}
	hint := fmt.Sprintf("queue: dirty files in %s: %s\n", dir, strings.Join(shown, ", "))
	if extra := len(files) - len(shown); extra > 0 {
		hint += fmt.Sprintf("queue: and %d more dirty files\n", extra)
	}
	hint += fmt.Sprintf("queue: repair with: git -C %s stash push --include-untracked\n", dir)
	return hint
}

func claimIssue(e *Env, repo, n, stamp, ctx string, slot int, dir string) error {
	body := "Queue drainer picked this up — an agent session is working it now."
	if ctx != "" {
		body += "\n\n" + ctx
	}
	out, err := ghFatal(e, "issue", "comment", n, "--repo", repo,
		"--body", body)
	if err != nil {
		return err
	}
	captureClaimCommentID(e, n, stamp, out, slot, dir)
	return RelabelIssue(e, repo, n, e.Labels.Working, e.Labels.Ready,
		e.Labels.Triage, e.Labels.Done, e.Labels.Blocked)
}

// blockCommentPrefix opens the first line of every blockIssue note.
const blockCommentPrefix = "Queue drainer: blocked — "

// blockCommentPosted reports whether the issue already carries a drainer
// block note with the same first line. Pre-claim blocks fire on every
// drain pass while an issue sits parked (the #721 spam: the parked issue
// kept re-picking, 22 identical comments in 45 minutes), and the dirty
// note carries a stamp-varying snapshot path, so the match is on the
// first line only — "queue drainer: blocked — " + reason — never the
// full body. The thread read fails open (commentPosted's contract): an
// unreadable thread re-comments rather than silently dropping the
// reason.
func blockCommentPosted(e *Env, repo, n, reason string) bool {
	return commentPosted(e, repo, n, blockCommentPrefix+reason)
}

// commentPosted is the first-line comment matcher every drainer flow
// that owns exactly one comment per episode shares. The #919 park
// diagnosis keys its first line on the pass count and the latest
// session stamp, and its own flow retries the relabel after a failed
// comment post — the matcher is what keeps those retries at one
// comment, never a re-post. The thread read fails open: an unreadable
// thread returns false and the caller re-comments rather than silently
// dropping the reason.
func commentPosted(e *Env, repo, n, want string) bool {
	out, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "comments", "--jq", "[.comments[].body]")
	if err != nil {
		return false
	}
	var bodies []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &bodies); err != nil {
		return false
	}
	for _, body := range bodies {
		if line, _, _ := strings.Cut(body, "\n"); strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// infraOutageAlertFirstLine opens the coalesced outage comment
// (issue #1088). Constant across the whole episode — no stamps, paths
// or issue numbers — so commentPosted's first-line match dedups the
// alert to one comment per outage episode, including the re-trip that
// follows a lost record write (the reader fails open there).
const infraOutageAlertFirstLine = "Queue drainer: infra outage — the substrate is failing before the agent session starts"

// postInfraOutageAlert posts the outage episode's one comment on the
// pinned surface — the first tripper's own thread. Best-effort by the
// blockComment convention: a refused post warns and the requeue still
// proceeds; the say lines and the breaker record carry the outage.
func postInfraOutageAlert(e *Env, repo, n, infraReason string, say func(string)) {
	if commentPosted(e, repo, n, infraOutageAlertFirstLine) {
		return
	}
	detail := fmt.Sprintf("Episode opened by issue #%s — %s.\n\n"+
		"Claims hold repo-wide while the breaker is open; the substrate "+
		"probe re-tests every backoff step (cap 1h) and the first green "+
		"probe closes the breaker. Watch `factory status` / `factory logs --drain`.", n, infraReason)
	if rec := readBreaker(e); rec.State == breakerStateOpen {
		if next, err := time.Parse(time.RFC3339, rec.NextProbe); err == nil {
			detail += fmt.Sprintf("\n\nNext probe: %s.", next.UTC().Format("2006-01-02 15:04 MST"))
		}
	}
	if _, err := ghFatal(e, "issue", "comment", n, "--repo", repo,
		"--body", infraOutageAlertFirstLine+"\n\n"+detail); err != nil {
		say(fmt.Sprintf("queue: infra breaker: WARNING could not post the outage alert on issue #%s (%v) — status and drain log carry the hold\n", n, err))
	}
}

func blockIssue(e *Env, repo, n, reason, note string) error {
	if err := RelabelIssue(e, repo, n, e.Labels.NeedsHuman, e.Labels.Working, e.Labels.Ready); err != nil {
		return err
	}
	if blockCommentPosted(e, repo, n, reason) {
		return nil
	}
	body := blockCommentPrefix + reason
	if note != "" {
		body += "\n\n" + note
	}
	_, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", body)
	return err
}

func doneIssue(e *Env, repo, n, prURL, note string) error {
	body := "Queue drainer: done — " + prURL
	if note != "" {
		body += "\n\n" + note
	}
	_, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", body)
	return err
}

// requeueCommentPrefix opens the first line of every requeueIssue note.
const requeueCommentPrefix = "Queue drainer: requeued — "

// requeueIssue returns a stalled issue to the Ready pool (#760): it
// relabels Working back to Ready and names the stall on the issue so a
// human watching the thread sees why a fresh session is being spun up.
// Unlike blockIssue it does not dedup on the first line — each stall
// attempt carries its own attempt count, so even a repeated verdict is a
// new, distinct requeue event.
func requeueIssue(e *Env, repo, n, reason, note string) error {
	if err := RelabelIssue(e, repo, n, e.Labels.Ready, e.Labels.Working); err != nil {
		return err
	}
	body := requeueCommentPrefix + reason
	if note != "" {
		body += "\n\n" + note
	}
	_, err := ghFatal(e, "issue", "comment", n, "--repo", repo, "--body", body)
	return err
}

func joinNotes(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "\n\n" + b
}

func claimBaseInfo(e *Env) (branch, baseSha, baseRef string) {
	branch = e.EffectiveDefaultBranch()
	baseRef = "origin/" + branch
	if sha, err := runOut("git", "-C", e.RepoDir, "rev-parse", baseRef); err == nil {
		baseSha = strings.TrimSpace(sha)
	}
	return branch, baseSha, baseRef
}

// claimContext renders the comment body a claim posts: slot, base, the
// drainer box's egress verdict (the #1227 preflight — sessions read the
// egress shape before their first fetch instead of learning it from a 403)
// and the logbook path. egress arrives pre-rendered (EgressClaimLine); an
// empty string omits the line, so tests can pass one without probing.
func claimContext(n string, slotIdx int, dir, branch, baseSha, baseRef, egress, logbook string) string {
	base := baseRef + " (sha unavailable)"
	if baseSha != "" {
		base = baseSha + " (" + baseRef + ")"
	}
	ctx := fmt.Sprintf(
		"Claim context:\n- slot: %d — worktree %s (seeds from %s)\n- base: %s",
		slotIdx, dir, branch, base)
	if egress != "" {
		ctx += "\n" + egress
	}
	return ctx + "\n- logbook: " + logbook
}

func claimStateNote(e *Env, t *drainTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Claim state at exit (%s) — slot %d, worktree %s:",
		time.Now().UTC().Format(time.RFC3339), t.slotIdx, t.dir)
	branch, _ := runOut("git", "-C", t.dir, "branch", "--show-current")
	branch = strings.TrimSpace(branch)
	if branch == "" {
		if head, err := runOut("git", "-C", t.dir, "rev-parse", "HEAD"); err == nil {
			head = strings.TrimSpace(head)
			if len(head) > 12 {
				head = head[:12]
			}
			branch = "detached HEAD @ " + head
		} else {
			branch = "unknown"
		}
	}
	fmt.Fprintf(&b, "\n- branch: %s (claimed base: %s)", branch, t.base)
	commits, _ := runOut("git", "-C", t.dir, "log", "--oneline", t.base+"..HEAD", "--")
	commitLines := nonEmptyLines(commits)
	if shown, more := capLines(commitLines, 10); len(shown) == 0 {
		b.WriteString("\n- commits since base: none — nothing committed yet")
	} else {
		if more > 0 {
			shown = append(shown, fmt.Sprintf("… (+%d more)", more))
		}
		fmt.Fprintf(&b, "\n- commits since base (%d total):\n%s", len(commitLines), strings.Join(shown, "\n"))
	}
	status, _ := runOut("git", "-C", t.dir, "status", "--porcelain")
	dirty := nonEmptyLines(status)
	if shown, more := capLines(dirty, 5); len(shown) == 0 {
		b.WriteString("\n- uncommitted changes: none — tree is clean")
	} else {
		if more > 0 {
			shown = append(shown, fmt.Sprintf("… (+%d more)", more))
		}
		fmt.Fprintf(&b, "\n- uncommitted changes (%d total):\n%s", len(dirty), strings.Join(shown, "\n"))
	}
	if claimedAt, ok := claimedAtFromStamp(t.stamp); ok {
		if cp, ok := slotCheckpoint(e, t.dir); ok {
			fmt.Fprintf(&b, "\n- checkpoint: %s", checkpointExitNoteLine(e, cp, claimedAt, time.Now()))
		}
	}
	if _, err := os.Stat(t.logbook); err == nil {
		fmt.Fprintf(&b, "\n- logbook: %s — present; resume from it", t.logbook)
		if at := slotLogbookAt(t.dir, t.n, t.stamp); !at.IsZero() {
			fmt.Fprintf(&b, " — updated %s ago", estimateAgo(time.Since(at)))
		}
	} else {
		fmt.Fprintf(&b, "\n- logbook: %s — absent; the session never wrote it", t.logbook)
	}
	fmt.Fprintf(&b, "\n- session log: %s\n- resume: audit the branch and the logbook above before trusting — the worktree itself may not survive the exit", t.logFile)
	return b.String()
}

func nonEmptyLines(s string) []string {
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

func capLines(lines []string, max int) ([]string, int) {
	if len(lines) <= max {
		return lines, 0
	}
	return lines[:max], len(lines) - max
}

func ghFatal(e *Env, args ...string) (string, error) {
	out, err := GhApp(e, args...)
	if err != nil {
		return "", DieError{Msg: stderrOf(err)}
	}
	return out, nil
}

func runFatal(name string, args ...string) (string, error) {
	out, err := runOut(name, args...)
	if err != nil {
		return "", DieError{Msg: stderrOf(err)}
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
