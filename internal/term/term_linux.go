//go:build linux

// Package term holds the std-only terminal probe shared by internal
// consumers (queue, banner): "is this writer a real TTY?" — one copy of
// the TCGETS syscall instead of one per package.
package term

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

// IsTerminal asks the kernel with a raw TCGETS ioctl; f.Fd() briefly takes the
// descriptor out of the runtime poller — acceptable for a one-shot startup probe.
// Anything that is not an *os.File is never a terminal.
func IsTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	var termios syscall.Termios
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TCGETS),
		uintptr(unsafe.Pointer(&termios)),
	)
	return errno == 0
}
