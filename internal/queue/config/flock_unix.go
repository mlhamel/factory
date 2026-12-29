//go:build unix

package config

import (
	"os"
	"syscall"
)

// FlockExclusiveNB takes the non-blocking exclusive advisory flock the
// queue's locks use: acquired returns nil, busy a non-nil error.
func FlockExclusiveNB(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
