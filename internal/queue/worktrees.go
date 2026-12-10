package queue

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const slotDirPrefix = "slot-"

// respondWorktreeDir is the dedicated responder worker's worktree
// directory: one slot outside the numbered drain pool, so a response
// session never competes with drain sessions for worktree space
// (issue #557).
const respondWorktreeDir = "slot-respond"

var errDrainLockBusy = errors.New("queue: repo lock stayed busy")

type slotTaker struct {
	e     *Env
	max   int
	order []int
	busy  map[int]bool
}

func (c *slotTaker) take() (*os.File, int, error) {
	idxs := c.order
	if idxs == nil {
		idxs = make([]int, 0, c.max)
		for i := 0; i < c.max; i++ {
			idxs = append(idxs, i)
		}
	}
	for _, i := range idxs {
		if c.busy[i] {
			continue
		}
		lock, err := c.e.acquireSlotLock(i)
		if err != nil {
			return nil, -1, err
		}
		if lock == nil {
			c.busy[i] = true
			continue
		}
		return lock, i, nil
	}
	return nil, -1, nil
}

func (c *slotTaker) markUsed(i int) {
	c.busy[i] = true
}

// respondLockPath is the responder worker's lock file: a flock
// namespace of its own, disjoint from the numbered drain-slot locks —
// a drain pass filling its whole pool cannot take the respond slot
// (issue #557).
func (e *Env) respondLockPath() string {
	return filepath.Join(filepath.Dir(e.LockFile), "queue-respond.lock")
}

// respondWorktreePath is the worktree directory of the dedicated
// respond slot.
func (e *Env) respondWorktreePath() string {
	return filepath.Join(e.WorktreeDir, respondWorktreeDir)
}

// acquireRespondLock takes the respond flock without blocking. Like
// acquireSlotLock it returns nil when another process holds the lock,
// an error only when the lock file itself cannot be opened, and it
// clears stale stamp bytes for the new holder just before returning.
func (e *Env) acquireRespondLock() (*os.File, error) {
	path := e.respondLockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, DieError{msg: err.Error()}
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, DieError{msg: err.Error()}
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, nil
	}
	// Same protocol as acquireSlotLock (#548): the truncate happens
	// under the flock just won, so status readers — which probe under
	// flock too — can never see the stamp mid-air.
	lock.Truncate(0)
	return lock, nil
}

// takeRespondSlot claims the dedicated respond slot for one response
// session: the respond flock to hold for the session's lifetime plus
// its worktree directory. A nil lock means another response session is
// already on the slot — independent of how busy the drain pool is.
func takeRespondSlot(e *Env) (*os.File, string, error) {
	lock, err := e.acquireRespondLock()
	if err != nil {
		return nil, "", err
	}
	return lock, e.respondWorktreePath(), nil
}

func (e *Env) acquireSlotLock(i int) (*os.File, error) {
	path := e.slotLockPath(i)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, DieError{msg: err.Error()}
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, DieError{msg: err.Error()}
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, nil
	}
	// The stamp bytes belong to the current holder: clear whatever the
	// previous session left so the claim window — between this
	// truncate and the session's markSlot — reads as plain `busy`,
	// not as a ghost identity from an old session (#548). The
	// truncate happens under the flock just won, so a status reader
	// (which also probes under flock) can never see it mid-air; a
	// failed truncate leaves cosmetic leftovers only.
	lock.Truncate(0)
	return lock, nil
}

// markSlot stamps the identity of the session running on a held slot
// into its lock file — the label `factory queue status` shows next to
// each busy slot (issue #548). Best-effort sugar: a stamp failure must
// never fail a session. acquireSlotLock clears the file for the new
// holder and the status reader only trusts the content while the lock
// is held, so a label always belongs to the live session on the slot.
func markSlot(slot *os.File, label string) {
	if slot == nil {
		return
	}
	if err := slot.Truncate(0); err != nil {
		return
	}
	slot.WriteAt([]byte(label+"\n"), 0)
}

func (e *Env) slotWorktreePath(i int) string {
	return filepath.Join(e.WorktreeDir, fmt.Sprintf("slot-%d", i))
}

type dirtyWorktreeError struct {
	dir        string
	status     string
	registered bool
	unreadable bool
	snapshot   string
}

func (e *dirtyWorktreeError) Error() string {
	return fmt.Sprintf("worktree %s holds uncommitted work — refusing to wipe it", e.dir)
}

func worktreeStatus(dir string) (string, bool, bool) {
	if _, err := os.Stat(dir); err != nil {
		return "", false, false
	}
	out, err := runOut("git", "-C", dir, "status", "--porcelain")
	if err != nil {
		return "", false, true
	}
	if strings.TrimSpace(out) == "" {
		return "", false, false
	}
	return strings.TrimRight(out, "\n"), true, false
}

func worktreeIsRegistered(e *Env, dir string) bool {
	out, err := runOut("git", "-C", e.RepoDir, "worktree", "list", "--porcelain")
	if err != nil {
		return true
	}
	for _, line := range strings.Split(out, "\n") {
		if !strings.HasPrefix(line, "worktree ") {
			continue
		}
		if filepath.Clean(strings.TrimPrefix(line, "worktree ")) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

func removeStaleWorktree(dir string) error {
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		if !d.IsDir() {
			return nil
		}
		if err := os.Chmod(path, 0o700); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err := os.RemoveAll(dir); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func clearStaleWorktree(e *Env, dir string) error {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	registered := worktreeIsRegistered(e, dir)
	status, dirty, unreadable := worktreeStatus(dir)
	if dirty {
		return &dirtyWorktreeError{dir: dir, status: status, registered: registered}
	}
	if unreadable && registered {
		return &dirtyWorktreeError{dir: dir, registered: true, unreadable: true}
	}
	if !registered {
		return removeStaleWorktree(dir)
	}
	return removeSessionWorktree(e, dir)
}

func snapshotDirtyWorktree(e *Env, dir, n string) string {
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return ""
	}
	var b strings.Builder
	if out, err := runOut("git", "-C", dir, "status", "--porcelain"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "$ git -C %s status --porcelain\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	if out, err := runOut("git", "-C", dir, "diff"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "\n$ git -C %s diff\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	if out, err := runOut("git", "-C", dir, "diff", "--cached"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "\n$ git -C %s diff --cached\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	stamp := time.Now().Format("20060102-150405")
	path := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-wip.log", n, stamp))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return ""
	}
	return path
}

// rescueDirtyWorktree makes a dirty slot worktree reseedable (#615): the
// uncommitted work of a dead session gets two copies before anything is
// wiped — a wip snapshot log (snapshotDirtyWorktree) and an issue-labeled
// entry on the shared stash (stash entries live on the common gitdir, so
// they survive the worktree reseed). A missing or already-clean tree is a
// no-op nil with an empty snapshot. The tree staying dirty or unreadable
// after the stash is an error — a tree the drainer still refuses to wipe.
func rescueDirtyWorktree(e *Env, dir, n string) (string, error) {
	_, dirty, unreadable := worktreeStatus(dir)
	if !dirty && !unreadable {
		return "", nil
	}
	snapshot := snapshotDirtyWorktree(e, dir, n)
	message := fmt.Sprintf("factory: issue #%s uncommitted work before a slot reseed — snapshot %s", n, snapshot)
	if _, err := runOut("git", "-C", dir, "stash", "push", "--include-untracked", "-m", message); err != nil {
		return snapshot, fmt.Errorf("could not stash the dirty worktree %s: %v", dir, err)
	}
	if _, still, stale := worktreeStatus(dir); still || stale {
		return snapshot, fmt.Errorf("worktree %s is unreadable or still dirty after the stash — refusing to wipe it", dir)
	}
	return snapshot, nil
}

// prepSlotForClaim probes a slot worktree BEFORE the issue is claimed
// (#615): a dirty tree left behind by a dead session is rescued there, so
// a poisoned slot can never flip an agent-ready issue to blocked — the
// claim, the ready→working relabel and the parked issue all happen only
// after the rescue already succeeded.
func prepSlotForClaim(e *Env, dir, n string) (string, error) {
	return rescueDirtyWorktree(e, dir, n)
}

// addWorktreeForClaim reseeds a claimed slot, rescuing a dirty tree that
// shows up between the pre-claim probe and the reseed (#615): one rescue
// plus one retry; only a tree that stays dirty falls back to the caller's
// parked path, with the dirty error already carrying the rescue snapshot.
// Non-dirty failures pass through untouched. The snapshot return names the
// fallback rescue's wip log when a retry succeeded after one.
func addWorktreeForClaim(e *Env, dir, ref, n string) (string, error) {
	err := worktreeAdd(e, dir, ref)
	if err == nil {
		return "", nil
	}
	var dirty *dirtyWorktreeError
	if !errors.As(err, &dirty) {
		return "", err
	}
	snapshot, rerr := rescueDirtyWorktree(e, dir, n)
	retryErr := worktreeAdd(e, dir, ref)
	if retryErr == nil {
		return snapshot, nil
	}
	if rerr != nil {
		dirty.snapshot = snapshot
		return snapshot, dirty
	}
	var retryDirty *dirtyWorktreeError
	if !errors.As(retryErr, &retryDirty) {
		return snapshot, retryErr
	}
	retryDirty.snapshot = snapshot
	return snapshot, retryDirty
}

func worktreeAdd(e *Env, dir, ref string) error {
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		return err
	}
	if err := clearStaleWorktree(e, dir); err != nil {
		return err
	}
	_, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, ref)
	return err
}

func reviewWorktreeAdd(e *Env, dir, head string) error {
	if err := clearStaleWorktree(e, dir); err != nil {
		return err
	}
	if _, err := runOut("git", "-C", e.RepoDir, "worktree", "add", dir, head); err == nil {
		return nil
	}
	if err := removeStaleWorktree(dir); err != nil {
		return err
	}
	_, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, "origin/"+head)
	return err
}

func removeSessionWorktree(e *Env, dir string) error {
	runOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir)
	if err := removeStaleWorktree(dir); err != nil {
		return err
	}
	runOut("git", "-C", e.RepoDir, "worktree", "prune")
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("worktree dir %s is still present", dir)
	}
	return nil
}

func removeWorktreeForTask(e *Env, dir string) error {
	for try := 0; try < 50; try++ {
		lock, err := acquireDrainLock(e)
		if err != nil {
			return err
		}
		if lock != nil {
			defer lock.Close()
			return removeSessionWorktree(e, dir)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errDrainLockBusy
}

func pruneOrphanWorktrees(e *Env) string {
	var b strings.Builder
	entries, err := os.ReadDir(e.WorktreeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		b.WriteString(fmt.Sprintf("queue: worktrees: WARNING could not scan %s (%s) — skipping the orphan sweep\n", e.WorktreeDir, err))
		return b.String()
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), slotDirPrefix) {
			continue
		}
		b.WriteString(sweepOrphanEntry(e, entry.Name(), true))
	}
	return b.String()
}

func listOrphanWorktrees(e *Env) string {
	var b strings.Builder
	entries, err := os.ReadDir(e.WorktreeDir)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		b.WriteString(fmt.Sprintf("queue: worktrees: WARNING could not scan %s (%s)\n", e.WorktreeDir, err))
		return b.String()
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), slotDirPrefix) {
			continue
		}
		b.WriteString(sweepOrphanEntry(e, entry.Name(), false))
	}
	return b.String()
}

// sweepOrphanEntry probes one slot-prefixed worktree dir and reports
// or removes it when orphaned: a slot-n worktree defers to its
// numbered lock, the dedicated slot-respond (issue #557) to the
// respond lock. A held lock means a live session owns the dir —
// silently skipped. The apply=false listings stay silent on probe
// errors, the apply=true removals warn, like before the respond slot
// joined the sweep.
func sweepOrphanEntry(e *Env, name string, apply bool) string {
	var (
		dir   string
		probe func() (*os.File, error)
	)
	if name == respondWorktreeDir {
		dir = e.respondWorktreePath()
		probe = e.acquireRespondLock
	} else {
		slot, err := strconv.Atoi(strings.TrimPrefix(name, slotDirPrefix))
		if err != nil || slot < 0 {
			return ""
		}
		dir = e.slotWorktreePath(slot)
		probe = func() (*os.File, error) { return e.acquireSlotLock(slot) }
	}
	lock, err := probe()
	if err != nil {
		if apply {
			return fmt.Sprintf("queue: worktrees: WARNING could not probe %s (%s) — skipping it this pass\n", dir, err)
		}
		return ""
	}
	if lock == nil {
		return ""
	}
	if !apply {
		lock.Close()
		return fmt.Sprintf("orphaned worktree %s would be removed (run: factory queue clean --apply)\n", dir)
	}
	// The base pruner removed the dir under the lock so a session
	// could not claim the slot in between; keep it held until after.
	defer lock.Close()
	if err := clearStaleWorktree(e, dir); err != nil {
		var dirty *dirtyWorktreeError
		if errors.As(err, &dirty) {
			return fmt.Sprintf("queue: worktrees: WARNING %s holds uncommitted work — keeping it, a human must decide\n", dir)
		}
		return fmt.Sprintf("queue: worktrees: WARNING could not remove the orphaned worktree %s (%s) — the next pass retries\n", dir, err)
	}
	return fmt.Sprintf("queue: worktrees: removed the orphaned worktree %s\n", dir)
}
