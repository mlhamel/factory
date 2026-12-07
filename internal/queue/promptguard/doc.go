// Package promptguard guards internal/queue/prompt.go against the raw-string
// backtick constraint. promptTemplate is a Go raw string, so one pasted
// backtick terminates it and leaves prompt.go unparseable — the queue
// package and every test inside it stop compiling. This guard lives in its
// own package for exactly that reason: it parses prompt.go standalone and
// keeps reporting the constraint (instead of a bare syntax error) even when
// internal/queue itself no longer compiles.
package promptguard
