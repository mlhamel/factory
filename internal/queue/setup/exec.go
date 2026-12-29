package setup

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
)

// RunOutEnv is runOut with the command's env replaced.
func RunOutEnv(env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Env = env
	out, err := cmd.Output()
	return strings.TrimRight(string(out), "\n"), err
}

func LookPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// DockerRun runs one docker CLI call and returns stdout plus trimmed
// stderr; docker errors land on stderr, so callers quote it directly.
func DockerRun(ctx context.Context, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

func ExecNotFound(err error) bool {
	var execErr *exec.Error
	return errors.As(err, &execErr)
}
