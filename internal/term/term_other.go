//go:build !linux

package term

import "io"

// IsTerminal reports false on platforms without the TCGETS probe.
func IsTerminal(w io.Writer) bool {
	return false
}

// Height reports 0 on platforms without the TIOCGWINSZ probe.
func Height(w io.Writer) int {
	return 0
}

// Width reports 0 on platforms without the TIOCGWINSZ probe.
func Width(w io.Writer) int {
	return 0
}
