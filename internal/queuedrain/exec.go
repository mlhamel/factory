package queuedrain

import (
	"os"
	"os/exec"
	"strings"
)

func runOut(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).Output()
	return strings.TrimRight(string(out), "\n"), err
}

func runCombined(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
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
