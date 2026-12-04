//go:build !linux

package banner

import "io"

func isTerminal(w io.Writer) bool {
	return false
}
