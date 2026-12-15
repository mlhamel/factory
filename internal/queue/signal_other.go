//go:build !unix

package queue

import "os"

// signalExited — non-unix targets have no POSIX signal exit: the
// wait status is a plain code.
func signalExited(ps *os.ProcessState) (code int, ok bool) { return 0, false }
