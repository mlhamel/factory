package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func RunOut(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

func WithStderr(err error) error {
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

func Query(name string, args ...string) string {
	out, _ := RunOut(name, args...)
	return out
}

func Executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode()&0o111 != 0
}
