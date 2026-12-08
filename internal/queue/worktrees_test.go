package queue

import (
	"errors"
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
	dir := e.slotWorktreePath(0)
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
			dir := e.slotWorktreePath(0)
			err := worktreeAdd(e, dir, tc.ref)
			var dirty *dirtyWorktreeError
			if !errors.As(err, &dirty) {
				t.Fatalf("want dirtyWorktreeError, got %v", err)
			}
			if dirty.dir != dir || dirty.status != tc.status {
				t.Fatalf("want dir %s status %q, got dir %s status %q", dir, tc.status, dirty.dir, dirty.status)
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
	dir := e.slotWorktreePath(0)
	if err := worktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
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
	dir := e.slotWorktreePath(0)
	err := reviewWorktreeAdd(e, dir, "other-task")
	var dirty *dirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("want dirtyWorktreeError, got %v", err)
	}
	if dirty.status != "?? wip-draft.txt" {
		t.Fatalf("want status %q, got %q", "?? wip-draft.txt", dirty.status)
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
	dir := e.slotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("stale but clean"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := worktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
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
	dir := e.slotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, "stale.txt")
	if err := os.WriteFile(stale, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_WORKTREE_LIST", "worktree "+dir)
	if err := worktreeAdd(e, dir, "refs/remotes/origin/master"); err != nil {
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
	dir := e.slotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("uncommitted work"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_WORKTREE_LIST", "worktree "+dir)
	t.Setenv("GIT_STUB_STATUS_SLOT", "?? wip-draft.txt")
	err := worktreeAdd(e, dir, "refs/remotes/origin/master")
	var dirty *dirtyWorktreeError
	if !errors.As(err, &dirty) {
		t.Fatalf("want dirtyWorktreeError, got %v", err)
	}
	if !dirty.registered {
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
	if err := removeStaleWorktree(dir); err != nil {
		t.Fatalf("the chmod walk must recover read-only trees: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the read-only tree must be gone: %v", err)
	}
}

func TestPruneKeepsDirtyStaleSlot(t *testing.T) {
	e := worktreeTestEnv(t)
	marker := seedDirtySlot(t, e, "?? wip-draft.txt")
	out := pruneOrphanWorktrees(e)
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
	dir := e.slotWorktreePath(0)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	out := pruneOrphanWorktrees(e)
	if !strings.Contains(out, "removed the orphaned worktree") {
		t.Fatalf("a clean stale slot must be swept, got:\n%s", out)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("the clean stale slot must be gone: %v", err)
	}
}
