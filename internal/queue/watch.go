package queue

import (
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/mlhamel/factory/internal/term"
)

const (
	DefaultWatchIntervalSeconds = 10
	MinWatchIntervalSeconds     = 2
)

const watchClear = "\x1b[2J\x1b[H"

// dialTick is the manometer's redraw tempo: fast enough to read as a
// sweep, slow enough to stay invisible next to a 60fps terminal.
const dialTick = 150 * time.Millisecond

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
	// DialFace draws the manometer line below the frame, one call per
	// dial tick, numbered from zero. Zero value (nil) keeps the watch
	// dial-free; watch.go stays theme-free and the CLI installs the
	// HUD palette's faces only on a color-enabled TTY sink.
	DialFace func(step int) string
	// DialTick paces the dial redraw (zero: 150ms); tests stub it to
	// make the dial's byte stream deterministic.
	DialTick time.Duration
	// Height returns the screen's row count for the in-place erase:
	// zero height (unknown) or a previous frame taller than the
	// screen repaints the full screen instead. nil probes
	// term.Height fresh on every repaint.
	Height func() int
	// Width returns the screen's column count; zero (unknown) or a
	// previous frame wider than the screen (its lines would wrap and
	// walk the cursor off the logical rows) repaints the full screen.
	// nil probes term.Width fresh on every repaint.
	Width func() int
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
	mu := sync.Mutex{}
	var (
		dialStarted bool
		dialOff     chan struct{}
		dialDone    chan struct{}
	)
	startDial := func() {
		tick := spec.DialTick
		if tick <= 0 {
			tick = dialTick
		}
		dialOff, dialDone = make(chan struct{}), make(chan struct{})
		dialStarted = true
		step := 0
		go func() {
			defer close(dialDone)
			for {
				select {
				case <-dialOff:
					return
				case <-time.After(tick):
				}
				mu.Lock()
				fmt.Fprint(out, "\r\x1b[K"+spec.DialFace(step))
				mu.Unlock()
				step++
			}
		}()
	}
	stopDial := func() {
		if !dialStarted {
			return
		}
		dialStarted = false
		close(dialOff)
		<-dialDone
		mu.Lock()
		fmt.Fprint(out, "\r\x1b[K")
		mu.Unlock()
	}
	defer stopDial()
	prev := ""
	for renders := 1; ; renders++ {
		frame, code, err := spec.Render()
		if err != nil {
			if interrupted() {
				return 0, nil
			}
			return 0, err
		}
		var row, col int
		if renders > 1 {
			row, col = watchScreen(out, spec.Height, spec.Width)
		}
		mu.Lock()
		if erase := watchErase(prev, row, col, dialStarted); erase != "" {
			fmt.Fprint(out, erase)
		}
		fmt.Fprint(out, frame)
		mu.Unlock()
		prev = frame
		if renders == 1 && spec.DialFace != nil && isTTY() {
			startDial()
		}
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
	}
}

// watchScreen resolves the screen's row and column counts for erase
// planning: 0 means unknown (buffers and pipes have none, so does a
// terminal that refuses TIOCGWINSZ), which sends the erase to the
// full-screen clear.
func watchScreen(out io.Writer, height, width func() int) (int, int) {
	if height == nil {
		height = func() int { return term.Height(out) }
	}
	if width == nil {
		width = func() int { return term.Width(out) }
	}
	return height(), width()
}

// watchErase builds the bytes that clear the previous frame in place:
// the dial's line below the frame, then one up-and-clear per frame
// line, leaving the cursor at the frame's top row with a blank line
// under it for the next paint. Frames that a terminal cannot repaint
// in place fall back to the full-screen clear: unknown screen size,
// not newline-terminated (the cursor row is unknowable), more lines
// than screen rows (the terminal scrolls), or any line wider than the
// screen (the terminal wraps and one cursor-up lands a row low).
func watchErase(prev string, row, col int, dial bool) string {
	if prev == "" {
		return ""
	}
	if !strings.HasSuffix(prev, "\n") {
		return watchClear
	}
	lines := strings.Count(prev, "\n")
	if dial {
		lines++
	}
	if row == 0 || col == 0 || lines > row || watchWidest(prev) > col {
		return watchClear
	}
	body := strings.Count(prev, "\n")
	return "\r\x1b[K" + strings.Repeat("\x1b[1A\x1b[K", body)
}

// watchWidest returns the widest line's rune count; runes, not bytes,
// because the cursor wraps per display column (box drawing and accents
// stay one column) and the frames are table text.
func watchWidest(frame string) int {
	widest := 0
	for _, line := range strings.Split(frame, "\n") {
		if n := utf8.RuneCountInString(line); n > widest {
			widest = n
		}
	}
	return widest
}

// ---- per-job stats watch ---------------------------------------------

// StatsWatchInterval resolves `stats --watch`'s redraw tempo: the job
// view renders one cheap frame, so with no flag its default is the
// 2s floor rather than the report default; an explicit
// --watch-interval keeps WatchInterval's parse rules.
func StatsWatchInterval(s string) (time.Duration, error) {
	if s == "" {
		return MinWatchIntervalSeconds * time.Second, nil
	}
	return WatchInterval(s)
}

// statsWatchState is a stats watch's fixed furniture: the costs
// sources, repo gate, session-start gate and its one reader (when a
// session log is on disk) resolve once, and every render re-reads the
// costs files — the ending is what lands mid-watch.
type statsWatchState struct {
	repo   string
	digits string
	srcs   []statsSource
	start  time.Time
	reader *usageReader // nil when the session log is missing
}

// render renders one refresh of the job view. The terminal record is
// checked first, exactly as the one-shot view checks it: a hit is
// the final frame of recorded totals, reconciled against this
// reader's accumulated tail when one is on hand, and its liveStopCode
// stops the watch cleanly. Without it the live tail runs, or — until
// the job even starts — the sessionless frame.
func (st *statsWatchState) render() func() (string, int, error) {
	label := "#" + st.digits
	return func() (string, int, error) {
		recs := statsCostRecordsFrom(st.srcs, st.repo, st.digits)
		rec, done := statsTerminalRecord(recs, st.start)
		if done {
			return statsJobText(label, statsJobRecordedFrame(rec, st.reader)), liveStopCode, nil
		}
		if st.reader == nil {
			return statsJobText(label, statsJobFrame{state: statsJobNoneState}), 0, nil
		}
		st.reader.refresh()
		return statsJobText(label, statsJobLiveFrame(st.reader, recs)), 0, nil
	}
}

// StatsWatch builds the spec for `factory stats <n> --watch`: the
// per-job consumption frame redrawing at its interval, exiting
// cleanly once the job's terminal record lands (StopCode). The
// session log resolves once, so a watch started before the job runs
// renders the sessionless frame until the record arrives — a resumed
// session still catches its own ending, stamped at-or-after this
// gate. Argument errors are the stats command's own.
func StatsWatch(e *Env, args []string, explicit bool, interval time.Duration, stdout io.Writer) (WatchSpec, error) {
	now := time.Now()
	o, err := parseStatsArgs(args, now)
	if err != nil {
		return WatchSpec{}, ArgError("stats", "stats: "+err.Error())
	}
	if o.job == "" {
		return WatchSpec{}, ArgError("stats", "stats: --watch watches one job — give the job number to watch")
	}
	repo, err := statsJobRepo(e)
	if err != nil {
		return WatchSpec{}, err
	}
	path, start := statsJobStart(e, o.job)
	st := &statsWatchState{
		repo:   repo,
		digits: o.job,
		srcs:   statsSources(e, explicit),
		start:  start,
	}
	if path != "" {
		st.reader = newUsageReader(path)
	}
	return WatchSpec{
		Interval:    interval,
		MinInterval: time.Second,
		StopCode:    liveStopCode,
		Stdout:      stdout,
		Render:      st.render(),
	}, nil
}
