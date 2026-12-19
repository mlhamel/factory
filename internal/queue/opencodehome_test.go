package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue/opencodeconfig"
)

// payloadFiles pins the embedded payload once per test: path → bytes.
func payloadFiles(t *testing.T) map[string][]byte {
	t.Helper()
	files, err := opencodeconfig.Files()
	if err != nil {
		t.Fatal(err)
	}
	byPath := make(map[string][]byte, len(files))
	for _, f := range files {
		if _, dup := byPath[f.Path]; dup {
			t.Fatalf("payload lists %s twice", f.Path)
		}
		byPath[f.Path] = f.Data
	}
	if len(byPath) == 0 {
		t.Fatal("payload is empty")
	}
	return byPath
}

// mustFiles asserts every payload path exists under dir with its exact
// embedded bytes.
func mustFiles(t *testing.T, dir string, byPath map[string][]byte) {
	t.Helper()
	for rel, want := range byPath {
		body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("%s missing after setup stage: %v", rel, err)
		}
		if string(body) != string(want) {
			t.Fatalf("%s drifted from the payload bytes", rel)
		}
	}
}

// treeSnapshot maps every path under a directory to a stable signature,
// mtime-sensitive for later write-nothing comparisons.
func treeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	snap := make(map[string]string)
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return rerr
		}
		st, serr := d.Info()
		if serr != nil {
			return serr
		}
		sig := d.Type().String()
		if d.Type().IsRegular() {
			body, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			sig += fmt.Sprintf(":%d:%s", st.ModTime().UnixNano(), string(body))
		}
		snap[rel] = sig
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func mustEqSnap(t *testing.T, before, after map[string]string) {
	t.Helper()
	if len(before) != len(after) {
		t.Fatalf("tree changed: %d paths before, %d after", len(before), len(after))
	}
	for rel, want := range before {
		if after[rel] != want {
			t.Fatalf("%s changed under a --check pass: %q … %q", rel, want, after[rel])
		}
	}
}

func ocRel(t *testing.T) (home, target string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	target = filepath.Join(home, ".config", "opencode")
	return home, target
}

func findOcStep(t *testing.T, step setupStep, state setupState) setupStep {
	t.Helper()
	if step.name != "opencode-config" {
		t.Fatalf("row name = %q, want opencode-config", step.name)
	}
	if state != "" && step.state != state {
		t.Fatalf("opencode-config row state = %q, want %q", step.state, state)
	}
	return step
}

// TestOpencodeConfigStageFreshWrite covers #933 AC1: on a host with no
// config home the stage writes the payload fresh — opencode.json, the
// agents, the commands (bless and new included) — and a second pass on
// the unchanged binary is a no-op.
func TestOpencodeConfigStageFreshWrite(t *testing.T) {
	_, target := ocRel(t)
	byPath := payloadFiles(t)

	lines, steps, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	step := findOcStep(t, steps, setupCreated)
	if step.fix != "" {
		t.Fatalf("created row carries a fix: %q", step.fix)
	}
	mustFiles(t, target, byPath)
	if len(lines) != 1 || !strings.Contains(lines[0], "wrote") {
		t.Fatalf("fresh write lines = %v", lines)
	}

	// The two commands the feature calls out are in the payload.
	for _, rel := range []string{"opencode.json", "agent_sssm_instructions.md", "commands/bless.md", "commands/new.md"} {
		if _, ok := byPath[rel]; !ok {
			t.Fatalf("payload lost %s", rel)
		}
	}

	// Idempotency, AC4: the unchanged binary's second pass is a no-op.
	before := treeSnapshot(t, target)
	lines, steps, err = opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupVerified)
	mustEqSnap(t, before, treeSnapshot(t, target))
	if len(lines) != 1 || !strings.Contains(lines[0], "verified") {
		t.Fatalf("no-op pass lines = %v", lines)
	}
}

// TestOpencodeConfigStageSymlinkMigration covers AC2: a config home
// symlinked into a checkout migrates to a real directory without
// content loss — extras are copied along with the payload — and the
// report names the migration.
func TestOpencodeConfigStageSymlinkMigration(t *testing.T) {
	home, target := ocRel(t)
	byPath := payloadFiles(t)

	checkout := filepath.Join(home, "checkout", "opencode")
	if err := os.MkdirAll(filepath.Join(checkout, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, data := range byPath {
		abs := filepath.Join(checkout, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	extra := func(rel string, mode os.FileMode) string {
		t.Helper()
		abs := filepath.Join(checkout, rel)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(abs, []byte("#!/bin/sh\necho tooling\n"), mode); err != nil {
			t.Fatal(err)
		}
		return abs
	}
	extra("bin/tool.sh", 0o755)
	extra("plugins/dev.js", 0o644)
	if err := os.Symlink("tool.sh", filepath.Join(checkout, "bin", "tool-link.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(checkout, target); err != nil {
		t.Fatal(err)
	}

	lines, steps, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupCreated)
	if len(lines) != 1 || !strings.Contains(lines[0], "migrated") {
		t.Fatalf("migration lines = %v", lines)
	}

	// The config home is a real directory now, with the payload bytes
	// and the checkout's extras — the link was removed, not followed.
	st, err := os.Lstat(target)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode()&os.ModeSymlink != 0 || !st.IsDir() {
		t.Fatalf("config home is not a real directory after migration: %v", st.Mode())
	}
	mustFiles(t, target, byPath)
	for _, rel := range []string{"bin/tool.sh", "plugins/dev.js", "bin/tool-link.sh"} {
		if _, err := os.Lstat(filepath.Join(target, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("extra %s lost in migration: %v", rel, err)
		}
	}
	info, err := os.Stat(filepath.Join(target, "bin", "tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("bin/tool.sh lost its exec bit in the copy: %v", info.Mode())
	}
	// The checkout's own copy is untouched.
	if _, err := os.Stat(filepath.Join(checkout, "opencode.json")); err != nil {
		t.Fatalf("checkout copy clobbered: %v", err)
	}
	link, err := os.Readlink(filepath.Join(target, "bin", "tool-link.sh"))
	if err != nil || link != "tool.sh" {
		t.Fatalf("symlink re-creation drifted: %q %v", link, err)
	}

	// The migrated home is factory-managed: the next pass is a no-op.
	_, steps, err = opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupVerified)
}

// TestOpencodeConfigStageBackup covers AC3: a pre-existing real config
// directory with user-owned payload content is backed up to
// <dir>.backup.<YYYYMMDDHHMMSS> — the path printed, the user content
// kept — before the fresh payload write.
func TestOpencodeConfigStageBackup(t *testing.T) {
	_, target := ocRel(t)
	byPath := payloadFiles(t)

	if err := os.MkdirAll(filepath.Join(target, "commands"), 0o755); err != nil {
		t.Fatal(err)
	}
	userNote := "my own tweaks live here\n"
	if err := os.WriteFile(filepath.Join(target, "my-notes.md"), []byte(userNote), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "opencode.json"), []byte("{\n  // user-owned\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	lines, steps, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupCreated)
	if len(lines) != 1 || !strings.Contains(lines[0], "backed") {
		t.Fatalf("backup lines = %v", lines)
	}
	backup := regexp.MustCompile(`` + regexp.QuoteMeta(target) + `\.backup\.[0-9]{14}$`)
	var backupPath string
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "opencode.backup.") {
			backupPath = filepath.Join(filepath.Dir(target), e.Name())
			if !backup.MatchString(backupPath) {
				t.Fatalf("backup name is not <dir>.backup.<stamp>: %s", backupPath)
			}
		}
	}
	if backupPath == "" {
		t.Fatal("no backup directory created")
	}
	if body, err := os.ReadFile(filepath.Join(backupPath, "my-notes.md")); err != nil || string(body) != userNote {
		t.Fatalf("user content not kept in the backup: %q %v", string(body), err)
	}
	mustFiles(t, target, byPath)
}

// TestOpencodeConfigStageUpgradeOverlay covers AC4's new-binary route:
// a factory-managed home missing one payload file (an older binary
// wrote fewer paths) is upgraded in place — the missing file written,
// no backup taken, everything else left as-is.
func TestOpencodeConfigStageUpgradeOverlay(t *testing.T) {
	_, target := ocRel(t)
	byPath := payloadFiles(t)

	lines, _, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	mustFiles(t, target, byPath)
	if missing := strings.Join(strings.Fields(lines[0]), " "); !strings.Contains(missing, "wrote") {
		t.Fatalf("first pass lines = %v", lines)
	}

	gone := filepath.Join(target, "commands", "new.md")
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	before := treeSnapshot(t, target)

	lines, steps, err := opencodeConfigStage(false)
	if err := err; err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupCreated)
	if len(lines) != 1 || !strings.Contains(lines[0], "missing") {
		t.Fatalf("upgrade lines = %v", lines)
	}
	mustFiles(t, target, byPath)

	// No backup was taken, and nothing outside the missing path moved.
	entries, err := os.ReadDir(filepath.Dir(target))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "opencode.backup.") {
			t.Fatal("upgrade route took a backup — it must not")
		}
	}
	after := treeSnapshot(t, target)
	delete(before, "commands/new.md")
	for rel, sig := range after {
		if rel == "commands/new.md" {
			continue
		}
		if before[rel] != sig {
			t.Fatalf("%s changed on the upgrade pass", rel)
		}
	}
	if _, ok := after["commands/new.md"]; !ok {
		t.Fatal("upgrade pass did not rewrite the missing path")
	}
}

// TestOpencodeConfigStageCheck covers AC5: a --check pass classes every
// payload path as absent / symlink / factory-managed / user-owned and
// writes nothing — on any config-home shape.
func TestOpencodeConfigStageCheck(t *testing.T) {
	byPath := payloadFiles(t)

	t.Run("missing home", func(t *testing.T) {
		_, target := ocRel(t)
		lines, steps, err := opencodeConfigStage(true)
		if err != nil {
			t.Fatal(err)
		}
		findOcStep(t, steps, setupAbsent)
		if steps.fix != "run: factory setup" {
			t.Fatalf("absent fix = %q", steps.fix)
		}
		// Per-path lines even when the whole home is missing — all
		// absent — and nothing created.
		absent := 0
		for _, line := range lines {
			if strings.Contains(line, "— absent") {
				absent++
			}
		}
		if absent != len(byPath) {
			t.Fatalf("%d absent lines for %d paths: %v", absent, len(byPath), lines)
		}
		if _, err := os.Lstat(target); !os.IsNotExist(err) {
			t.Fatalf("--check created the config home: %v", err)
		}
	})

	t.Run("factory-managed", func(t *testing.T) {
		_, target := ocRel(t)
		if _, _, err := opencodeConfigStage(false); err != nil {
			t.Fatal(err)
		}
		before := treeSnapshot(t, target)
		lines, steps, err := opencodeConfigStage(true)
		if err != nil {
			t.Fatal(err)
		}
		findOcStep(t, steps, setupVerified)
		managed := 0
		for _, line := range lines {
			if strings.Contains(line, "— factory-managed") {
				managed++
			}
		}
		if managed != len(byPath) {
			t.Fatalf("%d managed lines for %d paths: %v", managed, len(byPath), lines)
		}
		mustEqSnap(t, before, treeSnapshot(t, target))
	})

	t.Run("user-owned", func(t *testing.T) {
		_, target := ocRel(t)
		if _, _, err := opencodeConfigStage(false); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(target, "opencode.json"), []byte("{ user edit }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		before := treeSnapshot(t, target)
		lines, steps, err := opencodeConfigStage(true)
		if err != nil {
			t.Fatal(err)
		}
		findOcStep(t, steps, setupActionRequired)
		var owned bool
		for _, line := range lines {
			if strings.Contains(line, filepath.FromSlash("opencode.json")) && strings.Contains(line, "— user-owned") {
				owned = true
			}
		}
		if !owned {
			t.Fatalf("opencode.json not reported user-owned: %v", lines)
		}
		mustEqSnap(t, before, treeSnapshot(t, target))
		// No backup was staged either.
		entries, err := os.ReadDir(filepath.Dir(target))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "opencode.backup.") {
				t.Fatal("--check staged a backup")
			}
		}
	})

	t.Run("symlink home", func(t *testing.T) {
		home, target := ocRel(t)
		checkout := filepath.Join(home, "checkout", "opencode")
		if err := os.MkdirAll(checkout, 0o755); err != nil {
			t.Fatal(err)
		}
		for rel, data := range byPath {
			abs := filepath.Join(checkout, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(abs, data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(checkout, target); err != nil {
			t.Fatal(err)
		}
		before := treeSnapshot(t, home)
		lines, steps, err := opencodeConfigStage(true)
		if err != nil {
			t.Fatal(err)
		}
		findOcStep(t, steps, setupActionRequired)
		if strings.Join(lines, "\n") == "" || !strings.Contains(strings.Join(lines, "\n"), "symlink") {
			t.Fatalf("symlink shape not named: %v", lines)
		}
		mustEqSnap(t, before, treeSnapshot(t, home))
	})
}

// TestOpencodeConfigStageUntouchedShapes pins the never-clobber routes:
// a regular file at the config-home path is left alone and reported.
func TestOpencodeConfigStageUntouchedShapes(t *testing.T) {
	_, target := ocRel(t)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte("precious\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, steps, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	findOcStep(t, steps, setupActionRequired)
	if len(lines) != 1 || !strings.Contains(lines[0], "file, not a directory") {
		t.Fatalf("file-at-home lines = %v", lines)
	}
	body, err := os.ReadFile(target)
	if err != nil || string(body) != "precious\n" {
		t.Fatalf("file at the config-home path was touched: %q %v", string(body), err)
	}
}

// TestOpencodeConfigStageXDGOverride pins the config-home resolution:
// XDG_CONFIG_HOME set moves the target and the report prints the
// literal path, matching ensureOpenCodeDirs.
func TestOpencodeConfigStageXDGOverride(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := filepath.Join(home, "custom-config")
	t.Setenv("XDG_CONFIG_HOME", xdg)
	target := filepath.Join(xdg, "opencode")

	lines, _, err := opencodeConfigStage(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, "opencode.json")); err != nil {
		t.Fatalf("payload not written under the XDG override: %v", err)
	}
	if len(lines) != 1 || !strings.Contains(lines[0], target) {
		t.Fatalf("override display line = %v, want the literal %s", lines, target)
	}
}

// TestOpencodeConfigPayloadHygiene covers AC6: the payload carries no
// absolute checkout paths — none of the managed files mention the
// embedding machine's paths or a build-environment home.
func TestOpencodeConfigPayloadHygiene(t *testing.T) {
	byPath := payloadFiles(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for rel, data := range byPath {
		body := string(data)
		if strings.Contains(body, wd) {
			t.Fatalf("%s mentions the checkout path %s", rel, wd)
		}
		for _, banned := range []string{"/home/", "/Users/", "/workspace/", "/workspace"} {
			if strings.Contains(body, banned) {
				t.Fatalf("%s carries the absolute path fragment %s:\n%s", rel, banned, body)
			}
		}
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
			t.Fatalf("payload path %s is not config-home-relative", rel)
		}
	}
}
