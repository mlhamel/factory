package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	stampPattern   = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)
	isoDatePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}`)
)

func logStamp(path string) string {
	tail := filepath.Base(path)
	tail = strings.TrimPrefix(tail, "issue-")
	if i := strings.IndexByte(tail, '-'); i >= 0 {
		tail = tail[i+1:]
	}
	tail = strings.TrimSuffix(tail, ".log")
	tail = strings.TrimSuffix(tail, "-review")
	return tail
}

func stampToDisplay(stamp string) string {
	if stampPattern.MatchString(stamp) {
		return stamp[0:4] + "-" + stamp[4:6] + "-" + stamp[6:8] + " " + stamp[9:11] + ":" + stamp[11:13]
	}
	return "unknown"
}

func isoToDisplay(iso string) string {
	if t, err := time.Parse(time.RFC3339, iso); err == nil {
		return t.UTC().Format("2006-01-02 15:04")
	}
	if r := []rune(iso); len(r) >= 16 && isoDatePattern.MatchString(iso) {
		return string(r[0:10]) + " " + string(r[11:16])
	}
	return "unknown"
}

// pickNewestLog picks the freshest statable log from candidates, preferring
// session logs (passLogName: issue-N-<stamp>.log) over companion receipts
// (issue-N-<stamp>-resume.log, -review.log), which only win when no session
// log exists. Ties keep the first candidate.
func pickNewestLog(paths []string) string {
	sessionBest, sessionStamp := "", ""
	anyBest, anyStamp := "", ""
	for _, f := range paths {
		info, err := os.Stat(f)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		stamp := logStamp(f)
		if anyBest == "" || stamp > anyStamp {
			anyBest, anyStamp = f, stamp
		}
		if passLogName.MatchString(filepath.Base(f)) && (sessionBest == "" || stamp > sessionStamp) {
			sessionBest, sessionStamp = f, stamp
		}
	}
	if sessionBest != "" {
		return sessionBest
	}
	return anyBest
}

func newestLogInDir(e *Env, n string) string {
	if e.LogDir == "" {
		pattern := "issue-" + n + "-*.log"
		matches, _ := filepath.Glob(pattern)
		e.trace.disk(fmt.Sprintf("%d logs matching %s", len(matches), pattern))
		return pickNewestLog(matches)
	}
	idx := e.logIndex()
	idx.build(e)
	num, err := strconv.Atoi(strings.TrimSpace(n))
	if err != nil {
		return ""
	}
	return idx.best[num]
}

// logIndex caches one ReadDir pass over LogDir: per issue number, the
// freshest statable log, preferring session logs over companion receipts —
// exactly what the per-issue glob now picks, without one directory scan
// per row.
type logIndex struct {
	once sync.Once
	best map[int]string
}

func (e *Env) logIndex() *logIndex {
	e.logIdxOnce.Do(func() { e.logIdx = &logIndex{} })
	return e.logIdx
}

func (li *logIndex) build(e *Env) {
	li.once.Do(func() {
		li.best = map[int]string{}
		if e.LogDir == "" {
			return
		}
		buckets := map[int][]string{}
		entries, _ := os.ReadDir(e.LogDir)
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasSuffix(name, ".log") {
				continue
			}
			if num, ok := logIssueNumber(name); ok {
				buckets[num] = append(buckets[num], name)
			}
		}
		for num, names := range buckets {
			paths := make([]string, 0, len(names))
			for _, name := range names {
				paths = append(paths, filepath.Join(e.LogDir, name))
			}
			if best := pickNewestLog(paths); best != "" {
				li.best[num] = best
			}
		}
		e.trace.disk(fmt.Sprintf("%d session logs in %s", len(li.best), e.LogDir))
	})
}

var logNameRe = regexp.MustCompile(`^issue-([0-9]+)-`)

func logIssueNumber(name string) (int, bool) {
	m := logNameRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

var sessionStampRe = regexp.MustCompile(`^issue-[0-9]+-([0-9]{8}-[0-9]{6})`)

func sessionClock(path string) string {
	m := sessionStampRe.FindStringSubmatch(filepath.Base(path))
	if m == nil {
		return ""
	}
	return m[1][9:11] + ":" + m[1][11:13]
}

func orEmpty(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func sortLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	sort.Strings(lines)
	return lines
}
