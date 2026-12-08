package queue

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const slotDirPrefix = "slot-"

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

// respondReservedSlots is the number of slot-pool slots a drain pass must
// leave unclaimed for respond sessions (issue #516): with the default two
// slots a drain pass occupies at most one, so a tick with an actionable
// signal always keeps a slot of its own.
const respondReservedSlots = 1

// drainSlotMax caps the slot range a drain pass claims from: the
// single-slot pool has nothing to hold back, so maxParallel=1 keeps the
// old serial behaviour and the queue keeps draining.
func drainSlotMax(e *Env) int {
	max := e.effectiveMaxParallel()
	if max > respondReservedSlots {
		return max - respondReservedSlots
	}
	return max
}

// respondSlotOrder lists the slot indices the signal sessions scan, the
// reserved slot (the highest index) first, then the drain slots — a tick
// never has to wait behind a drain session for its own slot.
func respondSlotOrder(max int) []int {
	if max <= respondReservedSlots {
		order := make([]int, 0, max)
		for i := 0; i < max; i++ {
			order = append(order, i)
		}
		return order
	}
	order := make([]int, 0, max)
	order = append(order, max-1)
	for i := 0; i < max-respondReservedSlots; i++ {
		order = append(order, i)
	}
	return order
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
	return lock, nil
}

func (e *Env) slotWorktreePath(i int) string {
	return filepath.Join(e.WorktreeDir, fmt.Sprintf("slot-%d", i))
}

type dirtyWorktreeError struct {
	dir    string
	status string
}

func (e *dirtyWorktreeError) Error() string {
	return fmt.Sprintf("worktree %s holds uncommitted work — refusing to wipe it", e.dir)
}

func dirtyWorktreeStatus(dir string) (string, bool) {
	if _, err := os.Stat(dir); err != nil {
		return "", false
	}
	out, err := runOut("git", "-C", dir, "status", "--porcelain")
	if err != nil {
		return "", false
	}
	if strings.TrimSpace(out) == "" {
		return "", false
	}
	return strings.TrimRight(out, "\n"), true
}

func worktreeAdd(e *Env, dir, ref string) error {
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		return err
	}
	if status, dirty := dirtyWorktreeStatus(dir); dirty {
		return &dirtyWorktreeError{dir: dir, status: status}
	}
	if _, err := os.Stat(dir); err == nil {
		runOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
	}
	_, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, ref)
	return err
}

func reviewWorktreeAdd(e *Env, dir, head string) error {
	if status, dirty := dirtyWorktreeStatus(dir); dirty {
		return &dirtyWorktreeError{dir: dir, status: status}
	}
	if _, err := runOut("git", "-C", e.RepoDir, "worktree", "add", dir, head); err == nil {
		return nil
	}
	os.RemoveAll(dir)
	_, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, "origin/"+head)
	return err
}

func removeSessionWorktree(e *Env, dir string) error {
	runOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir)
	os.RemoveAll(dir)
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
		slot, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), slotDirPrefix))
		if err != nil || slot < 0 {
			continue
		}
		dir := e.slotWorktreePath(slot)
		lock, err := e.acquireSlotLock(slot)
		if err != nil {
			b.WriteString(fmt.Sprintf("queue: worktrees: WARNING could not probe %s (%s) — skipping it this pass\n", dir, err))
			continue
		}
		if lock == nil {
			continue
		}
		if err := removeSessionWorktree(e, dir); err != nil {
			b.WriteString(fmt.Sprintf("queue: worktrees: WARNING could not remove the orphaned worktree %s (%s) — the next pass retries\n", dir, err))
		} else {
			b.WriteString(fmt.Sprintf("queue: worktrees: removed the orphaned worktree %s\n", dir))
		}
		lock.Close()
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
		slot, err := strconv.Atoi(strings.TrimPrefix(entry.Name(), slotDirPrefix))
		if err != nil || slot < 0 {
			continue
		}
		dir := e.slotWorktreePath(slot)
		lock, err := e.acquireSlotLock(slot)
		if err != nil {
			continue
		}
		if lock == nil {
			continue
		}
		lock.Close()
		b.WriteString(fmt.Sprintf("orphaned worktree %s would be removed (run: factory queue clean --apply)\n", dir))
	}
	return b.String()
}
