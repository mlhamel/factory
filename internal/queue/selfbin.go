package queue

import (
	"os"
	"path/filepath"
)

// Issue #511: the respond watch loop tracks the factory binary it
// runs. An install replaces that file; when it does, the loop quits
// right after a tick and systemd's Restart=always re-execs the
// service on the new binary — no manual systemctl restart, and never
// mid-tick, so an in-flight response session is interrupted by
// nothing. A manually started loop (no systemd) only prints a note.

// stampNanosPerSec splits the stamp's mtime into the env-file wire
// pair (sec, nsec): formatBinaryStamp and parseBinaryStamp share it so
// the stored line keeps its #726 shape across the #842 targets.
const stampNanosPerSec int64 = 1_000_000_000

type binaryStamp struct {
	path  string
	inode uint64
	size  int64
	// mtime in nanoseconds since the epoch (issue #842):
	// os.Stat's ModTime is portable, while the raw field differs
	// per target — Mtim on linux, Mtimespec on darwin, nothing
	// comparable on windows.
	mtime int64
}

// mtimeParts renders the wire pair from the stored nanoseconds.
func (s binaryStamp) mtimeParts() (sec, nsec int64) {
	return s.mtime / stampNanosPerSec, s.mtime % stampNanosPerSec
}

// stampBinary stamps the running executable, resolving a symlinked
// install to its real file like selfBinary does for the unit's
// ExecStart. A path that resolves but fails to stat — the install
// window between unlink and copy — returns a path-only stamp so the
// watch stays armed there.
func stampBinary() (binaryStamp, error) {
	path, err := os.Executable()
	if err != nil {
		return binaryStamp{}, err
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		path = resolved
	}
	stamp, err := stampFile(path)
	if err != nil {
		return binaryStamp{path: path}, err
	}
	return stamp, nil
}

func stampFile(path string) (binaryStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return binaryStamp{}, err
	}
	inode, err := stampInode(info)
	if err != nil {
		return binaryStamp{}, err
	}
	return binaryStamp{path: path, inode: inode, size: info.Size(), mtime: info.ModTime().UnixNano()}, nil
}

// changed re-stats the stamped file: a different inode, size or mtime
// means an install replaced the binary. A missing file is not a
// change — the in-memory copy keeps serving and the stamp stays armed
// so the pickup fires when a later install puts the file back.
func (s binaryStamp) changed() bool {
	cur, err := stampFile(s.path)
	if err != nil {
		return false
	}
	return cur != s
}

func underSystemd() bool {
	return os.Getenv("INVOCATION_ID") != ""
}

// binaryWatch carries the stamp across one watch loop's ticks.
type binaryWatch struct {
	stamp binaryStamp
	off   bool
}

func newBinaryWatch() binaryWatch {
	// A failed initial stat stays armed as a path-only stamp:
	// changed() keeps returning false while the file is missing and
	// fires when an install puts a file back at the executable's
	// path. A path that never resolves leaves the watch disarmed —
	// there is nothing to watch.
	stamp, _ := stampBinary()
	return binaryWatchFor(stamp)
}

func binaryWatchFor(stamp binaryStamp) binaryWatch {
	if stamp.path == "" {
		return binaryWatch{off: true}
	}
	return binaryWatch{stamp: stamp, off: false}
}

// check runs once per tick boundary, after the tick finished and
// before the sleep — the one place where no session can be in flight:
// the tick closes its lock before running the session and this runs
// only when the tick returned. It returns "" (nothing), "exit" (under
// systemd: print the note and quit so Restart=always re-execs the new
// binary) or "note" (no systemd: print the manual-restart note and
// keep watching).
func (w *binaryWatch) check() string {
	if w.off || !w.stamp.changed() {
		return ""
	}
	w.off = true
	if underSystemd() {
		return "exit"
	}
	return "note"
}
