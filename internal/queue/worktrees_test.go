package queue

import (
	"errors"
	"github.com/mlhamel/factory/internal/queue/sandbox"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func worktreeTestEnv(t *testing.T) *Env {
	t.Helper()
	pathDir := stubPath(t)
	stubBin(t, pathDir, "git", gitStubBody)
	// pathDir is PATH-only per the stubPath split contract (#413): the
	// env's RepoDir/LogDir/WorktreeDir and the git stub log live in its
	// parent, never under the stub executables dir.
	base := filepath.Dir(pathDir)
	t.Setenv("GIT_STUB_LOG", filepath.Join(base, "git.log"))
	t.Setenv("GIT_STUB_URL", "https://github.com/mlhamel/factory.git")
	return &Env{
		Repo:        "mlhamel/factory",
		Slug:        "mlhamel--factory",
		RepoDir:     base,
		LogDir:      base,
		LockFile:    filepath.Join(base, "queue.lock"),
		WorktreeDir: filepath.Join(base, "worktrees"),
		Labels:      defaultLabels,
	}
}

func seedDirtySlot(t *testing.T, e *Env, name string) string {
	t.Helper()
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("uncommitted work"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_STATUS_SLOT", name)
	return marker
}

// seedClaimFlip arms the post-claim status gate (#615): the gh stub log
// already carries the claim edit, so the git stub reports `status` dirty
// from now on — the state a slot reaches between the pre-claim probe and
// the reseed. GIT_STUB_STATUS_SLOT stays overridden while the gate holds.
func seedClaimFlip(t *testing.T, e *Env, n, status string) {
	t.Helper()
	ghLog := filepath.Join(e.LogDir, "gh.log")
	if err := os.WriteFile(ghLog, []byte("issue edit "+n+" --add-label agent-working --remove-label agent-ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GH_STUB_LOG", ghLog)
	t.Setenv("GIT_STUB_CLAIM_STATUS", status)
	t.Setenv("GIT_STUB_CLAIM_ISSUE", n)
}

func TestWorktreeAddRefusesDirtySlot(t *testing.T) {
	cases := []struct {
		name   string
		status string
		ref    string
	}{
		{"staged", "M  wip-draft.txt", "refs/remotes/origin/master"},
		{"unstaged", " M wip-draft.txt", "refs/remotes/origin/master"},
		{"untracked", "?? wip-draft.txt", "refs/remotes/origin/master"},
		{"foreign ref", "M  wip-draft.txt", "refs/remotes/origin/other-task"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := worktreeTestEnv(t)
			marker := seedDirtySlot(t, e, tc.status)
			dir := e.SlotWorktreePath(0)
			err := sandbox.WorktreeAdd(e, dir, tc.ref)
			var dirty *sandbox.DirtyWorktreeError
			if !errors.As(err, &dirty) {
				t.Fatalf("want dirtyWorktreeError, got %v", err)
			}
			if dirty.Dir != dir || dirty.Status != tc.status {
				t.Fatalf("want dir %s status %q, got dir %s status %q", dir, tc.status, dirty.Dir, dirty.Status)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("the uncommitted work was wiped: %v", err)
			}
			gitLog, err := envLog(t, "GIT_STUB_LOG")
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(gitLog, "worktree remove") || strings.Contains(gitLog, "worktree add") {
				t.Fatalf("provisioning must not touch the dirty worktree, git log:\n%s", gitLog)
			}
		})
	}
}

func TestWorktreeAddProvisionsCleanSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	t.Setenv("GIT_STUB_STATUS_SLOT", "")
	dir := e.SlotWorktreePath(0)
	if err := sandbox.WorktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
		t.Fatalf("a clean slot must provision normally: %v", err)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "worktree add --detach") {
		t.Fatalf("want the worktree add, git log:\n%s", gitLog)
	}
}

func TestReviewWorktreeAddRefusesDirtySlot(t *testing.T) {
	e := worktreeTestEnv(t)
	marker := seedDirtySlot(t, e, "?? wip-draft.txt")
	dir := e.SlotWorktreePath(0)
	err := sandbox.ReviewWorktreeAdd(e, dir, "other-task")
	var dirty *sandbox.DirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("want dirtyWorktreeError, got %v", err)
	}
	if dirty.Status != "?? wip-draft.txt" {
		t.Fatalf("want status %q, got %q", "?? wip-draft.txt", dirty.Status)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the uncommitted work was wiped: %v", err)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "worktree add") {
		t.Fatalf("the fallback re-add must not run against a dirty worktree, git log:\n%s", gitLog)
	}
}

func TestWorktreeAddRecoversCleanStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("stale but clean"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sandbox.WorktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
		t.Fatalf("a clean stale slot must be wiped and provisioned: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the clean stale worktree must be removed before re-adding: %v", err)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "worktree add --detach") {
		t.Fatalf("the session must start from a fresh worktree add, git log:\n%s", gitLog)
	}
}

func TestWorktreeAddRecoversRegisteredCleanStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "stale.txt")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_WORKTREE_LIST", "worktree "+dir)
	if err := sandbox.WorktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
		t.Fatalf("a registered clean stale slot must be recovered: %v", err)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("the registered clean worktree must be removed: %v", err)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "worktree remove --force") || !strings.Contains(gitLog, "worktree prune") {
		t.Fatalf("a registered worktree must be removed through git, git log:\n%s", gitLog)
	}
}

func TestWorktreeAddPreservesRegisteredDirtyStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("uncommitted work"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_WORKTREE_LIST", "worktree "+dir)
	t.Setenv("GIT_STUB_STATUS_SLOT", "?? wip-draft.txt")
	err := sandbox.WorktreeAdd(e, dir, "refs/remotes/origin/master")
	var dirty *sandbox.DirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("want dirtyWorktreeError, got %v", err)
	}
	if !dirty.Registered {
		t.Fatalf("the porcelain listing marks the worktree registered")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the WIP was wiped: %v", err)
	}
}

func TestRemoveStaleWorktreeTightensPerms(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "slot-0")
	nested := filepath.Join(dir, "mod-cache")
	locked := filepath.Join(nested, "locked-pkg")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "blob.txt"), []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{dir, nested, locked} {
		if err := os.Chmod(d, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	if err := sandbox.RemoveStaleWorktree(dir); err != nil {
		t.Fatalf("the chmod walk must recover read-only trees: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the read-only tree must be gone: %v", err)
	}
}

func TestPruneKeepsDirtyStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	marker := seedDirtySlot(t, e, "?? wip-draft.txt")
	out := sandbox.PruneOrphanWorktrees(e)
	if !strings.Contains(out, "holds uncommitted work — keeping it, a human must decide") {
		t.Fatalf("the dirty stale slot must be kept and reported, got:\n%s", out)
	}
	if strings.Contains(out, "removed the orphaned worktree") {
		t.Fatalf("a dirty slot must never be wiped by the prune, got:\n%s", out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the WIP was wiped: %v", err)
	}
}

func TestPruneRemovesCleanStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := sandbox.PruneOrphanWorktrees(e)
	if !strings.Contains(out, "removed the orphaned worktree") {
		t.Fatalf("a clean stale slot must be swept, got:\n%s", out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the clean stale slot must be gone: %v", err)
	}
}

func TestRescueDirtyWorktreeLeavesCleanSlotAlone(t *testing.T) {
	e := worktreeTestEnv(t)
	t.Setenv("GIT_STUB_STATUS_SLOT", "")
	dir := e.SlotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	snapshot, err := sandbox.RescueDirtyWorktree(e, dir, "42")
	if err != nil {
		t.Fatalf("a clean slot must not be rescued: %v", err)
	}
	if snapshot != "" {
		t.Fatalf("a clean slot must not produce a snapshot, got %s", snapshot)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "stash") {
		t.Fatalf("a clean slot must never touch the shared stash, git log:\n%s", gitLog)
	}
	snaps, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-wip.log"))
	if len(snaps) != 0 {
		t.Fatalf("a clean slot must not write a wip snapshot: %v", snaps)
	}
}

func TestRescueDirtyWorktreeSnapshotsAndStashes(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? wip-draft.txt")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.RescueDirtyWorktree(e, dir, "42")
	if err != nil {
		t.Fatalf("a stash-backed rescue must succeed: %v", err)
	}
	if snapshot == "" {
		t.Fatal("the rescue must keep a wip snapshot")
	}
	data, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("the snapshot must be kept on disk: %v", err)
	}
	if !strings.Contains(string(data), "?? wip-draft.txt") {
		t.Fatalf("the snapshot must record the dirty status, got:\n%s", data)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "stash push --include-untracked") ||
		!strings.Contains(gitLog, "issue #42 uncommitted work before a slot reseed — snapshot "+snapshot) {
		t.Fatalf("the stash must be issue-labeled and carry the snapshot path, git log:\n%s", gitLog)
	}
}

func TestRescueDirtyWorktreeKeepsSnapshotWhenStashFails(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? wip-draft.txt")
	t.Setenv("GIT_STUB_STASH_RC", "1")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.RescueDirtyWorktree(e, dir, "42")
	if err == nil {
		t.Fatal("a failed stash must surface as an error")
	}
	if !strings.Contains(err.Error(), "could not stash the dirty worktree "+dir+": exit status 1") {
		t.Fatalf("want the stash failure message, got: %v", err)
	}
	if snapshot == "" {
		t.Fatal("the rescue must keep a wip snapshot")
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("the snapshot must survive the stash failure: %v", err)
	}
}

func TestRescueDirtyWorktreeRefusesStillDirtyTree(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? wip-draft.txt")
	t.Setenv("GIT_STUB_STASH_KEEP_DIRTY", "1")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.RescueDirtyWorktree(e, dir, "42")
	if err == nil {
		t.Fatal("a tree still dirty after the stash must be an error")
	}
	if !strings.Contains(err.Error(), dir+" is unreadable or still dirty after the stash — refusing to wipe it") {
		t.Fatalf("want the still-dirty message, got: %v", err)
	}
	if _, err := os.Stat(snapshot); err != nil {
		t.Fatalf("the snapshot must be kept alongside the refusal: %v", err)
	}
}

func TestClaimWorktreeAddRescuesDirtyAtClaim(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? claimed-wip.txt")
	seedClaimFlip(t, e, "42", "?? claimed-wip.txt")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.AddWorktreeForClaim(e, dir, "refs/remotes/origin/master", "42")
	if err != nil {
		t.Fatalf("a claim-time dirty tree must be rescued and reseeded: %v", err)
	}
	if snapshot == "" {
		t.Fatal("the rescue must keep a wip snapshot")
	}
	data, err := os.ReadFile(snapshot)
	if err != nil {
		t.Fatalf("the snapshot must be kept on disk: %v", err)
	}
	if !strings.Contains(string(data), "?? claimed-wip.txt") {
		t.Fatalf("the snapshot must record the claim-time status, got:\n%s", data)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "stash push --include-untracked") || !strings.Contains(gitLog, "worktree add --detach") {
		t.Fatalf("the rescue must stash then reseed once, git log:\n%s", gitLog)
	}
	if strings.Count(gitLog, "worktree add --detach") != 1 {
		t.Fatalf("a rescued claim reseed must add the worktree exactly once, git log:\n%s", gitLog)
	}
}

func TestClaimWorktreeAddBlocksStickyDirtyAtClaim(t *testing.T) {
	e := worktreeTestEnv(t)
	seedDirtySlot(t, e, "?? claimed-wip.txt")
	seedClaimFlip(t, e, "42", "?? claimed-wip.txt")
	t.Setenv("GIT_STUB_STASH_RC", "1")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.AddWorktreeForClaim(e, dir, "refs/remotes/origin/master", "42")
	var dirty *sandbox.DirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("want dirtyWorktreeError, got %v", err)
	}
	if dirty.Snapshot == "" {
		t.Fatal("the dirty error must carry the fallback rescue's snapshot")
	}
	if snapshot == "" {
		t.Fatal("the fallback rescue must keep a wip snapshot")
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "worktree add") {
		t.Fatalf("a stuck dirty-at-claim tree must never be reseeded, git log:\n%s", gitLog)
	}
}

func TestClaimWorktreeAddPassesNonDirtyFailureThrough(t *testing.T) {
	e := worktreeTestEnv(t)
	t.Setenv("GIT_STUB_STATUS_SLOT", "")
	t.Setenv("GIT_STUB_WORKTREE_DETACH_RC", "1")
	dir := e.SlotWorktreePath(0)
	snapshot, err := sandbox.AddWorktreeForClaim(e, dir, "refs/remotes/origin/master", "42")
	if err == nil {
		t.Fatal("the worktree add failure must pass through")
	}
	var dirty *sandbox.DirtyWorktreeError
	if errors.As(err, &dirty) {
		t.Fatalf("a non-dirty failure must not be rewrapped, got: %v", err)
	}
	if snapshot != "" {
		t.Fatalf("a non-dirty failure must not rescue, got snapshot %s", snapshot)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "stash") {
		t.Fatalf("a non-dirty failure must not touch the shared stash, git log:\n%s", gitLog)
	}
}
