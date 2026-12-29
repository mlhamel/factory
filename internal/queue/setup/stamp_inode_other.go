//go:build !unix

package setup

import "os"

// StampInode — targets without the unix Stat_t expose no inode: the
// stamp's inode sticks at zero and size plus mtime carry the drift
// check.
func StampInode(info os.FileInfo) (uint64, error) { return 0, nil }
