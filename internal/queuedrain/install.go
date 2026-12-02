package queuedrain

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func serviceTemplate(e *Env) string {
	return filepath.Join(e.RepoDir, "opencode", serviceName)
}

func timerTemplate(e *Env) string {
	return filepath.Join(e.RepoDir, "opencode", timerName)
}

func renderUnit(src, root, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	rendered := bytes.ReplaceAll(data, []byte("@FACTORY_ROOT@"), []byte(root))
	return os.WriteFile(dst, rendered, 0o644)
}

func currentUser() string {
	if user := os.Getenv("USER"); user != "" {
		return user
	}
	return query("id", "-un")
}

func Install(e *Env) (string, string, error) {
	if err := checkPrereqs(e); err != nil {
		return "", "", err
	}
	if !lookPath("systemctl") {
		return "", "", fmt.Errorf("systemctl not found — copy %s and %s to ~/.config/systemd/user/ by hand", serviceTemplate(e), timerTemplate(e))
	}
	repo, ok := repoSlug(e)
	if !ok {
		return "", "", fmt.Errorf("cannot determine the repo — set QUEUE_DRAIN_REPO=owner/repo")
	}
	for _, dir := range []string{e.UnitDir, e.LogDir, filepath.Dir(e.LockFile)} {
		if err := os.MkdirAll(dir, 0o777); err != nil {
			return "", "", err
		}
	}
	root := e.RepoDir
	if !filepath.IsAbs(root) {
		if abs, err := filepath.Abs(root); err == nil {
			root = abs
		}
	}
	for _, tmpl := range []struct{ src, dst string }{
		{serviceTemplate(e), filepath.Join(e.UnitDir, serviceName)},
		{timerTemplate(e), filepath.Join(e.UnitDir, timerName)},
	} {
		if err := renderUnit(tmpl.src, root, tmpl.dst); err != nil {
			return "", "", err
		}
	}
	if err := exec.Command("systemctl", "--user", "daemon-reload").Run(); err != nil {
		return "", "", err
	}
	if err := exec.Command("systemctl", "--user", "enable", "--now", timerName).Run(); err != nil {
		return "", "", err
	}
	out := fmt.Sprintf(
		"queue-drain: installed — the timer runs a pass every 15 minutes\n"+
			"queue-drain: repo %s, checkout %s\n"+
			"queue-drain: watch it: journalctl --user -u %s -f\n"+
			"queue-drain: run one pass now: make queue-drain\n", repo, e.RepoDir, serviceName)
	if query("loginctl", "show-user", currentUser(), "-p", "Linger") != "Linger=yes" {
		hint := fmt.Sprintf("queue-drain: note — enable linger so the timer survives logout on this always-on PC:\n"+
			"queue-drain:   sudo loginctl enable-linger \"%s\"\n", currentUser())
		return out, hint, nil
	}
	return out, "", nil
}

func Uninstall(e *Env) (string, error) {
	unitService := filepath.Join(e.UnitDir, serviceName)
	unitTimer := filepath.Join(e.UnitDir, timerName)
	if lookPath("systemctl") {
		_ = exec.Command("systemctl", "--user", "disable", "--now", timerName).Run()
		_ = os.Remove(unitService)
		_ = os.Remove(unitTimer)
		_ = exec.Command("systemctl", "--user", "daemon-reload").Run()
	} else {
		_ = os.Remove(unitService)
		_ = os.Remove(unitTimer)
	}
	return fmt.Sprintf("queue-drain: removed (logs kept: %s)\n", e.LogDir), nil
}
