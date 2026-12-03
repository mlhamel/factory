//go:build !linux

package queue

import "io"

func isTerminal(w io.Writer) bool {
	return false
}
