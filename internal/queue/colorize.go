package queue

import (
	"bytes"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/mlhamel/factory/internal/term"
)

const (
	logAnsiReset = "\x1b[0m"
	logAnsiDim   = "\x1b[90m"
	logAnsiOk    = "\x1b[38;5;46m"
	logAnsiWarn  = "\x1b[38;5;208m"
	logAnsiErr   = "\x1b[38;5;196m"
)

// logPalette colors a whole line at a time; a zero palette means "colors
// are off — write log bytes through untouched".
type logPalette struct {
	dim, ok, warn, err, reset string
}

var fullLogPalette = logPalette{dim: logAnsiDim, ok: logAnsiOk, warn: logAnsiWarn, err: logAnsiErr, reset: logAnsiReset}

var (
	logTimestampRe = regexp.MustCompile(`^(?:[0-9]{4}-[0-9]{2}-[0-9]{2}(?:[ T][0-9]{2}:[0-9]{2}(?::[0-9]{2})?)?|[0-9]{2}:[0-9]{2}:[0-9]{2})`)
	logErrRe       = regexp.MustCompile(`[Ee][Rr][Rr][Oo][Rr]|FAIL|✗`)
	logFailedRe    = regexp.MustCompile(`(?:^|[^1-9])0 failed`)
	logWarnRe      = regexp.MustCompile(`[Ww]arn|⚠`)
	logOkRe        = regexp.MustCompile(`PASS|passed|✓|\bok\b`)
)

// logColors decides the palette for a stdout-bound view: on only when the
// sink is a terminal and NO_COLOR is unset. The session log on disk and
// the Issue Artifact upload never pass through here, so they stay plain.
// Package var so tests can force the palette on a non-TTY writer.
var logColorsFor = func(w io.Writer) logPalette {
	return logColors(term.IsTerminal(w))
}

func logColors(enabled bool) logPalette {
	if !enabled || os.Getenv("NO_COLOR") != "" {
		return logPalette{}
	}
	return fullLogPalette
}

// colorizeLogLine mirrors colorize_log in opencode/queue.sh: a
// leading timestamp dims, diff lines get @@/+/- colors, and whole-line
// colors win in the order error → warn → pass so a failure beats an ok on
// the same line ("0 failed" with no bigger zero digit stays a pass). An
// empty palette returns the line unchanged.
func colorizeLogLine(line string, p logPalette) string {
	if p.reset == "" {
		return line
	}
	prefix, body := "", line
	if at := logTimestampRe.FindStringIndex(line); at != nil {
		prefix, body = line[:at[1]], line[at[1]:]
	}
	switch {
	case strings.HasPrefix(body, "@@"):
		body = p.dim + body + p.reset
	case strings.HasPrefix(body, "+"):
		body = p.ok + body + p.reset
	case strings.HasPrefix(body, "-"):
		body = p.err + body + p.reset
	case logErrRe.MatchString(body) || (strings.Contains(body, "failed") && !logFailedRe.MatchString(body)):
		body = p.err + body + p.reset
	case logWarnRe.MatchString(body):
		body = p.warn + body + p.reset
	case logOkRe.MatchString(body):
		body = p.ok + body + p.reset
	}
	if prefix == "" {
		return body
	}
	return p.dim + prefix + p.reset + body
}

// colorizeLogText colorizes every line of a captured log excerpt — the
// failure-path tail — preserving the trailing line breaks exactly.
func colorizeLogText(text string, p logPalette) string {
	if p.reset == "" {
		return text
	}
	lines := strings.SplitAfter(text, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSuffix(line, "\n")
		if trimmed == "" && line == "" {
			continue
		}
		lines[i] = colorizeLogLine(trimmed, p)
		if line != trimmed {
			lines[i] += "\n"
		}
	}
	return strings.Join(lines, "")
}

// logColorWriter is a line-buffered colorizer for a log stream — `tail -f`
// writes lines and each finished line is colorized and flushed, so follow
// output stays live.
type logColorWriter struct {
	dst io.Writer
	p   logPalette
	buf []byte
}

func (w *logColorWriter) Write(p []byte) (int, error) {
	total := len(p)
	w.buf = append(w.buf, p...)
	for {
		i := bytes.IndexByte(w.buf, '\n')
		if i < 0 {
			return total, nil
		}
		line := w.buf[:i]
		out := append([]byte(colorizeLogLine(string(line), w.p)), '\n')
		if _, err := w.dst.Write(out); err != nil {
			w.buf = w.buf[i+1:]
			return total, err
		}
		w.buf = w.buf[i+1:]
	}
}

// Flush colorizes and writes any buffered trailing line — the one case
// where a writer ends without a newline, e.g. tail's last line at exit.
func (w *logColorWriter) Flush() {
	if len(w.buf) == 0 {
		return
	}
	line := w.buf
	w.buf = nil
	_, _ = w.dst.Write([]byte(colorizeLogLine(string(line), w.p)))
}

// colorizedLogSink wraps a log stream in the palette for w — or returns w
// unchanged when colors are off (piped, NO_COLOR, not a terminal).
func colorizedLogSink(w io.Writer) io.Writer {
	p := logColorsFor(w)
	if p.reset == "" {
		return w
	}
	return &logColorWriter{dst: w, p: p}
}
