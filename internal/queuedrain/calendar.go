package queuedrain

import (
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

type calendar struct {
	weekdays []time.Weekday
	hours    []int
	minutes  []int
	seconds  []int
}

var errCalendar = fmt.Errorf("unsupported OnCalendar value")

var weekdayNames = map[string]time.Weekday{
	"Mon": time.Monday,
	"Tue": time.Tuesday,
	"Wed": time.Wednesday,
	"Thu": time.Thursday,
	"Fri": time.Friday,
	"Sat": time.Saturday,
	"Sun": time.Sunday,
}

func onCalendarIn(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		names, val, ok := strings.Cut(strings.TrimSpace(line), "=")
		if ok && strings.TrimSpace(names) == "OnCalendar" {
			return strings.TrimSpace(val)
		}
	}
	return ""
}

func parseCalendar(value string) (*calendar, error) {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return nil, errCalendar
	}
	var weekdays []time.Weekday
	rest := fields
	if wd, err := weekdaySet(fields[0]); err == nil {
		weekdays = wd
		rest = fields[1:]
	}
	var dateToken, timeToken string
	switch len(rest) {
	case 1:
		if rest[0] == "*-*-*" {
			timeToken = "00:00:00"
		} else {
			timeToken = rest[0]
		}
	case 2:
		dateToken, timeToken = rest[0], rest[1]
	default:
		return nil, errCalendar
	}
	if dateToken != "" && dateToken != "*-*-*" {
		return nil, errCalendar
	}
	comps := strings.Split(timeToken, ":")
	if len(comps) == 0 || len(comps) > 3 {
		return nil, errCalendar
	}
	hours, err := timeSet(comps[0], 23)
	if err != nil {
		return nil, err
	}
	minutes := []int{0}
	if len(comps) > 1 {
		if minutes, err = timeSet(comps[1], 59); err != nil {
			return nil, err
		}
	}
	seconds := []int{0}
	if len(comps) > 2 {
		if seconds, err = timeSet(comps[2], 59); err != nil {
			return nil, err
		}
	}
	return &calendar{weekdays: weekdays, hours: hours, minutes: minutes, seconds: seconds}, nil
}

func weekdaySet(token string) ([]time.Weekday, error) {
	var out []time.Weekday
	for _, el := range strings.Split(token, ",") {
		lo, hi, isRange := strings.Cut(el, "..")
		if !isRange {
			lo, hi = el, el
		}
		first, okLo := weekdayNames[lo]
		last, okHi := weekdayNames[hi]
		if lo == "" || hi == "" || !okLo || !okHi {
			return nil, errCalendar
		}
		if last < first {
			for d := first; d <= time.Saturday; d++ {
				out = append(out, d)
			}
			for d := time.Sunday; d <= last; d++ {
				out = append(out, d)
			}
			continue
		}
		for d := first; d <= last; d++ {
			out = append(out, d)
		}
	}
	if len(out) == 0 {
		return nil, errCalendar
	}
	return out, nil
}

func timeSet(comp string, max int) ([]int, error) {
	step := 0
	spec := comp
	if head, tail, ok := strings.Cut(comp, "/"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(tail))
		if err != nil || n <= 0 {
			return nil, errCalendar
		}
		step, spec = n, head
	}
	star := spec == "" || spec == "*"
	type span struct {
		lo, hi int
	}
	var spans []span
	if star {
		spans = []span{{0, max}}
	} else {
		for _, el := range strings.Split(spec, ",") {
			loStr, hiStr, isRange := strings.Cut(el, "..")
			if loStr == "" || (isRange && hiStr == "") {
				return nil, errCalendar
			}
			lo, err := strconv.Atoi(loStr)
			if err != nil {
				return nil, errCalendar
			}
			hi := lo
			if isRange {
				if hi, err = strconv.Atoi(hiStr); err != nil {
					return nil, errCalendar
				}
			}
			if lo < 0 || hi < lo || hi > max {
				return nil, errCalendar
			}
			if !isRange && step != 0 {
				hi = max
			}
			spans = append(spans, span{lo, hi})
		}
	}
	if step == 0 {
		step = 1
	}
	seen := map[int]bool{}
	var out []int
	for _, sp := range spans {
		for v := sp.lo; v <= sp.hi; v += step {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	sort.Ints(out)
	return out, nil
}

func nextFiring(c *calendar, now time.Time) (time.Time, bool) {
	loc := now.Location()
	for d := 0; d < 8; d++ {
		day := time.Date(now.Year(), now.Month(), now.Day()+d, 0, 0, 0, 0, loc)
		if len(c.weekdays) > 0 && !weekdayMatches(c.weekdays, day.Weekday()) {
			continue
		}
		cut := now
		if d != 0 {
			cut = time.Time{}
		}
		if t := earliestAfter(c, day, cut, loc); !t.IsZero() {
			return t, true
		}
	}
	return time.Time{}, false
}

func earliestAfter(c *calendar, day, cut time.Time, loc *time.Location) time.Time {
	for _, h := range c.hours {
		for _, m := range c.minutes {
			for _, s := range c.seconds {
				t := time.Date(day.Year(), day.Month(), day.Day(), h, m, s, 0, loc)
				if t.After(cut) {
					return t
				}
			}
		}
	}
	return time.Time{}
}

func weekdayMatches(weekdays []time.Weekday, w time.Weekday) bool {
	for _, d := range weekdays {
		if d == w {
			return true
		}
	}
	return false
}

func durationText(from, to time.Time) string {
	mins := int(math.Ceil(to.Sub(from).Minutes()))
	if mins < 1 {
		mins = 1
	}
	if mins < 60 {
		return fmt.Sprintf("in %d min", mins)
	}
	hours := mins / 60
	mins %= 60
	if hours < 24 {
		if mins == 0 {
			return fmt.Sprintf("in %dh", hours)
		}
		return fmt.Sprintf("in %dh %dm", hours, mins)
	}
	days := hours / 24
	hours %= 24
	return fmt.Sprintf("in %dd %dh", days, hours)
}
