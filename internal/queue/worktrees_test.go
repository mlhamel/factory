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
