package sandbox

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/queue/config"
	"github.com/mlhamel/factory/internal/queue/setup"
)

var errDrainLockBusy = errors.New("queue: repo lock stayed busy")

type SlotTaker struct {
	E     *config.Env
	Max   int
	Order []int
	Busy  map[int]bool
}

func (c *SlotTaker) Take() (*os.File, int, error) {
	idxs := c.Order
	if idxs == nil {
		idxs = make([]int, 0, c.Max)
		for i := 0; i < c.Max; i++ {
			idxs = append(idxs, i)
		}
	}
	for _, i := range idxs {
		if c.Busy[i] {
			continue
		}
		lock, err := c.E.AcquireSlotLock(i)
		if err != nil {
			return nil, -1, err
		}
		if lock == nil {
			c.Busy[i] = true
			continue
		}
		return lock, i, nil
	}
	return nil, -1, nil
}

func (c *SlotTaker) MarkUsed(i int) {
	c.Busy[i] = true
}

// TakeRespondSlot claims the dedicated respond slot for one response
// session: the respond flock to hold for the session's lifetime plus
// its worktree directory. A nil lock means another response session is
// already on the slot — independent of how busy the drain pool is.
func TakeRespondSlot(e *config.Env) (*os.File, string, error) {
	lock, err := e.AcquireRespondLock()
	if err != nil {
		return nil, "", err
	}
	return lock, e.RespondWorktreePath(), nil
}

// MarkSlot stamps the identity of the session running on a held slot
// into its lock file — the label `factory status` shows next to
// each busy slot (issue #548). Best-effort sugar: a stamp failure must
// never fail a session. acquireSlotLock clears the file for the new
// holder and the status reader only trusts the content while the lock
// is held, so a label always belongs to the live session on the slot.
func MarkSlot(slot *os.File, label string) {
	if slot == nil {
		return
	}
	if err := slot.Truncate(0); err != nil {
		return
	}
	slot.WriteAt([]byte(label+"\n"), 0)
}

type DirtyWorktreeError struct {
	Dir        string
	Status     string
	Registered bool
	unreadable bool
	Snapshot   string
}

func (e *DirtyWorktreeError) Error() string {
	return fmt.Sprintf("worktree %s holds uncommitted work — refusing to wipe it", e.Dir)
}

func WorktreeStatus(dir string) (string, bool, bool) {
	if _, err := os.Stat(dir); err != nil {
		return "", false, false
	}
	out, err := config.RunOut("git", "-C", dir, "status", "--porcelain")
	if err != nil {
		return "", false, true
	}
	if strings.TrimSpace(out) == "" {
		return "", false, false
	}
	return strings.TrimRight(out, "\n"), true, false
}

func worktreeIsRegistered(e *config.Env, dir string) bool {
	out, err := config.RunOut("git", "-C", e.RepoDir, "worktree", "list", "--porcelain")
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

func RemoveStaleWorktree(dir string) error {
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

func clearStaleWorktree(e *config.Env, dir string) error {
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	registered := worktreeIsRegistered(e, dir)
	status, dirty, unreadable := WorktreeStatus(dir)
	if dirty {
		return &DirtyWorktreeError{Dir: dir, Status: status, Registered: registered}
	}
	if unreadable && registered {
		return &DirtyWorktreeError{Dir: dir, Registered: true, unreadable: true}
	}
	if !registered {
		return RemoveStaleWorktree(dir)
	}
	return RemoveSessionWorktree(e, dir)
}

func SnapshotDirtyWorktree(e *config.Env, dir, n string) string {
	if err := os.MkdirAll(e.LogDir, 0o755); err != nil {
		return ""
	}
	var b strings.Builder
	if out, err := config.RunOut("git", "-C", dir, "status", "--porcelain"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "$ git -C %s status --porcelain\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	if out, err := config.RunOut("git", "-C", dir, "diff"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "\n$ git -C %s diff\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	if out, err := config.RunOut("git", "-C", dir, "diff", "--cached"); err == nil && strings.TrimSpace(out) != "" {
		fmt.Fprintf(&b, "\n$ git -C %s diff --cached\n%s\n", dir, strings.TrimRight(out, "\n"))
	}
	stamp := time.Now().Format("20060102-150405")
	path := filepath.Join(e.LogDir, fmt.Sprintf("issue-%s-%s-wip.log", n, stamp))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		return ""
	}
	return path
}

// RescueDirtyWorktree makes a dirty slot worktree reseedable (#615): the
// uncommitted work of a dead session gets two copies before anything is
// wiped — a wip snapshot log (SnapshotDirtyWorktree) and an issue-labeled
// entry on the shared stash (stash entries live on the common gitdir, so
// they survive the worktree reseed). A missing or already-clean tree is a
// no-op nil with an empty snapshot. The tree staying dirty or unreadable
// after the stash is an error — a tree the drainer still refuses to wipe.
func RescueDirtyWorktree(e *config.Env, dir, n string) (string, error) {
	_, dirty, unreadable := WorktreeStatus(dir)
	if !dirty && !unreadable {
		return "", nil
	}
	snapshot := SnapshotDirtyWorktree(e, dir, n)
	message := fmt.Sprintf("factory: issue #%s uncommitted work before a slot reseed — snapshot %s", n, snapshot)
	if _, err := config.RunOut("git", "-C", dir, "stash", "push", "--include-untracked", "-m", message); err != nil {
		return snapshot, fmt.Errorf("could not stash the dirty worktree %s: %v", dir, err)
	}
	if _, still, stale := WorktreeStatus(dir); still || stale {
		return snapshot, fmt.Errorf("worktree %s is unreadable or still dirty after the stash — refusing to wipe it", dir)
	}
	return snapshot, nil
}

// PrepSlotForClaim probes a slot worktree BEFORE the issue is claimed
// (#615): a dirty tree left behind by a dead session is rescued there, so
// a poisoned slot can never flip an agent-ready issue to blocked — the
// claim, the ready→working relabel and the parked issue all happen only
// after the rescue already succeeded.
func PrepSlotForClaim(e *config.Env, dir, n string) (string, error) {
	return RescueDirtyWorktree(e, dir, n)
}

// AddWorktreeForClaim reseeds a claimed slot, rescuing a dirty tree that
// shows up between the pre-claim probe and the reseed (#615): one rescue
// plus one retry; only a tree that stays dirty falls back to the caller's
// parked path, with the dirty error already carrying the rescue snapshot.
// Non-dirty failures pass through untouched. The snapshot return names the
// fallback rescue's wip log when a retry succeeded after one.
func AddWorktreeForClaim(e *config.Env, dir, ref, n string) (string, error) {
	err := WorktreeAdd(e, dir, ref)
	if err == nil {
		return "", nil
	}
	var dirty *DirtyWorktreeError
	if !errors.As(err, &dirty) {
		return "", err
	}
	snapshot, rerr := RescueDirtyWorktree(e, dir, n)
	retryErr := WorktreeAdd(e, dir, ref)
	if retryErr == nil {
		return snapshot, nil
	}
	if rerr != nil {
		dirty.Snapshot = snapshot
		return snapshot, dirty
	}
	var retryDirty *DirtyWorktreeError
	if !errors.As(retryErr, &retryDirty) {
		return snapshot, retryErr
	}
	retryDirty.Snapshot = snapshot
	return snapshot, retryDirty
}

func WorktreeAdd(e *config.Env, dir, ref string) error {
	if err := os.MkdirAll(e.WorktreeDir, 0o755); err != nil {
		return err
	}
	if err := clearStaleWorktree(e, dir); err != nil {
		return err
	}
	_, err := config.RunOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, ref)
	return err
}

func ReviewWorktreeAdd(e *config.Env, dir, head string) error {
	if err := clearStaleWorktree(e, dir); err != nil {
		return err
	}
	if _, err := config.RunOut("git", "-C", e.RepoDir, "worktree", "add", dir, head); err == nil {
		return nil
	}
	if err := RemoveStaleWorktree(dir); err != nil {
		return err
	}
	_, err := config.RunOut("git", "-C", e.RepoDir, "worktree", "add", "--detach", dir, "origin/"+head)
	return err
}

func RemoveSessionWorktree(e *config.Env, dir string) error {
	config.RunOut("git", "-C", e.RepoDir, "worktree", "remove", "--force", dir)
	if err := RemoveStaleWorktree(dir); err != nil {
		return err
	}
	config.RunOut("git", "-C", e.RepoDir, "worktree", "prune")
	if _, err := os.Stat(dir); err == nil {
		return fmt.Errorf("worktree dir %s is still present", dir)
	}
	return nil
}

func RemoveWorktreeForTask(e *config.Env, dir string) error {
	for try := 0; try < 50; try++ {
		lock, err := setup.AcquireDrainLock(e)
		if err != nil {
			return err
		}
		if lock != nil {
			defer lock.Close()
			return RemoveSessionWorktree(e, dir)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return errDrainLockBusy
}

func PruneOrphanWorktrees(e *config.Env) string {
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
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), config.SlotDirPrefix) {
			continue
		}
		b.WriteString(sweepOrphanEntry(e, entry.Name(), true))
	}
	return b.String()
}

func ListOrphanWorktrees(e *config.Env) string {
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
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), config.SlotDirPrefix) {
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
func sweepOrphanEntry(e *config.Env, name string, apply bool) string {
	var (
		dir   string
		probe func() (*os.File, error)
	)
	if name == config.RespondWorktreeDir {
		dir = e.RespondWorktreePath()
		probe = e.AcquireRespondLock
	} else {
		slot, err := strconv.Atoi(strings.TrimPrefix(name, config.SlotDirPrefix))
		if err != nil || slot < 0 {
			return ""
		}
		dir = e.SlotWorktreePath(slot)
		probe = func() (*os.File, error) { return e.AcquireSlotLock(slot) }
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
		return fmt.Sprintf("orphaned worktree %s would be removed (run: factory clean --apply)\n", dir)
	}
	// The base pruner removed the dir under the lock so a session
	// could not claim the slot in between; keep it held until after.
	defer lock.Close()
	if err := clearStaleWorktree(e, dir); err != nil {
		var dirty *DirtyWorktreeError
		if errors.As(err, &dirty) {
			return fmt.Sprintf("queue: worktrees: WARNING %s holds uncommitted work — keeping it, a human must decide\n", dir)
		}
		return fmt.Sprintf("queue: worktrees: WARNING could not remove the orphaned worktree %s (%s) — the next pass retries\n", dir, err)
	}
	return fmt.Sprintf("queue: worktrees: removed the orphaned worktree %s\n", dir)
}
