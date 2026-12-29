package setup

import (
	"os"
	"path/filepath"

	"github.com/mlhamel/factory/internal/queue/config"
)

// AcquireDrainLock opens the repo's lock file and takes an exclusive
// non-blocking flock: the single drain pass per repo across the
// machine. A held lock yields (nil, nil) — callers proceed with work
// that does not need the pass lock; a real error dries as DieError.
func AcquireDrainLock(e *Env) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(e.LockFile), 0o755); err != nil {
		return nil, config.DieError{Msg: err.Error()}
	}
	lock, err := os.OpenFile(e.LockFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666)
	if err != nil {
		return nil, config.DieError{Msg: err.Error()}
	}
	if err := config.FlockExclusiveNB(lock); err != nil {
		lock.Close()
		return nil, nil
	}
	return lock, nil
}
