//go:build !linux

package queuedrain

import "io"

func isTerminal(w io.Writer) bool {
	return false
}
