// Package promptguard guards internal/queue/prompt.go,
// internal/queue/review.go, internal/queue/respond.go and
// internal/queue/drainprompt/template.go against the raw-string
// backtick constraint. promptTemplate (drainprompt's, since #1248),
// the scout/integrator templates, buildReviewPrompt's fmt.Sprintf
// template and the fmt.Sprintf session templates of
// buildConflictsPrompt and buildCIPrompt are Go raw strings, so one
// pasted backtick terminates them and leaves the file unparseable —
// the queue package and every test inside it stop compiling. This
// guard lives in its own package for exactly that reason: it parses
// the four files standalone and keeps reporting the constraint
// (instead of a bare syntax error) even when internal/queue itself
// no longer compiles.
package promptguard
