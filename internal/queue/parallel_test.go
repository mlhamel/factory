package queue

import (
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func drainQueue2(t *testing.T, data, prURL string) {
	t.Helper()
	drainQueue(t, data, prURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n")
	writeStubData(t, data, "body-43", `{"body":"Do the other thing."}`)
}

func holdSlotLock(t *testing.T, e *Env, i int) {
	t.Helper()
	lock, err := os.OpenFile(e.SlotLockPath(i), os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lock.Close() })
}

func stubOpencodeMarkers(t *testing.T, dir, markers string) {
	t.Helper()
	t.Setenv("STUB_MARKERS", markers)
	stubBin(t, dir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
echo "start $n $(pwd)" >> "$STUB_MARKERS"
if [ -n "$STUB_OPENCODE_SLEEP" ]; then sleep "$STUB_OPENCODE_SLEEP" >/dev/null 2>&1; fi
echo "end $n" >> "$STUB_MARKERS"
exit ${STUB_OPENCODE_RC:-0}`)
}

func markerLines(t *testing.T, path, want string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, l := range strings.Split(string(raw), "\n") {
		if l == want || strings.HasPrefix(l, want+" ") {
			lines = append(lines, l)
		}
	}
	return lines
}

func slotDirExists(t *testing.T, e *Env, i int) bool {
	t.Helper()
	_, err := os.Stat(e.SlotWorktreePath(i))
	return err == nil
}

func TestRunParallelSessionsOverlap(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	markers := filepath.Join(filepath.Dir(pathDir), "markers")
	stubOpencodeMarkers(t, pathDir, markers)
	t.Setenv("STUB_OPENCODE_SLEEP", "1")
	t.Setenv("QUEUE_MAX_PARALLEL", "3")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") || !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("want both drain lines, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: no free slot") {
		t.Fatalf("both issues fit in parallel slots, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #43 done: "+drainPRURL) {
		t.Fatalf("want both done lines, got:\n%s", out)
	}
	raw, err := os.ReadFile(markers)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"start 42", "start 43", "end 42", "end 43"} {
		if n := len(markerLines(t, markers, m)); n != 1 {
			t.Fatalf("want exactly one %q marker, got %d\n%s", m, n, raw)
		}
	}
	firstEnd := strings.Index(string(raw), "end ")
	lastStart := strings.LastIndex(string(raw), "start ")
	if firstEnd < 0 || lastStart < 0 || lastStart > firstEnd {
		t.Fatalf("want the sessions to overlap (both starts before any end), markers:\n%s", raw)
	}
	start42 := strings.Fields(markerLines(t, markers, "start 42")[0])
	start43 := strings.Fields(markerLines(t, markers, "start 43")[0])
	if want := e.SlotWorktreePath(0); start42[2] != want {
		t.Fatalf("issue #42 ran in %q, want %q", start42[2], want)
	}
	if want := e.SlotWorktreePath(1); start43[2] != want {
		t.Fatalf("issue #43 ran in %q, want %q", start43[2], want)
	}
	for _, i := range []int{0, 1} {
		if slotDirExists(t, e, i) {
			t.Fatalf("slot-%d worktree was not removed after the pass", i)
		}
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"42", "43"} {
		if !strings.Contains(ghLog, "issue comment "+n) || !strings.Contains(ghLog, "issue edit "+n) {
			t.Fatalf("want issue #%s claimed, gh log:\n%s", n, ghLog)
		}
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 2 {
		t.Fatalf("want 2 worktree adds, git log:\n%s", gitLog)
	}
	firstRemove := strings.Index(gitLog, "worktree remove")
	if lastAdd := strings.LastIndex(gitLog, "worktree add"); lastAdd > firstRemove {
		t.Fatalf("want every session worktree created before any removal, git log:\n%s", gitLog)
	}
	if strings.Index(gitLog[firstRemove+1:], "worktree prune") < 0 {
		t.Fatalf("want worktree prune after the first removal, git log:\n%s", gitLog)
	}
}

func TestRunParallelRefillAfterFailure(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n45\n")
	writeStubData(t, data, "body-44", `{"body":"Do the fourth thing."}`)
	writeStubData(t, data, "body-45", `{"body":"Do the fifth thing."}`)
	markers := filepath.Join(filepath.Dir(pathDir), "markers")
	t.Setenv("STUB_MARKERS", markers)
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
echo "start $n $(pwd)" >> "$STUB_MARKERS"
echo "end $n" >> "$STUB_MARKERS"
if [ "$n" = "43" ]; then exit 1; fi
exit 0`)
	t.Setenv("QUEUE_MAX_PARALLEL", "3")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("the whole pool claims 42, 43 and 44; #45 must wait, got:\n%s", out)
	}
	if !containsFragment(out, "refilled — draining issue #45") {
		t.Fatalf("want issue #45 to refill the first freed slot, got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("want exactly one refill round, got %d:\n%s", n, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #44 done: "+drainPRURL) {
		t.Fatalf("want issues 42 and 44 done, got:\n%s", out)
	}
	if !containsFragment(out, "queue: issue #43 done: "+drainPRURL+" — the agent session exited 1") {
		t.Fatalf("want issue #43 delivered despite the exit (PR open), got:\n%s", out)
	}
	raw, err := os.ReadFile(markers)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"start 42", "start 43", "start 44", "start 45", "end 42", "end 43", "end 44", "end 45"} {
		if n := len(markerLines(t, markers, m)); n != 1 {
			t.Fatalf("want exactly one %q marker, got %d\n%s", m, n, raw)
		}
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 4 {
		t.Fatalf("want one worktree add per drained issue, git log:\n%s", gitLog)
	}
	if removes := strings.Count(gitLog, "worktree remove"); removes != 4 {
		t.Fatalf("want one worktree removal per drained issue, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n44\n45\n" {
		t.Fatalf("want issues 42, 43, 44 and 45 claimed, got %q", claimed)
	}
}

func TestRunParallelRefillAfterCompletion(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	writeStubData(t, data, "rows-agent-ready", "42\n43\n44\n45\n")
	writeStubData(t, data, "body-44", `{"body":"Do the fourth thing."}`)
	writeStubData(t, data, "body-45", `{"body":"Do the fifth thing."}`)
	markers := filepath.Join(filepath.Dir(pathDir), "markers")
	t.Setenv("STUB_MARKERS", markers)
	// 42 completes first, 44 a beat later, 43 last: the sleeps pin
	// the completion order, and 43 and 44 must outlive 42 — without
	// them the 42-vs-44 race flipped to slot 2 under CI's scheduler
	// and locally over half of 100 runs. 42's slot refills with #45,
	// the later slots find nothing left and stay silent; the
	// assertions still don't pin which fast slot wins (same as
	// TestRunParallelRefillAfterFailure) and 43's slot must never
	// take the refill.
	stubBin(t, pathDir, "opencode", `for last in "$@"; do :; done
n="$(printf '%s\n' "$last" | sed -En '/issue #[0-9]+/{s/.*issue #([0-9]+).*/\1/p;q;}')"
echo "start $n $(pwd)" >> "$STUB_MARKERS"
if [ "$n" = "43" ]; then sleep 2 >/dev/null 2>&1; fi
if [ "$n" = "44" ]; then sleep 1 >/dev/null 2>&1; fi
echo "end $n" >> "$STUB_MARKERS"
exit ${STUB_OPENCODE_RC:-0}`)
	t.Setenv("QUEUE_MAX_PARALLEL", "3")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("the claim phase claims 42, 43 and 44; #45 must wait, got:\n%s", out)
	}
	if !containsFragment(out, "refilled — draining issue #45") {
		t.Fatalf("want a fast completed slot refilled with #45, got:\n%s", out)
	}
	if containsFragment(out, "queue: slot 1 refilled") {
		t.Fatalf("43 completes a beat later — its slot must not win the refill, got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("the second freed slot must stay silent with nothing left, got %d:\n%s", n, out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #43 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #44 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #45 done: "+drainPRURL) {
		t.Fatalf("want issues 42 to 45 all done, got:\n%s", out)
	}
	raw, err := os.ReadFile(markers)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"start 42", "start 43", "start 44", "start 45", "end 42", "end 43", "end 44", "end 45"} {
		if n := len(markerLines(t, markers, m)); n != 1 {
			t.Fatalf("want exactly one %q marker, got %d\n%s", m, n, raw)
		}
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 4 {
		t.Fatalf("want one worktree add per drained issue, git log:\n%s", gitLog)
	}
	if removes := strings.Count(gitLog, "worktree remove"); removes != 4 {
		t.Fatalf("want one worktree removal per drained issue, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n44\n45\n" {
		t.Fatalf("want issues 42 to 45 claimed once each, got %q", claimed)
	}
}

func TestRunMaxParallelOneIsSerial(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	markers := filepath.Join(filepath.Dir(pathDir), "markers")
	stubOpencodeMarkers(t, pathDir, markers)
	t.Setenv("QUEUE_MAX_PARALLEL", "1")
	e := drainEnv(t, pathDir)
	out1, err := Run(e)
	if err != nil {
		t.Fatalf("first Run: %v\n%s", err, out1)
	}
	if !containsWholeLine(out1, "queue: draining issue #42") {
		t.Fatalf("want issue #42 in the first pass, got:\n%s", out1)
	}
	if !containsFragment(out1, "queue: slot 0 refilled — draining issue #43") {
		t.Fatalf("the single slot must pick up #43 in the same pass, got:\n%s", out1)
	}
	if !containsWholeLine(out1, "queue: issue #43 done: "+drainPRURL) {
		t.Fatalf("want issue #43 done by the refill, got:\n%s", out1)
	}
	if n := strings.Count(out1, "refilled — draining issue"); n != 1 {
		t.Fatalf("the refill cap must allow one refill round per slot, got %d:\n%s", n, out1)
	}
	if !containsWholeLine(out1, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("the first pass should note the waiting issue, got:\n%s", out1)
	}
	out2, err := Run(e)
	if err != nil {
		t.Fatalf("second Run: %v\n%s", err, out2)
	}
	if strings.Contains(out2, "queue: draining issue") {
		t.Fatalf("issue #43 already drained in the first pass, got:\n%s", out2)
	}
	if !containsWholeLine(out2, "queue: queue empty — nothing to drain") {
		t.Fatalf("the queue is empty after the first pass, got:\n%s", out2)
	}
	raw, err := os.ReadFile(markers)
	if err != nil {
		t.Fatal(err)
	}
	firstEnd := strings.Index(string(raw), "end ")
	lastStart := strings.LastIndex(string(raw), "start ")
	if lastStart < 0 || firstEnd < 0 || lastStart < firstEnd {
		t.Fatalf("the sessions must run one after the other, markers:\n%s", raw)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if adds := strings.Count(gitLog, "worktree add"); adds != 2 {
		t.Fatalf("want one worktree add per drained issue, git log:\n%s", gitLog)
	}
	if dir := e.SlotWorktreePath(0); slotDirExistsAt(t, dir) {
		t.Fatalf("%s was not removed after the passes", dir)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n" {
		t.Fatalf("want issues 42 then 43 claimed, got %q", claimed)
	}
}

func slotDirExistsAt(t *testing.T, dir string) bool {
	t.Helper()
	_, err := os.Stat(dir)
	return err == nil
}

func TestRunSlotExhaustionExternalHolder(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	t.Setenv("QUEUE_MAX_PARALLEL", "3")
	e := drainEnv(t, pathDir)
	// Two external holders leave one drain slot: #42 takes it, #43
	// finds the pool empty, and the freed slot refills with #43.
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want issue #42 on the free slot, got:\n%s", out)
	}
	if !containsFragment(out, "queue: slot 2 refilled — draining issue #43") {
		t.Fatalf("the freed slot-2 must pick up #43 in the same pass, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("want the slot-exhaustion line, got:\n%s", out)
	}
	if slotDirExists(t, e, 0) || slotDirExists(t, e, 1) {
		t.Fatal("the held slots must not get session worktrees")
	}
	if slotDirExists(t, e, 2) {
		t.Fatal("slot-2 worktree was not removed after the pass")
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #43 done: "+drainPRURL) {
		t.Fatalf("want both done lines, got:\n%s", out)
	}
	if n := strings.Count(out, "refilled — draining issue"); n != 1 {
		t.Fatalf("the refill cap must allow one refill round per slot, got %d:\n%s", n, out)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(gitLog, "worktree add") != 2 {
		t.Fatalf("want one worktree add per drained issue, git log:\n%s", gitLog)
	}
	if !strings.Contains(gitLog, "slot-2") || strings.Contains(gitLog, "slot-0") || strings.Contains(gitLog, "slot-1") {
		t.Fatalf("the sessions must run on slot-2, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n" {
		t.Fatalf("want issues 42 and 43 claimed once each, got %q", claimed)
	}
}

func TestRunAllSlotsHeldExternally(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if strings.Contains(out, "queue: draining") {
		t.Fatalf("no session may start when all slots are held, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("want the slot-exhaustion line, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: queue empty — nothing to drain") {
		t.Fatalf("want the empty line, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue comment 42") {
		t.Fatalf("issue #42 must stay unclaimed, gh log:\n%s", ghLog)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "worktree add") {
		t.Fatalf("no worktree may be added, git log:\n%s", gitLog)
	}
}

func TestRunPrunesOrphanWorktrees(t *testing.T) {
	pathDir, _ := drainSetup(t)
	e := drainEnv(t, pathDir)
	for _, i := range []int{0, 2} {
		if err := os.MkdirAll(e.SlotWorktreePath(i), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	extra := filepath.Join(e.WorktreeDir, "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	for _, i := range []int{0, 2} {
		if !containsWholeLine(out, "queue: worktrees: removed the orphaned worktree "+e.SlotWorktreePath(i)) {
			t.Fatalf("want the orphan line for slot-%d, got:\n%s", i, out)
		}
		if slotDirExists(t, e, i) {
			t.Fatalf("orphaned slot-%d worktree survived the pass", i)
		}
	}
	if _, err := os.Stat(extra); err != nil {
		t.Fatalf("the non-slot directory must be untouched: %v", err)
	}
}

func TestRunConcurrentPassesClaimOnce(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_SLEEP", "1")
	e := drainEnv(t, pathDir)
	outs := make([]string, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	for i := range outs {
		go func(i int) {
			defer wg.Done()
			outs[i], errs[i] = Run(e)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Run %d: %v\n%s", i, err, outs[i])
		}
	}
	combined := outs[0] + outs[1]
	if n := strings.Count(combined, "queue: draining issue #42"); n != 1 {
		t.Fatalf("want exactly one draining line across the two passes, got %d:\n%s", n, combined)
	}
	if !containsWholeLine(combined, "queue: another drain is running — skipping this pass") {
		t.Fatalf("want the loser to skip the pass, want line %q, got:\n%s", "queue: another drain is running — skipping this pass", combined)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(claimed, "42") != 1 {
		t.Fatalf("want issue #42 claimed exactly once, got %q", claimed)
	}
}

func TestRunFailedSessionWorktreeRemoved(t *testing.T) {
	pathDir, data := drainSetup(t)
	stubTail(t, pathDir)
	drainQueue(t, data, drainPRURL)
	t.Setenv("STUB_OPENCODE_RC", "1")
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsFragment(out, "queue: issue #42 done: "+drainPRURL+" — the agent session exited 1 — see ") {
		t.Fatalf("want the delivered done line for the failed session, got:\n%s", out)
	}
	if containsWholeLine(out, "queue: worktrees: WARNING could not remove") {
		t.Fatalf("the failed session's worktree must still be removed, got:\n%s", out)
	}
	if slotDirExists(t, e, 0) {
		t.Fatal("slot-0 worktree survived a failing session")
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	add, remove := strings.Index(gitLog, "worktree add"), strings.Index(gitLog, "worktree remove")
	if add < 0 || remove < 0 || remove < add {
		t.Fatalf("want the worktree added then removed, git log:\n%s", gitLog)
	}
}

func TestRunDrainUsesTheWholePool(t *testing.T) {
	pathDir, data := drainSetup(t)
	drainQueue2(t, data, drainPRURL)
	e := drainEnv(t, pathDir)
	out, err := Run(e)
	if err != nil {
		t.Fatalf("Run: %v\n%s", err, out)
	}
	if !containsWholeLine(out, "queue: draining issue #42") {
		t.Fatalf("want issue #42 on slot-0, got:\n%s", out)
	}
	if !containsWholeLine(out, "queue: draining issue #43") {
		t.Fatalf("the whole max=2 pool must claim both issues up front, got:\n%s", out)
	}
	if strings.Contains(out, "refilled — draining issue") {
		t.Fatalf("no refill is needed when the pool fits the claim phase:\n%s", out)
	}
	if containsWholeLine(out, "queue: no free slot — skipping new issue pickup until the next pass") {
		t.Fatalf("both issues claimed, none left waiting:\n%s", out)
	}
	if !containsWholeLine(out, "queue: issue #42 done: "+drainPRURL) ||
		!containsWholeLine(out, "queue: issue #43 done: "+drainPRURL) {
		t.Fatalf("want both done lines, got:\n%s", out)
	}
	if slotDirExists(t, e, 0) || slotDirExists(t, e, 1) {
		t.Fatal("the drain worktrees must be removed after the pass")
	}
	if _, err := os.Stat(e.RespondWorktreePath()); !os.IsNotExist(err) {
		t.Fatal("a drain pass without a response must not create the respond worktree")
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "slot-0") || !strings.Contains(gitLog, "slot-1") {
		t.Fatalf("the sessions must run on slot-0 and slot-1, git log:\n%s", gitLog)
	}
	if strings.Contains(gitLog, "slot-respond") {
		t.Fatalf("the drain pool must stay off the respond slot, git log:\n%s", gitLog)
	}
	claimed, err := envLog(t, "GH_STUB_CLAIMED")
	if err != nil {
		t.Fatal(err)
	}
	if claimed != "42\n43\n" {
		t.Fatalf("want issues 42 and 43 claimed once each, got %q", claimed)
	}
}

// The dedicated respond slot must be a lock and worktree of its own,
// disjoint from the numbered drain pool: a drain pass that fills its
// whole pool never takes the respond slot and vice versa (issue #557).
func TestRespondSlotIsDisjointFromTheDrainPool(t *testing.T) {
	e := &Env{
		LockFile:    filepath.Join(t.TempDir(), "drain.lock"),
		WorktreeDir: filepath.Join(t.TempDir(), "wt"),
		MaxParallel: "2",
	}
	if want, got := filepath.Join(filepath.Dir(e.LockFile), "queue-respond.lock"), e.RespondLockPath(); got != want {
		t.Fatalf("respondLockPath: got %q, want %q", got, want)
	}
	if want, got := filepath.Join(e.WorktreeDir, "slot-respond"), e.RespondWorktreePath(); got != want {
		t.Fatalf("respondWorktreePath: got %q, want %q", got, want)
	}
	holdSlotLock(t, e, 0)
	holdSlotLock(t, e, 1)
	slot, dir, err := sandbox.TakeRespondSlot(e)
	if err != nil {
		t.Fatalf("takeRespondSlot with the full drain pool: %v", err)
	}
	if slot == nil {
		t.Fatal("the respond slot must not compete with the drain pool")
	}
	t.Cleanup(func() { slot.Close() })
	if dir != e.RespondWorktreePath() {
		t.Fatalf("respond worktree: got %q, want %q", dir, e.RespondWorktreePath())
	}
	busy, busyDir, err := sandbox.TakeRespondSlot(e)
	if err != nil {
		t.Fatalf("second takeRespondSlot: %v", err)
	}
	if busy != nil {
		t.Fatalf("the respond slot admits only one session, second take got %v", busyDir)
	}
}

// acquireRespondLock clears stale stamp bytes under the fresh flock
// like acquireSlotLock, so a probe reads the live session's identity
// only (#548).
func TestAcquireRespondLockClearsStaleBytes(t *testing.T) {
	e := &Env{LockFile: filepath.Join(t.TempDir(), "drain.lock"), WorktreeDir: filepath.Join(t.TempDir(), "wt")}
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.RespondLockPath(), []byte("review #999\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	lock, err := e.AcquireRespondLock()
	if err != nil {
		t.Fatal(err)
	}
	if lock == nil {
		t.Fatal("respond lock busy before anything held it")
	}
	t.Cleanup(func() { lock.Close() })
	raw, err := os.ReadFile(e.RespondLockPath())
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Fatalf("acquire left stale bytes: %q", raw)
	}
}
