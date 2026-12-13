// Package spinner is the working-feedback widget shared by internal
// consumers: one rotating frame line that says a long-running command is
// alive instead of stuck. Frames go to stderr only — never stdout, never a
// session log — and only when the sink is an interactive TTY with NO_COLOR
// unset: exactly theme.For's gate, on the same term.IsTerminal probe. A
// gated-off spinner is inert — it writes nothing and every call is a safe
// no-op, so callers wire it without a TTY branch of their own.
package spinner

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/mlhamel/factory/internal/term"
)

// The braille rotation: ten light frames, one rune each — the pace a TTY
// reader expects at the default tick.
var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// Frame returns frame i of the braille rotation, wrapping around the
// slice length — the one frame the live view prints inside its own
// redraw (the animated Spinner is stderr-only and cannot decorate the
// watch frame on stdout).
func Frame(i int) string { return frames[i%len(frames)] }

// defaultInterval is the frame tick; tests pin faster schedules through
// start() so they never wait on a real one.
const defaultInterval = 100 * time.Millisecond

// Probe is the terminal check behind the gate, split out so tests pin it —
// the theme.Probe pattern. Nothing else in the package decides TTY-ness.
var Probe = func(w io.Writer) bool { return term.IsTerminal(w) }

// stderr is the frame sink: every spinner byte goes here and nowhere else —
// Start takes no writer, so stdout and log files are unreachable by
// construction. Tests swap it to observe the frames.
var stderr io.Writer = os.Stderr

// SetSink swaps the frame sink and returns the func that restores it. It
// exists so cross-package tests can observe the frames without owning the
// process stderr — same role as Probe above; serial use only.
func SetSink(w io.Writer) (restore func()) {
	old := stderr
	stderr = w
	return func() { stderr = old }
}

// Spinner animates one frame line on stderr and erases it at each state
// change (Pause, Stop) so output around it stays clean. All methods are
// safe from any goroutine, safe to call on an inert or stopped spinner,
// and Stop is idempotent.
type Spinner struct {
	w        io.Writer
	msg      string
	interval time.Duration
	frame    int

	// started distinguishes a gate-passing spinner (loop running) from an
	// inert one, whose calls are all no-ops.
	started bool

	mu      sync.Mutex
	paused  bool
	stopped bool
	width   int // visible runes of the line currently on screen
	done    chan struct{}
}

// Start turns the spinner on for msg: one frame line on stderr, only when
// the sink is an interactive TTY and NO_COLOR is unset — an inert spinner
// otherwise. Contract: Stop when done, and Pause/Resume around any output
// of the caller's own, so frames never interleave with it.
func Start(msg string) *Spinner {
	return start(stderr, msg, defaultInterval)
}

// start is the observable seam: the tests drive it directly with their own
// sink and schedule.
func start(w io.Writer, msg string, interval time.Duration) *Spinner {
	s := &Spinner{w: w, msg: msg, interval: interval}
	if !Probe(w) || os.Getenv("NO_COLOR") != "" {
		return s
	}
	s.mu.Lock()
	s.started = true
	s.done = make(chan struct{})
	s.drawLocked()
	s.mu.Unlock()
	go s.loop()
	return s
}

// Update swaps the message under a running spinner: the old line is erased
// first, so no residue of the previous text survives a shorter message. On
// a paused spinner it only swaps the text; Resume redraws it.
func (s *Spinner) Update(msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msg = msg
	if !s.started || s.stopped || s.paused {
		return
	}
	s.clearLocked()
	s.drawLocked()
}

// Pause erases the frame line and hushes the frames, so the caller's own
// output — tick lines, tables — lands on a clean line; Resume brings the
// frames back. Inert, paused and stopped spinners are no-ops.
func (s *Spinner) Pause() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.stopped || s.paused {
		return
	}
	s.paused = true
	s.clearLocked()
}

// Resume picks the frames back up where Pause hushed them.
func (s *Spinner) Resume() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.stopped || !s.paused {
		return
	}
	s.paused = false
	s.drawLocked()
}

// Stop ends the spinner and erases the frame line — the last bytes Stop
// writes are the clear, so no frame residue survives on screen. Idempotent.
func (s *Spinner) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started || s.stopped {
		return
	}
	s.stopped = true
	close(s.done)
	s.clearLocked()
}

func (s *Spinner) loop() {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			s.mu.Lock()
			if !s.stopped && !s.paused {
				s.drawLocked()
			}
			s.mu.Unlock()
		}
	}
}

// drawLocked prints the next frame over the old line ("\r" puts the cursor
// at column zero, so the tick overwrites in place). Callers hold s.mu.
func (s *Spinner) drawLocked() {
	line := frames[s.frame%len(frames)]
	if s.msg != "" {
		line += " " + s.msg
	}
	s.frame++
	s.width = utf8.RuneCountInString(line)
	fmt.Fprint(s.w, "\r"+line)
}

// clearLocked blanks the on-screen line: carriage return, spaces over the
// old text, carriage return back to column zero. Escape-free, so it works
// on any TTY the plain-output gate lets it reach. Callers hold s.mu.
func (s *Spinner) clearLocked() {
	if s.width == 0 {
		return
	}
	fmt.Fprint(s.w, "\r"+strings.Repeat(" ", s.width)+"\r")
	s.width = 0
}
