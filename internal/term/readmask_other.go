//go:build !linux

package term

import (
	"fmt"
	"os"
	"runtime"
)

// disableEcho for the non-linux build: no probe, no flip. It always
// errors, and the error is the whole ReadMasked refusal — masked input
// cannot exist where echo cannot be suppressed — naming the platform
// and the remedy: pre-seed the choices so no prompt runs. (Unreachable
// through the queue prompt path — its TTY probe is false on every
// non-linux platform, so prompts never open there; ReadMasked returns
// the error before any caller can rely on the restore contract.)
func disableEcho(f *os.File) (restore func(), ok bool, err error) {
	return nil, false, fmt.Errorf("masked key input is not supported on %s — pre-seed the provider and key (flags/env) or run setup on Linux (native or WSL2)", runtime.GOOS)
}
