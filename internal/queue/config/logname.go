package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

func LogStamp(path string) string {
	tail := filepath.Base(path)
	tail = strings.TrimPrefix(tail, "issue-")
	if i := strings.IndexByte(tail, '-'); i >= 0 {
		tail = tail[i+1:]
	}
	tail = strings.TrimSuffix(tail, ".log")
	tail = strings.TrimSuffix(tail, "-review")
	return tail
}

// PickNewestLog picks the freshest statable log from candidates, preferring
// session logs (PassLogName: issue-N-<stamp>.log) over companion receipts
// (issue-N-<stamp>-resume.log, -review.log), which only win when no session
// log exists. Ties keep the first candidate.
func PickNewestLog(paths []string) string {
	sessionBest, sessionStamp := "", ""
	anyBest, anyStamp := "", ""
	for _, f := range paths {
		info, err := os.Stat(f)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		stamp := LogStamp(f)
		if anyBest == "" || stamp > anyStamp {
			anyBest, anyStamp = f, stamp
		}
		if PassLogName.MatchString(filepath.Base(f)) && (sessionBest == "" || stamp > sessionStamp) {
			sessionBest, sessionStamp = f, stamp
		}
	}
	if sessionBest != "" {
		return sessionBest
	}
	return anyBest
}

func NewestLogInDir(e *Env, n string) string {
	if e.LogDir == "" {
		pattern := "issue-" + n + "-*.log"
		matches, _ := filepath.Glob(pattern)
		e.trace.Disk(fmt.Sprintf("%d logs matching %s", len(matches), pattern))
		return PickNewestLog(matches)
	}
	idx := e.LogIndex()
	idx.Build(e)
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

func (e *Env) LogIndex() *logIndex {
	e.logIdxOnce.Do(func() { e.logIdx = &logIndex{} })
	return e.logIdx
}

func (li *logIndex) Build(e *Env) {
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
			if num, ok := LogIssueNumber(name); ok {
				buckets[num] = append(buckets[num], name)
			}
		}
		for num, names := range buckets {
			paths := make([]string, 0, len(names))
			for _, name := range names {
				paths = append(paths, filepath.Join(e.LogDir, name))
			}
			if best := PickNewestLog(paths); best != "" {
				li.best[num] = best
			}
		}
		e.trace.Disk(fmt.Sprintf("%d session logs in %s", len(li.best), e.LogDir))
	})
}

var logNameRe = regexp.MustCompile(`^issue-([0-9]+)-`)

func LogIssueNumber(name string) (int, bool) {
	m := logNameRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

var PassLogName = regexp.MustCompile(`^issue-[0-9]+-[0-9]{8}-[0-9]{6}\.log$`)
