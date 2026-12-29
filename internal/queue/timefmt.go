package queue

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	stampPattern   = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)
	isoDatePattern = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}`)
)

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
