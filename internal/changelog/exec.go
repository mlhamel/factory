package changelog

import (
	"os"
	"os/exec"
	"strings"
)

type ExecGit struct{}

func (ExecGit) Toplevel() (string, bool) {
	out, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", false
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return "", false
	}
	return root, true
}

func (ExecGit) Verify(root, ref string) bool {
	return exec.Command("git", "-C", root, "rev-parse", "--verify", "--quiet", ref).Run() == nil
}

func (ExecGit) Ancestor(root, ref, target string) bool {
	return exec.Command("git", "-C", root, "merge-base", "--is-ancestor", ref, target).Run() == nil
}

func (ExecGit) CommitTime(root, hash string) (string, bool) {
	out, err := exec.Command("git", "-C", root, "show", "-s", "--format=%ct", hash).Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

func (ExecGit) Tags(root string) []string {
	out, err := exec.Command("git", "-C", root, "tag", "--list").Output()
	if err != nil {
		return nil
	}
	var tags []string
	for _, line := range strings.Split(string(out), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			tags = append(tags, line)
		}
	}
	return tags
}

type ExecPrettier struct{}

func (ExecPrettier) OnPath() bool {
	_, err := exec.LookPath("prettier")
	return err == nil
}

func (ExecPrettier) Write(path string) error {
	cmd := exec.Command("prettier", "--write", path)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
