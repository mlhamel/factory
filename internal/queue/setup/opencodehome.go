package setup

import (
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/mlhamel/factory/internal/queue/opencodeconfig"
)

// The opencode config-home stage (#933): factory setup materializes the
// embedded opencodeconfig payload — opencode.json, the agents, the
// commands and the session-instructions file — into the host's opencode
// config directory, so a binary-only host (the drainer's install) gets
// the same drain-relevant config a checkout hosts under opencode/. The
// stage runs in every setup pass: a write pass materializes or repairs
// the config home, a --check pass only classes each payload path and
// writes nothing.
//
// The routes on the config home's shape:
//
//   - directory missing: fresh write of the whole payload.
//   - symlink into a tree: the link is removed (not followed), the tree
//     it pointed at is copied whole — extras like bin/ and lib/ are
//     preserved and the checkout keeps its own copy — then the payload
//     is overlaid (#933's migration route). The payload is never
//     written through the link.
//   - dangling or unresolvable symlink: removed, then a fresh write.
//   - real directory with no user-owned payload path: only missing
//     payload paths are written (the binary-upgrade route); payload
//     paths already matching are left alone and unlisted files are
//     never touched.
//   - real directory with a user-owned payload path (or a symlink/
//     special file at one): the whole directory is backed up to
//     <dir>.backup.<YYYYMMDDHHMMSS> — the same convention
//     opencode/install.sh uses — before a fresh write; the backup path
//     is printed, nothing is silently overwritten. A stamp collision
//     aborts the pass instead of clobbering an existing backup.
//   - a regular file (or other non-directory) at the path: left alone,
//     reported as an action item.
//
// The classifier is content truth, no stamp files: a payload path is
// factory-managed when it is a regular file with byte-exact embedded
// content, absent when it is not there, and user-owned (content
// differing, symlink or special) otherwise. The stage returns the
// detail lines to print and the single consolidated-report row.

// ocPathState is one payload path's classification. The --check detail
// lines carry the four report words the feature names verbatim:
// absent, factory-managed, symlink and user-owned.
type ocPathState int

const (
	ocAbsent ocPathState = iota
	ocManaged
	ocForeignContent
	ocForeignSymlink
	ocForeignOther
)

func (s ocPathState) checkLabel() string {
	switch s {
	case ocAbsent:
		return "absent"
	case ocManaged:
		return "factory-managed"
	case ocForeignSymlink:
		return "symlink"
	default:
		return "user-owned"
	}
}

// ocConfigHome resolves the opencode config dir exactly the way
// ensureOpenCodeDirs does for the drainer state: $XDG_CONFIG_HOME when
// set, else under the home directory.
func ocConfigHome(home string) string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "opencode")
	}
	return filepath.Join(home, ".config", "opencode")
}

// ocDisplay keeps the familiar ~/.config/opencode spelling for the
// default resolution and prints the literal path for an XDG override,
// so report lines stay copy-pastable on either shape.
func ocDisplay(target, home string) string {
	if target == filepath.Join(home, ".config", "opencode") {
		return "~/.config/opencode"
	}
	return target
}

// classifyOcPath classes one payload path against the wanted bytes.
// Unreadable or special shapes classify as user-owned: the stage never
// repairs a path it cannot prove is factory-managed.
func classifyOcPath(dir, rel string, want []byte) ocPathState {
	st, err := os.Lstat(filepath.Join(dir, rel))
	switch {
	case os.IsNotExist(err):
		return ocAbsent
	case err != nil:
		return ocForeignOther
	case st.Mode()&os.ModeSymlink != 0:
		return ocForeignSymlink
	case !st.Mode().IsRegular():
		return ocForeignOther
	}
	body, err := os.ReadFile(filepath.Join(dir, rel))
	if err != nil {
		return ocForeignOther
	}
	if string(body) == string(want) {
		return ocManaged
	}
	return ocForeignContent
}

func opencodeConfigStage(check bool) ([]string, setupStep, error) {
	files, err := opencodeconfig.Files()
	if err != nil {
		return nil, setupStep{}, err
	}
	home := config.Home()
	if home == "" {
		return []string{"opencode-config: skipped (no home directory resolved)"},
			setupStep{name: "opencode-config", state: setupSkipped}, nil
	}
	target := ocConfigHome(home)
	display := ocDisplay(target, home)

	classes := make([]ocPathState, len(files))
	var managed, absent, foreign int
	for i, f := range files {
		classes[i] = classifyOcPath(target, f.Path, f.Data)
		switch classes[i] {
		case ocManaged:
			managed++
		case ocAbsent:
			absent++
		default:
			foreign++
		}
	}
	pathLines := func() []string {
		var out []string
		for i, f := range files {
			out = append(out, fmt.Sprintf("opencode-config:   %s — %s", f.Path, classes[i].checkLabel()))
		}
		return out
	}

	lst, lerr := os.Lstat(target)
	switch {
	case os.IsNotExist(lerr):
		if check {
			lines := append([]string{
				fmt.Sprintf("opencode-config: %s is missing — factory setup would write the %d payload paths", display, len(files)),
			}, pathLines()...)
			return lines, setupStep{name: "opencode-config", state: setupAbsent, fix: "run: factory setup"}, nil
		}
		if err := ocFreshWrite(files, target); err != nil {
			return nil, setupStep{}, err
		}
		return []string{
			fmt.Sprintf("opencode-config: wrote %d factory paths to %s", len(files), display),
		}, setupStep{name: "opencode-config", state: setupCreated}, nil
	case lerr != nil:
		line := fmt.Sprintf("opencode-config: cannot read %s: %v", display, lerr)
		return append([]string{line}, pathLines()...),
			setupStep{name: "opencode-config", state: setupActionRequired, fix: "review the path by hand; re-run factory setup"}, nil
	}

	switch {
	case lst.Mode()&os.ModeSymlink != 0:
		real, rerr := filepath.EvalSymlinks(target)
		if rerr != nil {
			if check {
				lines := append([]string{
					fmt.Sprintf("opencode-config: %s is a symlink whose target is gone — factory setup would remove it and write the payload", display),
				}, pathLines()...)
				return lines, setupStep{name: "opencode-config", state: setupActionRequired, fix: "run: factory setup"}, nil
			}
			if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
				return nil, setupStep{}, err
			}
			if err := ocFreshWrite(files, target); err != nil {
				return nil, setupStep{}, err
			}
			return []string{
				fmt.Sprintf("opencode-config: removed the dangling symlink at %s and wrote %d factory paths", display, len(files)),
			}, setupStep{name: "opencode-config", state: setupCreated}, nil
		}
		rst, serr := os.Stat(real)
		if serr == nil && rst.IsDir() {
			if check {
				lines := append([]string{
					fmt.Sprintf("opencode-config: %s is a symlink into %s — factory setup would migrate it to a real config directory (copying the tree it points at)", display, real),
				}, pathLines()...)
				return lines, setupStep{name: "opencode-config", state: setupActionRequired, fix: "run: factory setup"}, nil
			}
			if err := os.Remove(target); err != nil {
				return nil, setupStep{}, err
			}
			if err := ocCopyTree(real, target); err != nil {
				return nil, setupStep{}, err
			}
			if err := ocOverlay(files, target); err != nil {
				return nil, setupStep{}, err
			}
			return []string{
				fmt.Sprintf("opencode-config: migrated the symlink at %s — copied the tree it pointed at (%s) into a real directory and wrote the factory payload over it", display, real),
			}, setupStep{name: "opencode-config", state: setupCreated}, nil
		}
		return []string{
			fmt.Sprintf("opencode-config: %s is a symlink to a file — factory setup does not touch it", display),
		}, setupStep{name: "opencode-config", state: setupActionRequired, fix: "replace it with a real directory; re-run factory setup"}, nil
	case lst.Mode().IsRegular():
		return []string{
			fmt.Sprintf("opencode-config: %s is a file, not a directory — factory setup does not touch it", display),
		}, setupStep{name: "opencode-config", state: setupActionRequired, fix: "move it aside; re-run factory setup"}, nil
	}

	// A real directory: content decides the route.
	if check {
		var top string
		var state setupState
		var fix string
		switch {
		case foreign > 0:
			top = fmt.Sprintf("opencode-config: %d of %d payload paths in %s are user-owned — factory setup would back the directory up and write the payload fresh", foreign, len(files), display)
			state, fix = setupActionRequired, "run: factory setup"
		case absent > 0:
			top = fmt.Sprintf("opencode-config: %d of %d payload paths in %s are missing — factory setup would write them", absent, len(files), display)
			state, fix = setupAbsent, "run: factory setup"
		default:
			top = fmt.Sprintf("opencode-config: verified — all %d payload paths in %s are factory-managed", managed, display)
			state = setupVerified
		}
		return append([]string{top}, pathLines()...),
			setupStep{name: "opencode-config", state: state, fix: fix}, nil
	}

	switch {
	case foreign > 0:
		backup, err := ocBackup(target)
		if err != nil {
			return nil, setupStep{}, err
		}
		if err := ocFreshWrite(files, target); err != nil {
			return nil, setupStep{}, err
		}
		return []string{
			fmt.Sprintf("opencode-config: backed %s up to %s (user-owned content kept) and wrote %d fresh factory paths", display, backup, len(files)),
		}, setupStep{name: "opencode-config", state: setupCreated}, nil
	case absent > 0:
		if err := ocOverlay(files, target); err != nil {
			return nil, setupStep{}, err
		}
		return []string{
			fmt.Sprintf("opencode-config: wrote %d missing factory path(s) to %s (upgrade; nothing else touched)", absent, display),
		}, setupStep{name: "opencode-config", state: setupCreated}, nil
	default:
		return []string{
			fmt.Sprintf("opencode-config: verified — all %d payload paths in %s are factory-managed", managed, display),
		}, setupStep{name: "opencode-config", state: setupVerified}, nil
	}
}

// ocFreshWrite materializes the whole payload into target: the config
// home is created and every managed path gets its embedded bytes.
func ocFreshWrite(files []opencodeconfig.File, target string) error {
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	return ocOverlay(files, target)
}

// ocOverlay writes every payload path into target, creating the parent
// directories as needed. A path whose content already matches the
// payload is left untouched — the upgrade route writes missing files
// only, so a no-Δ pass does not churn mtimes. A payload path that is
// itself a symlink is removed first — the payload is never written
// through a link into whatever it points at.
func ocOverlay(files []opencodeconfig.File, target string) error {
	for _, f := range files {
		abs := filepath.Join(target, f.Path)
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return err
		}
		st, err := os.Lstat(abs)
		switch {
		case err == nil && st.Mode()&os.ModeSymlink != 0:
			// The payload is never written through a link
			// into whatever it points at.
			if err := os.Remove(abs); err != nil {
				return err
			}
		case err == nil && st.Mode().IsRegular():
			if body, rerr := os.ReadFile(abs); rerr == nil && string(body) == string(f.Data) {
				continue // already the payload's bytes: no mtime churn
			}
		}
		if err := os.WriteFile(abs, f.Data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// ocBackup moves the config home aside to <dir>.backup.<stamp> — the
// mv + date convention opencode/install.sh keeps — refusing a stamp
// collision instead of overwriting an existing backup.
func ocBackup(target string) (string, error) {
	backup := target + ".backup." + time.Now().Format("20060102150405")
	if _, err := os.Lstat(backup); err == nil {
		return "", fmt.Errorf("%s already exists — refusing to overwrite it; re-run to pick a new stamp", backup)
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return backup, os.Rename(target, backup)
}

// ocCopyTree copies a symlinked config home's tree into the fresh real
// directory, preserving file modes, re-creating symlinks from their
// stored text and skipping special files. The source is only read —
// the tree a checkout hosts keeps its own copy.
func ocCopyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, p)
		if rerr != nil {
			return rerr
		}
		dstPath := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			mode := fs.FileMode(0o755)
			if info, ierr := d.Info(); ierr == nil {
				mode = info.Mode().Perm()
			}
			if err := os.MkdirAll(dstPath, mode); err != nil {
				return err
			}
			return os.Chmod(dstPath, mode)
		case d.Type()&fs.ModeSymlink != 0:
			text, lerr := os.Readlink(p)
			if lerr != nil {
				return lerr
			}
			return os.Symlink(text, dstPath)
		case d.Type().IsRegular():
			mode := fs.FileMode(0o644)
			if info, ierr := d.Info(); ierr == nil {
				mode = info.Mode().Perm()
			}
			body, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			return os.WriteFile(dstPath, body, mode)
		default:
			return nil
		}
	})
}
