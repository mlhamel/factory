package config

import (
	"fmt"
	"os"
	"path/filepath"
)

const SlotDirPrefix = "slot-"

// RespondWorktreeDir is the dedicated responder worker's worktree
// directory: one slot outside the numbered drain pool, so a response
// session never competes with drain sessions for worktree space
// (issue #557).
const RespondWorktreeDir = "slot-respond"

// RespondLockPath is the responder worker's lock file: a flock
// namespace of its own, disjoint from the numbered drain-slot locks —
// a drain pass filling its whole pool cannot take the respond slot
// (issue #557).
func (e *Env) RespondLockPath() string {
	return filepath.Join(filepath.Dir(e.LockFile), "queue-respond.lock")
}

// RespondWorktreePath is the worktree directory of the dedicated
// respond slot.
func (e *Env) RespondWorktreePath() string {
	return filepath.Join(e.WorktreeDir, RespondWorktreeDir)
}

// AcquireRespondLock takes the respond flock without blocking. Like
// AcquireSlotLock it returns nil when another process holds the lock,
// an error only when the lock file itself cannot be opened, and it
// clears stale stamp bytes for the new holder just before returning.
func (e *Env) AcquireRespondLock() (*os.File, error) {
	path := e.RespondLockPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	if err := FlockExclusiveNB(lock); err != nil {
		lock.Close()
		return nil, nil
	}
	// Same protocol as AcquireSlotLock (#548): the truncate happens
	// under the flock just won, so status readers — which probe under
	// flock too — can never see the stamp mid-air.
	lock.Truncate(0)
	return lock, nil
}

func (e *Env) AcquireSlotLock(i int) (*os.File, error) {
	path := e.SlotLockPath(i)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	lock, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o666)
	if err != nil {
		return nil, DieError{Msg: err.Error()}
	}
	if err := FlockExclusiveNB(lock); err != nil {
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

func (e *Env) SlotWorktreePath(i int) string {
	return filepath.Join(e.WorktreeDir, fmt.Sprintf("slot-%d", i))
}
