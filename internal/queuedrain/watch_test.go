package queuedrain

import (
	"bytes"
	"errors"
	"os"
	"os/signal"
	"runtime"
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
	if want := "frame\n" + watchClear; buf.String() != want {
		t.Fatalf("output: want last good frame then clear, got %q", buf.String())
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

func TestIsTerminal(t *testing.T) {
	var buf bytes.Buffer
	if isTerminal(&buf) {
		t.Fatalf("buffer must not count as a terminal")
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isTerminal(w) {
		t.Fatalf("pipe must not count as a terminal")
	}
	if runtime.GOOS == "linux" {
		devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer devnull.Close()
		if isTerminal(devnull) {
			t.Fatalf("/dev/null must not count as a terminal")
		}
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
