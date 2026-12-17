package queue

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func runOut(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

// runOutRaw is runOut without the trailing-newline trim: byte-exact
// stdout for plumbing that compares blobs whole (`git show :<path>`,
// `git show HEAD:<path>` — a trimmed final newline would misjudge
// content identical except for its terminator).
func runOutRaw(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).Output()
}

// runOutEnv is runOut with the command's env replaced.
func runOutEnv(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, err := cmd.Output()
	return strings.TrimRight(string(out), "\n"), err
}

func runCombined(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

// runCombinedEnv is runCombined with the command's env replaced —
// the gh dispatcher's combined spawns (issue artifacts, label sync)
// need the minted token riding in the env, not the ambient one
// (#881).
func runCombinedEnv(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

// runCombinedDir is runCombined with the command running in dir — the
// lint gate reads `make lint` out of its detached scratch worktree this
// way.
func runCombinedDir(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

func withStderr(err error) error {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return err
	}
	msg := strings.TrimRight(string(exitErr.Stderr), "\n")
	if msg == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, msg)
}

func query(name string, args ...string) string {
	out, _ := runOut(name, args...)
	return out
}

func lookPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}
