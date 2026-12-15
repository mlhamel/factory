//go:build unix

package queue

import (
	"os"
	"syscall"
)

// flockExclusiveNB takes the non-blocking exclusive advisory flock the
// queue's locks use: acquired returns nil, busy a non-nil error.
func flockExclusiveNB(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
