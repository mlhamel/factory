package queue

import (
	"bytes"
	"errors"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestWatchIntervalDefaultsFloorAndErrors(t *testing.T) {
	cases := []struct {
		raw  string
		want time.Duration
		bad  bool
	}{
		{raw: "", want: 10 * time.Second},
		{raw: "10", want: 10 * time.Second},
		{raw: "3", want: 3 * time.Second},
		{raw: "2", want: 2 * time.Second},
		{raw: "1", want: 2 * time.Second},
		{raw: "0", want: 2 * time.Second},
		{raw: "-7", want: 2 * time.Second},
		{raw: "abc", bad: true},
		{raw: "2.5", bad: true},
		{raw: "9999999999", bad: true},
	}
	for _, c := range cases {
		got, err := WatchInterval(c.raw)
		if c.bad {
			if err == nil {
				t.Fatalf("WatchInterval(%q): want error, got %v", c.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("WatchInterval(%q): %v", c.raw, err)
		}
		if got != c.want {
			t.Fatalf("WatchInterval(%q): want %v, got %v", c.raw, c.want, got)
		}
	}
}

func TestWatchTwoTicksClearsBetweenRenders(t *testing.T) {
	var buf bytes.Buffer
	frames := []string{"one\n", "two\n"}
	next := 0
	waits := []time.Duration{}
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Limit:    2,
		IsTTY:    func() bool { return true },
		Wait: func(d time.Duration) bool {
			waits = append(waits, d)
			return true
		},
		Render: func() (string, int, error) {
			frame := frames[next]
			next++
			return frame, 0, nil
		},
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if code != 0 {
		t.Fatalf("code: want 0, got %d", code)
	}
	want := "one\n" + watchClear + "two\n"
	if buf.String() != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, buf.String())
	}
	if len(waits) != 1 || waits[0] != 3*time.Second {
		t.Fatalf("waits: want [3s], got %v", waits)
	}
}

func TestWatchFloorAppliesToLoopWait(t *testing.T) {
	var buf bytes.Buffer
	waits := []time.Duration{}
	run := func(interval time.Duration) WatchSpec {
		return WatchSpec{
			Interval: interval,
			Stdout:   &buf,
			Limit:    2,
			IsTTY:    func() bool { return true },
			Wait: func(d time.Duration) bool {
				waits = append(waits, d)
				return true
			},
			Render: func() (string, int, error) { return "f\n", 0, nil },
		}
	}
	if _, err := Watch(run(1 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := Watch(run(0)); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 10*time.Second {
		t.Fatalf("waits: want [2s 10s], got %v", waits)
	}
}

func TestWatchMinIntervalOverridesFloor(t *testing.T) {
	var buf bytes.Buffer
	waits := []time.Duration{}
	run := func(min time.Duration) WatchSpec {
		return WatchSpec{
			Interval:    300 * time.Millisecond,
			MinInterval: min,
			Stdout:      &buf,
			Limit:       2,
			IsTTY:       func() bool { return true },
			Wait: func(d time.Duration) bool {
				waits = append(waits, d)
				return true
			},
			Render: func() (string, int, error) { return "f\n", 0, nil },
		}
	}
	if _, err := Watch(run(900 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := Watch(run(50 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	// A positive MinInterval replaces the 2s package floor in both
	// directions: a faster floor still clamps the interval up, a
	// slower one lets the loop step faster than the floor.
	if len(waits) != 2 || waits[0] != 900*time.Millisecond || waits[1] != 300*time.Millisecond {
		t.Fatalf("waits: want [900ms 300ms], got %v", waits)
	}
}

func TestWatchStopCodeEndsCleanly(t *testing.T) {
	var buf bytes.Buffer
	calls := 0
	spec := WatchSpec{
		Interval: time.Second,
		Stdout:   &buf,
		StopCode: 77,
		IsTTY:    func() bool { return true },
		Wait:     func(time.Duration) bool { return true },
		Render: func() (string, int, error) {
			calls++
			if calls == 2 {
				return "end\n", 77, nil
			}
			return "tick\n", 0, nil
		},
	}
	code, err := Watch(spec)
	if err != nil || code != 0 {
		t.Fatalf("a stop-code render must end with code 0, got %d err %v", code, err)
	}
	if calls != 2 || buf.String() != "tick\n"+watchClear+"end\n" {
		t.Fatalf("stop render must print the final frame and quit: %d calls %q", calls, buf.String())
	}

	// A different non-zero code still passes through even while the
	// stop code is armed.
	failing := spec
	failing.Render = func() (string, int, error) { return "boom\n", 5, nil }
	code, err = Watch(failing)
	if err != nil || code != 5 {
		t.Fatalf("non-stop codes must pass through, got %d err %v", code, err)
	}
}

func TestWatchPipedDegradesToSingleRender(t *testing.T) {
	var buf bytes.Buffer
	called := false
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Wait: func(d time.Duration) bool {
			called = true
			return true
		},
		Render: func() (string, int, error) { return "frame\n", 0, nil },
	}
	code, err := Watch(spec)
	if err != nil || code != 0 {
		t.Fatalf("code %d err %v", code, err)
	}
	if buf.String() != "frame\n" {
		t.Fatalf("output: want single render, got %q", buf.String())
	}
	if called {
		t.Fatalf("Wait must not run when the output is piped")
	}
}

func TestWatchSignalQuitsQuietly(t *testing.T) {
	var buf bytes.Buffer
	ticks := 0
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Limit:    5,
		IsTTY:    func() bool { return true },
		Wait: func(d time.Duration) bool {
			ticks++
			return false
		},
		Render: func() (string, int, error) { return "frame\n", 0, nil },
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if code != 0 {
		t.Fatalf("code: want 0 on signal, got %d", code)
	}
	if ticks != 1 {
		t.Fatalf("ticks: want 1, got %d", ticks)
	}
	if buf.String() != "frame\n" {
		t.Fatalf("output: want only the last frame, got %q", buf.String())
	}
}

func TestWatchRenderErrorPropagates(t *testing.T) {
	var buf bytes.Buffer
	boom := errors.New("boom")
	spec := WatchSpec{
		Stdout: &buf,
		Wait:   func(d time.Duration) bool { return true },
		Render: func() (string, int, error) { return "", 0, boom },
	}
	_, err := Watch(spec)
	if !errors.Is(err, boom) {
		t.Fatalf("err: want boom, got %v", err)
	}
	if buf.Len() != 0 {
		t.Fatalf("output: want empty on first-render error, got %q", buf.String())
	}

	calls := 0
	late := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		IsTTY:    func() bool { return true },
		Wait:     func(d time.Duration) bool { return true },
		Render: func() (string, int, error) {
			calls++
			if calls > 1 {
				return "", 0, boom
			}
			return "frame\n", 0, nil
		},
	}
	_, err = Watch(late)
	if !errors.Is(err, boom) {
		t.Fatalf("err: want boom, got %v", err)
	}
	// The erase clears in place before the next paint, so a render
	// error exits with the last good frame left standing — no clear
	// runs on the error path.
	if want := "frame\n"; buf.String() != want {
		t.Fatalf("output: want last good frame standing, got %q", buf.String())
	}
}

func TestWatchExitCodePassthrough(t *testing.T) {
	var buf bytes.Buffer
	called := false
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Wait: func(d time.Duration) bool {
			called = true
			return true
		},
		Render: func() (string, int, error) { return "frame\n", 7, nil },
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if code != 7 {
		t.Fatalf("code: want 7 passthrough, got %d", code)
	}
	if buf.String() != "frame\n" {
		t.Fatalf("output: want the frame written, got %q", buf.String())
	}
	if called {
		t.Fatalf("Wait must not run when the render returns a non-zero code")
	}
}

func TestWatchSignalDuringRenderQuitsQuietly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("self-signalling is unix-only")
	}
	var buf bytes.Buffer
	trap := make(chan os.Signal, 1)
	signal.Notify(trap, syscall.SIGINT)
	defer signal.Stop(trap)
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		IsTTY:    func() bool { return true },
		Render: func() (string, int, error) {
			p, err := os.FindProcess(os.Getpid())
			if err != nil {
				return "", 0, err
			}
			if err := p.Signal(syscall.SIGINT); err != nil {
				return "", 0, err
			}
			<-trap
			return "", 0, errors.New("gh killed by signal")
		},
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("a signal during render must exit quietly, got err %v", err)
	}
	if code != 0 {
		t.Fatalf("code: want 0 on signal, got %d", code)
	}
	if buf.String() != "" {
		t.Fatalf("output: want empty on interrupted first render, got %q", buf.String())
	}
}

func TestWatchEraseBuilds(t *testing.T) {
	cases := []struct {
		name string
		prev string
		row  int
		col  int
		dial bool
		want string
	}{
		{"nothing painted yet", "", 24, 80, false, ""},
		{"one-line frame", "tick\n", 24, 80, false, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 1)},
		{"two-line frame", "a\nb\n", 24, 80, false, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 2)},
		{"the dial row reserves a screen row", "a\nb\n", 2, 80, true, watchClear},
		{"frame and dial row exactly fit", "a\n", 2, 80, true, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 1)},
		{"taller than the screen", "a\nb\nc\n", 2, 80, false, watchClear},
		{"exactly the screen height", "a\nb\nc\n", 3, 80, false, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 3)},
		{"wider than the screen wraps", "abcdef\n", 24, 4, false, watchClear},
		{"full-width line does not wrap", "abcdef\n", 24, 6, false, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 1)},
		{"not newline-terminated", "half", 24, 80, false, watchClear},
		{"unknown height", "a\n", 0, 80, false, watchClear},
		{"unknown width", "a\n", 24, 0, false, watchClear},
		{"runes not bytes", "é\n", 24, 1, false, "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 1)},
	}
	for _, c := range cases {
		if got := watchErase(c.prev, c.row, c.col, c.dial); got != c.want {
			t.Fatalf("%s: want %q, got %q", c.name, c.want, got)
		}
	}
}

func TestWatchRepaintsInPlace(t *testing.T) {
	var buf bytes.Buffer
	frames := []string{"one\ntwo\n", "three\n", "four\nfive\nsix\n"}
	next := 0
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Limit:    3,
		IsTTY:    func() bool { return true },
		Height:   func() int { return 24 },
		Width:    func() int { return 80 },
		Wait:     func(time.Duration) bool { return true },
		Render: func() (string, int, error) {
			frame := frames[next]
			next++
			return frame, 0, nil
		},
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if code != 0 {
		t.Fatalf("code: want 0, got %d", code)
	}
	want := "one\ntwo\n" +
		// the frame shrinks: both lines erased, next paint climbs back
		"\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 2) + "three\n" +
		// and grows again
		"\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", 1) + "four\nfive\nsix\n"
	if buf.String() != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, buf.String())
	}
}

func TestWatchFallsBackWhenFrameOutgrowsScreen(t *testing.T) {
	cases := []struct {
		name   string
		height int
		width  int
		frame  string
	}{
		{"taller than the screen", 2, 80, "a\nb\nc\n"},
		{"wider than the screen", 24, 4, "abcdef\n"},
		{"not newline-terminated", 24, 80, "half"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		spec := WatchSpec{
			Interval: 3 * time.Second,
			Stdout:   &buf,
			Limit:    2,
			IsTTY:    func() bool { return true },
			Height:   func() int { return c.height },
			Width:    func() int { return c.width },
			Wait:     func(time.Duration) bool { return true },
			Render: func() (string, int, error) {
				return c.frame, 0, nil
			},
		}
		if _, err := Watch(spec); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		want := c.frame + watchClear + c.frame
		if buf.String() != want {
			t.Fatalf("%s:\nwant: %q\ngot:  %q", c.name, want, buf.String())
		}
	}
}

func TestWatchDialSweepsBelowFrame(t *testing.T) {
	var buf bytes.Buffer
	var dial sync.Mutex
	steps := 0
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		IsTTY:    func() bool { return true },
		DialTick: 15 * time.Millisecond,
		DialFace: func(step int) string {
			dial.Lock()
			steps++
			dial.Unlock()
			return "d" + strconv.Itoa(step)
		},
		Wait: func(time.Duration) bool {
			// hold the watch open until the dial has swept at least
			// twice past the frame, then stop
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				dial.Lock()
				n := steps
				dial.Unlock()
				if n >= 2 {
					return false
				}
				time.Sleep(5 * time.Millisecond)
			}
			return false
		},
		Render: func() (string, int, error) { return "frame\n", 0, nil },
	}
	code, err := Watch(spec)
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	if code != 0 {
		t.Fatalf("code: want 0, got %d", code)
	}
	out := buf.String()
	if !strings.HasPrefix(out, "frame\n") {
		t.Fatalf("dial must live below the frame, got %q", out)
	}
	if !strings.Contains(out, "\r\x1b[Kd0") {
		t.Fatalf("first dial sweep missing, got %q", out)
	}
	if !strings.Contains(out, "\r\x1b[Kd1") {
		t.Fatalf("dial never advanced its sweep, got %q", out)
	}
	if !strings.HasSuffix(out, "\r\x1b[K") {
		t.Fatalf("exit must wipe the dial line, ends with %q", out)
	}
}

func TestWatchDialInert(t *testing.T) {
	// a nil face stays dial-free even on a TTY (the CLI's palette-off
	// gate installs no face at all)
	var buf bytes.Buffer
	spec := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		Limit:    2,
		IsTTY:    func() bool { return true },
		Height:   func() int { return 24 },
		Width:    func() int { return 80 },
		Wait:     func(time.Duration) bool { return true },
		Render:   func() (string, int, error) { return "tick\n", 0, nil },
	}
	if _, err := Watch(spec); err != nil {
		t.Fatal(err)
	}
	want := "tick\n" + "\r\x1b[K\x1b[1A\x1b[K" + "tick\n"
	if buf.String() != want {
		t.Fatalf("nil face:\nwant: %q\ngot:  %q", want, buf.String())
	}

	// a non-TTY sink never draws the dial — and stops after the first
	// tick, face or no face
	silent := WatchSpec{
		Interval: 3 * time.Second,
		Stdout:   &buf,
		IsTTY:    func() bool { return false },
		DialFace: func(int) string { return "D" },
		Render:   func() (string, int, error) { return "tick\n", 0, nil },
	}
	buf.Reset()
	if _, err := Watch(silent); err != nil {
		t.Fatal(err)
	}
	if want := "tick\n"; buf.String() != want {
		t.Fatalf("non-tty face:\nwant: %q\ngot:  %q", want, buf.String())
	}
}
