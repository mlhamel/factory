package setup

import (
	"github.com/mlhamel/factory/internal/queue/config"
)

// Env-construction surfaces (#1184): the Env type moved to
// internal/queue/config at #1183; the setup package keeps the bare
// `Env` spelling its moved files were written against.
type Env = config.Env
