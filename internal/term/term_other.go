//go:build !linux

package term

import "io"

// IsTerminal reports false on platforms without the TCGETS probe.
func IsTerminal(w io.Writer) bool {
	return false
}
