//go:build linux

package term

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

// disableEcho flips the one echo flag off for f's line discipline and
// returns the restore call. ok is false when f is not a TTY (pipes,
// regular files, captured test input) — nothing can echo there, so the
// caller takes the plain read; a genuine ioctl failure also lands here
// as an error.
func disableEcho(f *os.File) (restore func(), ok bool, err error) {
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&termios)),
	)
	if errno != 0 {
		return nil, false, nil
	}
	saved := termios
	termios.Lflag &^= syscall.ECHO
	_, _, errno = syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TCSETS),
		uintptr(unsafe.Pointer(&termios)),
	)
	if errno != 0 {
		return nil, false, fmt.Errorf("cannot turn terminal echo off: %v", errno)
	}
	return func() {
		_, _, errno := syscall.Syscall(
			syscall.SYS_IOCTL,
			f.Fd(),
			uintptr(syscall.TCSETS),
			uintptr(unsafe.Pointer(&saved)),
		)
		_ = errno // nothing actionable at restore time; TCSETS failed means the prior state stays
	}, true, nil
}
