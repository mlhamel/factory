//go:build linux

package banner

import (
	"io"
	"os"
	"syscall"
	"unsafe"
)

// isTerminal asks the kernel with a raw TCGETS ioctl; f.Fd() briefly takes the
// descriptor out of the runtime poller — acceptable for a one-shot startup probe.
func isTerminal(w io.Writer) bool {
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
