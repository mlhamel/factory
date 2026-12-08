package spinner

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

// stubProbe pins Probe to a fixed TTY answer and restores it on cleanup —
// the theme_test.go pattern.
func stubProbe(t *testing.T, tty bool) {
	t.Helper()
	orig := Probe
	Probe = func(io.Writer) bool { return tty }
	t.Cleanup(func() { Probe = orig })
}

// stubSink points the frame sink at a fresh buffer and restores stderr on
// cleanup; production code keeps os.Stderr.
func stubSink(t *testing.T) *bytes.Buffer {
	t.Helper()
	orig := stderr
	buf := &bytes.Buffer{}
	stderr = buf
	t.Cleanup(func() { stderr = orig })
	return buf
}

// TestGate pins the theme.For gate on the stubbed probe: frames only on a
// TTY with NO_COLOR unset, zero bytes otherwise — inert, not an error.
func TestGate(t *testing.T) {
	const clear = "\r         \r" // the initial "⠋ loading" line, 9 runes wide
	cases := []struct {
		name      string
		tty       bool
		noColor   string
		wantClear bool
	}{
		{"tty, NO_COLOR unset, draws", true, "", true},
		{"tty under NO_COLOR=1 is inert", true, "1", false},
		{"tty under NO_COLOR=0 is inert", true, "0", false},
		{"non-tty sink is inert", false, "", false},
		{"non-tty sink under NO_COLOR is inert", false, "1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NO_COLOR", tc.noColor)
			stubProbe(t, tc.tty)
			buf := stubSink(t)
			s := Start("loading")
			if s == nil {
				t.Fatal("Start must always return a usable spinner")
			}
			s.Update("done")
			s.Pause()
			s.Resume()
			s.Stop()
			s.Stop()
			if got := buf.Len() > 0; got != tc.wantClear {
				t.Fatalf("output on gated %s sink: want frames %t, got %q",
					map[bool]string{true: "on", false: "off"}[tc.wantClear],
					tc.wantClear, buf.String())
			}
			if tc.wantClear && !strings.Contains(buf.String(), clear) {
				t.Fatalf("running spinner never erased its line: %q", buf.String())
			}
		})
	}
}

// TestRealWritersInert pins the default Probe against real writers: with
// real term.IsTerminal in place, a bytes.Buffer sink is no TTY and the
// spinner must write nothing (the NO_COLOR env is unset for the run).
func TestRealWritersInert(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	buf := stubSink(t)
	s := Start("loading")
	s.Pause()
	s.Resume()
	s.Update("done")
	s.Stop()
	if buf.Len() != 0 {
		t.Fatalf("a bytes.Buffer sink is no terminal: want pure silence, got %q", buf.String())
	}
}

// TestStopEndsWithTheClear pins the clean-clear contract: the bytes after
// the last frame are exactly the erase sequence, nothing strays after it,
// and a second Stop adds nothing.
func TestStopEndsWithTheClear(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	stubProbe(t, true)
	buf := stubSink(t)
	// One-hour schedule: the loop never ticks mid-test, so every byte is
	// accounted for by explicit calls.
	s := start(buf, "loading", time.Hour)
	drawn := buf.Len()
	if drawn == 0 {
		t.Fatal("the initial frame never drew")
	}
	s.Stop()
	want := "\r" + strings.Repeat(" ", 9) + "\r"
	if got := buf.String()[drawn:]; got != want {
		t.Fatalf("after the first Stop: want the clear %q, got %q", want, got)
	}
	s.Stop()
	if got := buf.String()[drawn+len(want):]; got != "" {
		t.Fatalf("a second Stop wrote %q", got)
	}
}

// TestPauseResumeUpdateProtocol walks the caller's interleaving protocol
// byte by byte: Pause erases the line, the caller's bytes land untouched,
// Resume redraws after them, Update rerenders without residue, and Stop's
// clear is the final write.
func TestPauseResumeUpdateProtocol(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	stubProbe(t, true)
	buf := stubSink(t)
	s := start(buf, "loading", time.Hour)
	buf.Reset()

	s.Pause()
	if got, want := buf.String(), "\r"+strings.Repeat(" ", 9)+"\r"; got != want {
		t.Fatalf("Pause: want the clear %q, got %q", want, got)
	}
	buf.Reset()
	buf.WriteString("✓ step one\n") // the caller's tick line, while paused

	s.Resume()
	if got, want := buf.String(), "✓ step one\n\r⠙ loading"; got != want {
		t.Fatalf("Resume: want the redraw after the caller's bytes %q, got %q", want, got)
	}
	buf.Reset()

	s.Update("done")
	if got, want := buf.String(), "\r"+strings.Repeat(" ", 9)+"\r\r⠹ done"; got != want {
		t.Fatalf("Update: want clear+redraw %q, got %q", want, got)
	}
	buf.Reset()

	s.Stop()
	if got, want := buf.String(), "\r"+strings.Repeat(" ", 6)+"\r"; got != want {
		t.Fatalf("Stop: want the clear as the last bytes %q, got %q", want, got)
	}
}

// TestLoopTicksAndPauseHushes exercises the live loop: frames tick while
// running, and a full window of ticks while paused writes nothing at all —
// the caller's line keeps its silence after the clear.
func TestLoopTicksAndPauseHushes(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	stubProbe(t, true)
	buf := stubSink(t)
	s := start(buf, "loading", 5*time.Millisecond)
	time.Sleep(60 * time.Millisecond) // ~12 tick opportunities while running

	s.Pause()
	buf.WriteString("T\n")            // the caller's tick line; safe: the spinner is hushed
	time.Sleep(60 * time.Millisecond) // ~12 more ticks, every one of them suppressed

	// Stop while paused: the line is already erased, so nothing further
	// may be written.
	s.Stop()
	wrote := buf.String()
	after := wrote[strings.Index(wrote, "T\n")+len("T\n"):]
	if after != "" {
		t.Fatalf("frames leaked during the hushed window: %q wrote %q after the caller's line", wrote, after)
	}
	before := wrote[:strings.Index(wrote, "T\n")]
	if got := strings.Count(before, "\r"); got < 2 {
		t.Fatalf("the loop ticked only %d times while running; want several frames in %q", got, before)
	}
	if !strings.HasSuffix(before, "\r"+strings.Repeat(" ", 9)+"\r") {
		t.Fatalf("Pause's clear is not the last spinner byte before the caller's line: %q", before)
	}
}

// TestFramesBypassStdout pins the stderr-only contract against the real
// process streams: frames land on the spinner's sink and stdout stays
// byte-empty for the whole run.
func TestFramesBypassStdout(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	stubProbe(t, true)
	buf := stubSink(t)

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stdout
	os.Stdout = w
	t.Cleanup(func() { os.Stdout = saved })

	s := Start("loading")
	time.Sleep(60 * time.Millisecond)
	s.Stop()
	w.Close()
	if !strings.HasPrefix(buf.String(), "\r⠋ loading") {
		t.Fatalf("the swapped sink never received the expected frames: %q", buf.String())
	}
	var got [64]byte
	n, err := r.Read(got[:])
	r.Close()
	if n != 0 {
		t.Fatalf("stdout stayed untouched: want 0 bytes, got %d (%q)", n, got[:n])
	}
	if err != io.EOF {
		t.Fatalf("stdout pipe: want EOF, got %v", err)
	}
}
