package config

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// vtrace is the live stderr tracer behind the queue verbs' `-v` flag: each
// step with its elapsed time, every gh invocation with args, outcome
// and duration, disk reads, and an end summary. A nil *vtrace is a
// no-op, so call sites never branch: the methods only start the
// package-internal verbs (status, list).
type vtrace struct {
	w     io.Writer
	verb  string
	start time.Time
	// mu serializes counters and trace lines: list renders its rows
	// from a bounded errgroup pool, so several goroutines can arrive
	// at one vtrace concurrently.
	mu    sync.Mutex
	steps int
	gh    int
	disks int
}

// StartTrace arms the tracer for one verb call — nil unless
// --verbose was given and a stderr writer is wired. The previous
// tracer is always dropped first: a reused Env must not carry a
// stale tracer into a quiet run.
func (e *Env) StartTrace(verb string) *vtrace {
	e.trace = nil
	if !e.Verbose || e.TraceOut == nil {
		return nil
	}
	t := &vtrace{w: e.TraceOut, verb: verb, start: time.Now()}
	fmt.Fprintf(t.w, "queue: %s: verbose\n", verb)
	e.trace = t
	return t
}

// done closes one named step, printing its elapsed time.
func (t *vtrace) Done(name string, started time.Time) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.steps++
	fmt.Fprintf(t.w, "queue: %s: %s done in %s\n", t.verb, name, elapsedText(time.Since(started)))
}

// gh logs one gh invocation: joined args, outcome, duration.
func (t *vtrace) ghLog(args []string, started time.Time, err error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.gh++
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	fmt.Fprintf(t.w, "queue: %s: gh %s — %s in %s\n",
		t.verb, strings.Join(args, " "), outcome, elapsedText(time.Since(started)))
}

// tokenMint logs one token-helper mint: the helper args, outcome,
// duration. A mint is not a gh call — it never enters the summary's
// gh-call tally — but --verbose still shows it, so a run's trace
// tells the mints apart from the gh invocations they feed (#881).
func (t *vtrace) tokenMint(args []string, started time.Time, err error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	outcome := "ok"
	if err != nil {
		outcome = "error"
	}
	fmt.Fprintf(t.w, "queue: %s: mint %s — %s in %s\n",
		t.verb, strings.Join(args, " "), outcome, elapsedText(time.Since(started)))
}

// disk logs one disk read or write; grouped readers pass the count
// in the detail text, e.g. "3 session logs in /logs".
func (t *vtrace) Disk(detail string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.disks++
	fmt.Fprintf(t.w, "queue: %s: disk read %s\n", t.verb, detail)
}

// summary prints the end-of-run counts line.
func (t *vtrace) Summary() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.w, "queue: %s: done — %d steps · %d gh calls · %d disk ops · %s total\n",
		t.verb, t.steps, t.gh, t.disks, elapsedText(time.Since(t.start)))
}

func elapsedText(d time.Duration) string {
	if d < time.Millisecond {
		return "<1ms"
	}
	if d < 10*time.Millisecond {
		return fmt.Sprintf("%.1fms", float64(d)/float64(time.Millisecond))
	}
	return d.Round(time.Millisecond).String()
}

// Nil-safe trace forwards for cross-package callers: queue sites reach
// these through the Env without holding a *vtrace local, and a nil
// trace (tracing off) must be a no-op (#1183).
func (e *Env) TraceGhLog(args []string, started time.Time, err error) {
	if e.trace == nil {
		return
	}
	e.trace.ghLog(args, started, err)
}

func (e *Env) TraceDisk(detail string) {
	if e.trace == nil {
		return
	}
	e.trace.Disk(detail)
}

func (e *Env) TraceTokenMint(args []string, started time.Time, err error) {
	if e.trace == nil {
		return
	}
	e.trace.tokenMint(args, started, err)
}
