//go:build unix

package queue

import (
	"fmt"
	"os"
	"syscall"
)

// stampInode extracts the inode the drift check diffs. Only the inode
// needs the raw Stat_t — the mtime rides os.Stat's ModTime, whose type
// hides the per-target layout (Mtim on linux, Mtimespec on darwin;
// issue #842's cross-compiles).
func stampInode(info os.FileInfo) (uint64, error) {
	raw, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, fmt.Errorf("stat %s: unsupported system", info.Name())
	}
	return raw.Ino, nil
}
