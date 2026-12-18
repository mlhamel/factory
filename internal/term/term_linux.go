//go:build linux

// Package term holds the std-only terminal probes shared by internal
// consumers (queue, banner): "is this writer a real TTY?" and "how
// many rows does its screen have?" — one copy of the TCGETS and
// TIOCGWINSZ ioctls instead of one per package.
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

type winsize struct {
	Row, Col, X, Y uint16
}

// Height asks the kernel for the screen's row count with a raw
// TIOCGWINSZ ioctl; 0 when the writer is not a terminal, where a
// caller treats the answer as "no usable screen height".
func Height(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	var ws winsize
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 {
		return 0
	}
	return int(ws.Row)
}

// Width asks the kernel for the screen's column count with the same
// TIOCGWINSZ round trip; 0 when the writer is not a terminal or the
// ioctl fails, where a caller treats the answer as "unknown width".
func Width(w io.Writer) int {
	f, ok := w.(*os.File)
	if !ok {
		return 0
	}
	var ws winsize
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		f.Fd(),
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 {
		return 0
	}
	return int(ws.Col)
}
