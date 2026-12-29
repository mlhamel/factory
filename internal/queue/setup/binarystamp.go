package setup

import "os"

// Issue #511: the respond watch loop tracks the factory binary it
// runs. An install replaces that file; when it does, the loop quits
// right after a tick and systemd's Restart=always re-execs the
// service on the new binary — no manual systemctl restart, and never
// mid-tick, so an in-flight response session is interrupted by
// nothing. A manually started loop (no systemd) only prints a note.

// StampNanosPerSec splits the stamp's mtime into the env-file wire
// pair (sec, nsec): FormatBinaryStamp and parseBinaryStamp share it so
// the stored line keeps its #726 shape across the #842 targets.
const StampNanosPerSec int64 = 1_000_000_000

type BinaryStamp struct {
	Path  string
	Inode uint64
	Size  int64
	// Mtime in nanoseconds since the epoch (issue #842):
	// os.Stat's ModTime is portable, while the raw field differs
	// per target — Mtim on linux, Mtimespec on darwin, nothing
	// comparable on windows.
	Mtime int64
}

// MtimeParts renders the wire pair from the stored nanoseconds.
func (s BinaryStamp) MtimeParts() (sec, nsec int64) {
	return s.Mtime / StampNanosPerSec, s.Mtime % StampNanosPerSec
}

func StampFile(path string) (BinaryStamp, error) {
	info, err := os.Stat(path)
	if err != nil {
		return BinaryStamp{}, err
	}
	inode, err := StampInode(info)
	if err != nil {
		return BinaryStamp{}, err
	}
	return BinaryStamp{Path: path, Inode: inode, Size: info.Size(), Mtime: info.ModTime().UnixNano()}, nil
}

// Changed re-stats the stamped file: a different inode, size or mtime
// means an install replaced the binary. A missing file is not a
// change — the in-memory copy keeps serving and the stamp stays armed
// so the pickup fires when a later install puts the file back.
func (s BinaryStamp) Changed() bool {
	cur, err := StampFile(s.Path)
	if err != nil {
		return false
	}
	return cur != s
}
