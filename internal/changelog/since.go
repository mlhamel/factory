package changelog

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const listNoTagHead = "no release tag reachable from HEAD — listing all unreleased changes:\n"
const listSinceHead = "changes since %s:\n"
const noChangeMsg = "no unreleased changes\n"
const noChangeSinceFmt = "no changes since %s\n"

// Since reports, read-only, every change made after the latest release tag
// reachable from HEAD (issue #851): the CHANGELOG.md entries that postdate
// the tag plus the still-pending changelog.d/ fragments, deduplicated, in
// changelog order. Without a reachable release tag it says so plainly and
// lists every change as unreleased.
//
// An entry's release status is decided in three steps: ancestry vs the tag
// commit first; then the cited commit's committer time vs the tag's; then,
// for hashless or vanished commits, the section date vs the tag's date.
// Hash-reachability alone cannot decide: older chapters cite pre-amend
// ghost hashes that no ancestry edge from the tag can cover.
func Since(git Git) (Result, error) {
	res := Result{}
	root, ok := git.Toplevel()
	if !ok {
		root, _ = os.Getwd()
	}

	tag, tagTS, tagDate := latestTag(git, root)

	parsed := parseChangelogEntries(filepath.Join(root, "CHANGELOG.md"), &res)
	foldedHashes := map[string]bool{}
	for _, e := range parsed {
		if e.hash != "" {
			foldedHashes[e.hash] = true
		}
	}

	items := []sinceItem{}
	for _, e := range parsed {
		if !e.isReleased(git, root, tag, tagTS, tagDate) {
			items = append(items, e)
		}
	}
	for _, fr := range parseFragmentItems(git, root, &res) {
		if fr.isReleased(git, root, tag, tagTS, tagDate) {
			continue // shipped with the release
		}
		if fr.hash != "" && foldedHashes[fr.hash] {
			continue // folded already: listed from its changelog position
		}
		items = append(items, fr)
	}

	sort.SliceStable(items, func(i, j int) bool {
		return items[i].date > items[j].date
	})

	if len(items) == 0 {
		if tag == "" {
			res.Stdout = noChangeMsg
		} else {
			res.Stdout = fmt.Sprintf(noChangeSinceFmt, tag)
		}
		return res, nil
	}

	var b strings.Builder
	if tag == "" {
		b.WriteString(listNoTagHead)
	} else {
		fmt.Fprintf(&b, listSinceHead, tag)
	}
	for _, it := range items {
		for _, line := range it.lines {
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
	if tag == "" {
		fmt.Fprintf(&b, "%d unreleased change(s)\n", len(items))
	} else {
		fmt.Fprintf(&b, "%d change(s) since %s\n", len(items), tag)
	}
	res.Stdout = b.String()
	return res, nil
}

type sinceItem struct {
	date  string // section date (entries) or filename date (fragments)
	hash  string // cited commit hash, "" when none
	ts    int64  // committer time, sentinelTS when unknown
	lines []string
}

// isReleased reports whether the change predates the release tag cut: the
// cited commit's ancestry vs the tag commit first, then its committer
// time, then the section date. Unknown ground (no tag, no hash, no dates)
// keeps a change listed — the open view hides nothing.
func (it *sinceItem) isReleased(git Git, root, tag string, tagTS int64, tagDate string) bool {
	if tag == "" {
		return false
	}
	if it.hash != "" && git.Ancestor(root, it.hash, tag) {
		return true
	}
	if it.ts == sentinelTS && it.hash != "" {
		if s, ok := git.CommitTime(root, it.hash); ok {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				it.ts = n
			}
		}
	}
	if it.ts != sentinelTS && tagTS != sentinelTS {
		return it.ts < tagTS
	}
	return it.date != "" && tagDate != "" && it.date < tagDate
}

// latestTag returns the newest semver-shaped release tag reachable from
// HEAD (vX.Y.Z, prerelease suffixes tolerated), with the tag's committer
// time formatted as its date.
func latestTag(git Git, root string) (string, int64, string) {
	tags := semverTags(git.Tags(root))
	sort.SliceStable(tags, func(i, j int) bool {
		a, b := tags[i], tags[j]
		if a.maj != b.maj {
			return a.maj > b.maj
		}
		if a.min != b.min {
			return a.min > b.min
		}
		return a.patch > b.patch
	})
	for _, tag := range tags {
		if !git.Ancestor(root, tag.name, "HEAD") {
			continue
		}
		if ts, ok := git.CommitTime(root, tag.name); ok {
			if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
				return tag.name, n, time.Unix(n, 0).UTC().Format("2006-01-02")
			}
		}
		return tag.name, sentinelTS, ""
	}
	return "", sentinelTS, ""
}

type semverTag struct {
	name            string
	maj, min, patch int
}

func semverTags(raw []string) []semverTag {
	var out []semverTag
	for _, name := range raw {
		ver := strings.TrimPrefix(name, "v")
		parts := strings.SplitN(ver, ".", 3)
		if len(parts) != 3 {
			continue
		}
		maj, err1 := strconv.Atoi(parts[0])
		min, err2 := strconv.Atoi(parts[1])
		digits := numericPrefix(parts[2])
		patch, err3 := strconv.Atoi(digits)
		if err1 != nil || err2 != nil || err3 != nil || digits == "" {
			continue
		}
		out = append(out, semverTag{name, maj, min, patch})
	}
	return out
}

// numericPrefix keeps the leading decimal digits: the version number proper
// of a patch level like "0-rc1".
func numericPrefix(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return s[:i]
		}
	}
	return s
}

// parseChangelogEntries walks CHANGELOG.md and returns its entries, in file
// order, each with its section date and cited hash. An undated heading (for
// example "## Unreleased") attributes no date to the entries under it.
func parseChangelogEntries(path string, res *Result) []sinceItem {
	data, err := os.ReadFile(path)
	if err != nil {
		res.Warnings = append(res.Warnings, "warning: CHANGELOG.md not found")
		return nil
	}
	lines, _ := splitLines(data)
	var out []sinceItem
	date := ""
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if m := headingRE.FindStringSubmatch(line); m != nil {
			date = m[1]
			continue
		}
		if strings.HasPrefix(line, "## ") {
			date = ""
			continue
		}
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		it := sinceItem{date: date, hash: citeHash(line), ts: sentinelTS, lines: []string{line}}
		for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  ") {
			i++
			it.lines = append(it.lines, lines[i])
		}
		out = append(out, it)
	}
	return out
}

// citeHash extracts the entry's cited commit hash: the leading backticked
// token, kept only when it is a 7–40 char hex string. "(hash)" placeholders
// and prose tokens stay hashless.
func citeHash(entry string) string {
	rest := strings.TrimPrefix(entry, "- ")
	if !strings.HasPrefix(rest, "`") {
		return ""
	}
	rest = rest[1:]
	end := strings.Index(rest, "`")
	if end < 0 {
		return ""
	}
	tok := rest[:end]
	if len(tok) < 7 || len(tok) > 40 {
		return ""
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return ""
		}
	}
	return tok
}

// parseFragmentItems reads changelog.d/ the way Pending does — same
// tolerances, same warnings — and keeps each fragment's raw lead line so
// the list view renders it exactly as the fold would.
func parseFragmentItems(git Git, root string, res *Result) []sinceItem {
	names, err := os.ReadDir(filepath.Join(root, "changelog.d"))
	if err != nil {
		return nil // no fragment dir: nothing pending
	}
	var out []sinceItem
	for _, e := range names {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(root, "changelog.d", e.Name())
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		base := e.Name()
		it := sinceItem{ts: sentinelTS}
		if m := fragNameRE.FindStringSubmatch(base); m != nil {
			it.date, it.hash = m[1], m[2]
			if s, ok := git.CommitTime(root, it.hash); ok {
				if n, err := strconv.ParseInt(s, 10, 64); err == nil {
					it.ts = n
				}
			}
		} else {
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"warning: malformed fragment name: %s (want YYYY-MM-DD-<commithash>.md)", base))
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			data = nil
		}
		body, _ := splitLines(data)
		for len(body) > 0 && body[0] == "" {
			body = body[1:]
		}
		for len(body) > 0 && body[len(body)-1] == "" {
			body = body[:len(body)-1]
		}
		if len(body) == 0 {
			res.Warnings = append(res.Warnings, "warning: empty fragment: "+base)
			it.lines = []string{"(empty fragment)"}
		} else {
			it.lines = body
		}
		out = append(out, it)
	}
	return out
}
