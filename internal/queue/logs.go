package queue

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const tailingLineFormat = "queue: tailing %s (Ctrl-C to stop)\n"

func Logs(e *Env, args []string) (string, string, string, error) {
	raw := ""
	session := false
	rest := make([]string, 0, len(args))
	for _, a := range args {
		switch a {
		case "--raw":
			raw = "--raw"
			continue
		case "--session":
			session = true
			continue
		}
		rest = append(rest, a)
	}
	args = rest
	n := ""
	if len(args) > 1 {
		return "", "", "", ArgError("logs", "logs takes a single issue number")
	}
	if len(args) == 1 {
		n = args[0]
	}
	if session && n != "" {
		return "", "", "", ArgError("logs", "--session and an issue number are mutually exclusive")
	}
	switch {
	case n == "":
	case isAllDigits(n):
	default:
		return "", "", "", ArgError("logs", fmt.Sprintf("issue number must be numeric (got %s)", n))
	}
	switch {
	case session:
		file := newestLogAny(e)
		if file == "" {
			return "", "", "", DieError{msg: fmt.Sprintf("no session logs yet in %s", e.LogDir)}
		}
		return tailingHeader(e, file, raw, statusNow()), file, raw, nil
	case n != "":
		file := newestLogInDir(e, n)
		if file == "" {
			return "", "", "", DieError{msg: fmt.Sprintf("no log file for issue #%s", n)}
		}
		return tailingHeader(e, file, raw, statusNow()), file, raw, nil
	}
	file := drainLogFile(e)
	if _, err := os.Stat(file); err != nil {
		return "", "", "", DieError{msg: fmt.Sprintf("no drain log yet at %s (use 'logs --session' for session logs)", file)}
	}
	return fmt.Sprintf(tailingLineFormat, file), file, raw, nil
}

func tailingHeader(e *Env, file, raw string, now time.Time) string {
	base := fmt.Sprintf(tailingLineFormat, file)
	if raw != "" {
		return base
	}
	// The hold rides the header ahead of any progress segment (#1088):
	// a tail started while the breaker holds should say so even when
	// the session log carries no estimate yet.
	hold := breakerHoldSeg(e)
	est, at, ok := readEstimate(file, now)
	if !ok {
		if hold != "" {
			return strings.Replace(base, " (Ctrl-C to stop)",
				" · "+hold+" (Ctrl-C to stop)", 1)
		}
		return base
	}
	seg := estimateCalibratedTailSegment(est, at, now)
	if hold != "" {
		seg = hold + " · " + seg
	}
	return strings.Replace(base, " (Ctrl-C to stop)", " · "+seg+" (Ctrl-C to stop)", 1)
}

func newestLogAny(e *Env) string {
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-*.log"))
	return pickNewestLog(matches)
}

func drainLogFile(e *Env) string {
	if e.DrainFile != "" {
		return e.DrainFile
	}
	return filepath.Join(e.Root, "drain.log")
}

var passLogName = regexp.MustCompile(`^issue-[0-9]+-[0-9]{8}-[0-9]{6}\.log$`)

func newestSessionLog(e *Env) string {
	matches, _ := filepath.Glob(filepath.Join(e.LogDir, "issue-*.log"))
	sessions := make([]string, 0, len(matches))
	for _, f := range matches {
		if passLogName.MatchString(filepath.Base(f)) {
			sessions = append(sessions, f)
		}
	}
	return pickNewestLog(sessions)
}

func FollowOut(stdout, stderr io.Writer, file string, raw bool) int {
	bin, err := exec.LookPath("tail")
	if err != nil {
		return 127
	}
	cmd := exec.Command(bin, "-F", file)
	sink := colorizedLogSink(stdout, !raw)
	cmd.Stdout = sink
	cmd.Stderr = stderr
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigs)
	if err := cmd.Start(); err != nil {
		return 1
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-sigs:
				if cmd.Process != nil {
					_ = cmd.Process.Signal(s)
				}
			case <-done:
				return
			}
		}
	}()
	err = cmd.Wait()
	close(done)
	if fw, ok := sink.(*logColorWriter); ok {
		fw.Flush()
	}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			if code, signaled := signalExited(exitErr.ProcessState); signaled {
				return code
			}
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}
