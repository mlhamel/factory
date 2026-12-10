package queue

import (
	"regexp"
	"sort"
	"strconv"
)

// blockedByRe matches the "Blocked by #N" phrases issue bodies use to
// record their hard dependencies: "Blocked by #610 (must exist first)."
// and "(blocked by #612)" both yield one number per phrase. This is the
// single shared parser — the #618 tree renders it today and the #615
// claim path adopts it when that feature lands.
var blockedByRe = regexp.MustCompile(`(?mi)blocked\s+by\s+#(\d+)`)

// ParseBlockedBy returns the distinct issue numbers a body says it is
// blocked by, in ascending order — an empty body or prose without
// "blocked by" yields no blockers.
func ParseBlockedBy(body string) []int {
	nums := map[int]bool{}
	for _, m := range blockedByRe.FindAllStringSubmatch(body, -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		nums[n] = true
	}
	out := make([]int, 0, len(nums))
	for n := range nums {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}
