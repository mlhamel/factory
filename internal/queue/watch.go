package queue

import (
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/mlhamel/factory/internal/term"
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
	// MinInterval overrides the package floor when positive: a watcher
	// that redraws cheap local state (the live view) may step faster
	// than MinWatchIntervalSeconds; zero keeps today's floor.
	MinInterval time.Duration
	// StopCode marks the one render code that means "final frame, stop
	// cleanly" instead of an error exit: Watch prints that frame and
	// returns 0. Zero keeps code passthrough exactly as today.
	StopCode int
}

func WatchInterval(s string) (time.Duration, error) {
	if s == "" {
		return DefaultWatchIntervalSeconds * time.Second, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, DieError{msg: fmt.Sprintf("invalid --watch-interval %q (seconds)", s)}
	}
	if int64(n) > math.MaxInt64/int64(time.Second) {
		return 0, DieError{msg: fmt.Sprintf("invalid --watch-interval %q (seconds)", s)}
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
	floor := MinWatchIntervalSeconds * time.Second
	if spec.MinInterval > 0 {
		floor = spec.MinInterval
	}
	if interval < floor {
		interval = floor
	}
	isTTY := spec.IsTTY
	if isTTY == nil {
		tty := term.IsTerminal(out)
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
		if spec.StopCode != 0 && code == spec.StopCode {
			return 0, nil
		}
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
