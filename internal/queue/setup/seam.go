package setup

// Package setup carries the factory's install machinery: the guided
// setup stages (app key, provider keys, unit templates, sandbox runsc
// install), the `factory install` unit writer, the sandbox preflight
// and the runsc recipe. It is a pure move of the setup files out of
// package queue — every behavior unchanged — (#1184) with the
// queue-facing seams carried by the function variables below: they
// sit nil by default and the queue wires them in its init, so the
// dependency stays one-way (queue → setup).

// Seam to the queue's gh app dispatcher: the setup stages mint through
// the app the way every drain verb does. Nil by default; the queue's
// init assigns the real GhApp so the package can stay gh-plumbing-free.
var GhAppFn func(e *Env, args ...string) (string, error)

// Seam to the queue's combined gh spawn for the label-create step: the
// labels step needs stderr surfaced verbatim. Nil by default.
var GhAppCombinedFn func(e *Env, args ...string) (string, error)

// Seam to the queue's sandbox check: the setup preflight and install
// run the same report the `sandbox check` CLI prints. Nil by default;
// live selects the live-docker probe, pullMissing the image pulls.
var SandboxCheckFn func(e *Env, live, pullMissing bool) (string, error)
