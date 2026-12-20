package queue

import (
	"os"
	"strings"
)

const drainRotateBytes = 1 << 20

func teeDrainLog(e *Env, line string) {
	if e == nil || e.DrainFile == "" {
		return
	}
	if fi, err := os.Stat(e.DrainFile); err == nil && fi.Size() >= drainRotateBytes {
		_ = os.Rename(e.DrainFile, e.DrainFile+".1")
	}
	f, err := os.OpenFile(e.DrainFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	_, _ = f.WriteString(line)
}
