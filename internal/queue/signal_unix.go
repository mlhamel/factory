//go:build unix

package queue

import (
	"os"
	"syscall"
)

// signalExited maps a process state that ended in a POSIX signal to
// the traditional 128+sig exit code; ok is false for a normal exit or
// an unreadable state.
func signalExited(ps *os.ProcessState) (code int, ok bool) {
	ws, sysok := ps.Sys().(syscall.WaitStatus)
	if !sysok || !ws.Signaled() {
		return 0, false
	}
	return 128 + int(ws.Signal()), true
}
