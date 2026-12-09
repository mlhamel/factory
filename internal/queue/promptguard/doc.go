// Package promptguard guards internal/queue/prompt.go,
// internal/queue/review.go and internal/queue/respond.go against the
// raw-string backtick constraint. promptTemplate, buildReviewPrompt's
// fmt.Sprintf template and the fmt.Sprintf session templates of
// buildConflictsPrompt and buildCIPrompt are Go raw strings, so one pasted
// backtick terminates them and leaves the file unparseable — the queue
// package and every test inside it stop compiling. This guard lives in its
// own package for exactly that reason: it parses the three files standalone
// and keeps reporting the constraint (instead of a bare syntax error) even
// when internal/queue itself no longer compiles.
package promptguard
