//go:build !linux

package term

import (
	"fmt"
	"os"
	"runtime"
)

// ReadMasked has no echo-suppressing probe on this platform: the
// factory's interactive surface runs on Linux (native or WSL2), and a
// plain read on a real TTY elsewhere would echo the typed secret to the
// screen — the one outcome masked input exists to rule out. The error
// names the remedy: pre-seed the choices so no prompt runs. (Unreachable
// through the queue prompt path — its TTY probe is false on every
// non-linux platform, so prompts never open there.)
func ReadMasked(f *os.File) (string, error) {
	return "", fmt.Errorf("masked key input is not supported on %s — pre-seed the provider and key (flags/env) or run setup on Linux (native or WSL2)", runtime.GOOS)
}

// disableEcho for the non-linux build: no probe, no flip — ReadMasked
// above errors before any caller can rely on the restore contract.
func disableEcho(f *os.File) (restore func(), ok bool, err error) {
	return nil, false, fmt.Errorf("terminal echo suppression is not supported on %s", runtime.GOOS)
}
