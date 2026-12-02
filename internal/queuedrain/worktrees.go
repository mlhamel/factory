package queuedrain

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

var errDrainLockBusy = errors.New("queue-drain: repo lock stayed busy")

type slotTaker struct {
	e    *Env
	max  int
	busy map[int]bool
}

func (c *slotTaker) take() (*os.File, int, error) {
	for i := 0; i < c.max; i++ {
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

func (e *Env) acquireSlotLock(i int) (*os.File, error) {
	path := e.slotLockPath(i)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, dieError{msg: err.Error()}
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, dieError{msg: err.Error()}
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

func worktreeAdd(e *Env, dir, ref string) error {
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(dir); err == nil {
		runOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir)
		os.RemoveAll(dir)
	}
	_, err := runOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, ref)
	return err
}

func reviewWorktreeAdd(e *Env, dir, head string) error {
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
		b.WriteString(fmt.Sprintf("queue-drain: worktrees: WARNING could not scan %s (%s) — skipping the orphan sweep\n", e.WorktreeDir, err))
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
			b.WriteString(fmt.Sprintf("queue-drain: worktrees: WARNING could not probe %s (%s) — skipping it this pass\n", dir, err))
			continue
		}
		if lock == nil {
			continue
		}
		if err := removeSessionWorktree(e, dir); err != nil {
			b.WriteString(fmt.Sprintf("queue-drain: worktrees: WARNING could not remove the orphaned worktree %s (%s) — the next pass retries\n", dir, err))
		} else {
			b.WriteString(fmt.Sprintf("queue-drain: worktrees: removed the orphaned worktree %s\n", dir))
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
		b.WriteString(fmt.Sprintf("queue-drain: worktrees: WARNING could not scan %s (%s)\n", e.WorktreeDir, err))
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
		b.WriteString(fmt.Sprintf("orphaned worktree %s would be removed (run: factory queue-drain clean --apply)\n", dir))
	}
	return b.String()
}
