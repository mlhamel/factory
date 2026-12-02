package queuedrain

import (
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

const (
	DefaultWatchIntervalSeconds = 10
	MinWatchIntervalSeconds     = 2
)

const watchClear = "\x1b[2J\x1b[H"

type WatchSpec struct {
	Interval time.Duration
	Render   func() (frame string, code int, err error)
	Stdout   io.Writer
	Limit    int
	Wait     func(time.Duration) bool
	IsTTY    func() bool
}

func WatchInterval(s string) (time.Duration, error) {
	if s == "" {
		return DefaultWatchIntervalSeconds * time.Second, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, dieError{msg: fmt.Sprintf("invalid --watch-interval %q (seconds)", s)}
	}
	if n < MinWatchIntervalSeconds {
		n = MinWatchIntervalSeconds
	}
	return time.Duration(n) * time.Second, nil
}

func Watch(spec WatchSpec) (int, error) {
	out := spec.Stdout
	if out == nil {
		out = os.Stdout
	}
	interval := spec.Interval
	if interval <= 0 {
		interval = DefaultWatchIntervalSeconds * time.Second
	}
	if interval < MinWatchIntervalSeconds*time.Second {
		interval = MinWatchIntervalSeconds * time.Second
	}
	isTTY := spec.IsTTY
	if isTTY == nil {
		tty := isTerminal(out)
		isTTY = func() bool { return tty }
	}
	interrupted := func() bool { return false }
	wait := spec.Wait
	if wait == nil {
		sigs := make(chan os.Signal, 1)
		signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
		defer signal.Stop(sigs)
		probe := func() bool {
			select {
			case <-sigs:
				return true
			default:
				return false
			}
		}
		wait = func(d time.Duration) bool {
			if probe() {
				return false
			}
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-sigs:
				return false
			case <-timer.C:
				return true
			}
		}
		interrupted = probe
	}
	for renders := 1; ; renders++ {
		frame, code, err := spec.Render()
		if err != nil {
			if interrupted() {
				return 0, nil
			}
			return 0, err
		}
		fmt.Fprint(out, frame)
		if code != 0 {
			return code, nil
		}
		if spec.Limit > 0 && renders >= spec.Limit {
			return 0, nil
		}
		if !isTTY() {
			return 0, nil
		}
		if !wait(interval) {
			return 0, nil
		}
		fmt.Fprint(out, watchClear)
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
