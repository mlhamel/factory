package changelog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type Git interface {
	Toplevel() (root string, ok bool)
	Verify(root, ref string) bool
	Ancestor(root, ref, target string) bool
	CommitTime(root, hash string) (ts string, ok bool)
	Tags(root string) []string
}

type Prettier interface {
	OnPath() bool
	Write(path string) error
}

type Result struct {
	Stdout   string
	Warnings []string
}

var fragNameRE = regexp.MustCompile(`^([0-9]{4}-[0-9]{2}-[0-9]{2})-([0-9a-fA-F]{7,40})\.md$`)
var headingRE = regexp.MustCompile(`^## ([0-9]{4}-[0-9]{2}-[0-9]{2})$`)
var tsRE = regexp.MustCompile(`^[0-9]+$`)

const noFragmentMsg = "no fragments in changelog.d/ — nothing to fold\n"
const noPendingMsg = "no pending fragments in changelog.d/ — everything is folded\n"
const sentinelTS = int64(-1)

type frag struct {
	path string
	base string
	date string
	hash string
}

func Fold(git Git, pw Prettier) (Result, error) {
	f := folder{
		git:    git,
		pw:     pw,
		byDate: map[string][]frag{},
		merged: map[string]bool{},
	}
	root, ok := git.Toplevel()
	if ok {
		f.root = root
	} else {
		f.root, _ = os.Getwd()
	}
	data, err := os.ReadFile(filepath.Join(f.root, "CHANGELOG.md"))
	if err != nil {
		return Result{}, errors.New("no CHANGELOG.md at " + f.root)
	}

	f.names, err = os.ReadDir(filepath.Join(f.root, "changelog.d"))
	if err != nil {
		return Result{Stdout: noFragmentMsg}, nil
	}

	for _, e := range f.names {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(f.root, "changelog.d", e.Name())
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		base := e.Name()
		m := fragNameRE.FindStringSubmatch(base)
		if m == nil {
			return Result{}, fmt.Errorf("malformed fragment name: %s (want YYYY-MM-DD-<commithash>.md)", base)
		}
		f.count++
		f.byDate[m[1]] = append(f.byDate[m[1]], frag{
			path: path,
			base: base,
			date: m[1],
			hash: m[2],
		})
	}
	if f.count == 0 {
		return Result{Stdout: noFragmentMsg}, nil
	}
	if err := f.warnStale(); err != nil {
		return f.res, err
	}

	f.lines, f.hadNL = splitLines(data)
	for i, line := range f.lines {
		if m := headingRE.FindStringSubmatch(line); m != nil {
			f.headings = append(f.headings, i)
			f.sectDate = append(f.sectDate, m[1])
			f.merged[m[1]] = true
		}
	}
	for _, frags := range f.byDate {
		f.dates = append(f.dates, frags[0].date)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(f.dates)))

	if err := f.build(); err != nil {
		return f.res, err
	}
	removed, err := f.write()
	if err != nil {
		return f.res, err
	}
	f.res.Stdout = fmt.Sprintf("folded %d fragment(s) into CHANGELOG.md\n", removed)
	if removed > 0 {
		if pw.OnPath() {
			if err := pw.Write(filepath.Join(f.root, "CHANGELOG.md")); err != nil {
				return f.res, errors.New("prettier --write failed; CHANGELOG.md is folded but not reflowed")
			}
		} else {
			f.res.Warnings = append(f.res.Warnings,
				"WARNING: prettier not on PATH; CHANGELOG.md was folded but not reflowed")
		}
	}
	return f.res, nil
}

// Pending lists the changelog.d/ fragments that have not been folded into
// CHANGELOG.md yet. It is read-only: it changes no files. Folding deletes a
// fragment once it is folded, so everything still sitting in changelog.d/
// is pending by definition.
//
// Fragments print in fold order — dates descending, newest commit first,
// basename as the tiebreak — so the list doubles as a preview of the next
// fold. Where fold hard-fails on a malformed fragment, pending reports the
// problem as a warning and lists the fragment anyway, so no entry is
// hidden.
func Pending(git Git) (Result, error) {
	root, ok := git.Toplevel()
	if !ok {
		root, _ = os.Getwd()
	}
	names, err := os.ReadDir(filepath.Join(root, "changelog.d"))
	if err != nil {
		return Result{Stdout: noPendingMsg}, nil
	}

	type item struct {
		frag frag
		ts   int64
		text string
	}
	items := []item{}
	count := 0
	res := Result{}
	targets := staleTargets(git, root)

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
		it := item{frag: frag{path: path, base: base}, ts: sentinelTS}
		if m := fragNameRE.FindStringSubmatch(base); m != nil {
			it.frag.date, it.frag.hash = m[1], m[2]
			if s, ok := git.CommitTime(root, it.frag.hash); ok {
				if n, err := strconv.ParseInt(s, 10, 64); err == nil {
					it.ts = n
				}
			}
			if len(targets) > 0 && staleFrag(git, root, it.frag.hash, targets) {
				res.Warnings = append(res.Warnings, fmt.Sprintf(
					"warning: fragment %s references %s, which is not reachable from %s — a rebase or amend after the fragment was minted? while the fragment commit is unpushed, re-mint the fragment (new filename and lead) and amend the branch tip — the push stays a plain fast-forward; once pushed, the branch is frozen (every force-push flavor is denied), so fix forward: git reset --soft origin/<branch>, git mv the fragment to the new name, sed the lead to the new hash, git add, then commit and push the re-mint as a plain commit",
					base, it.frag.hash, strings.Join(targets, " ")))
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
		switch {
		case len(body) == 0:
			res.Warnings = append(res.Warnings, "warning: empty fragment: "+base)
			it.text = "(empty fragment)"
		case it.frag.hash != "" && strings.HasPrefix(body[0], "- `"+it.frag.hash+"` — "):
			it.text = strings.TrimPrefix(body[0], "- `"+it.frag.hash+"` — ")
		case it.frag.hash != "":
			res.Warnings = append(res.Warnings, fmt.Sprintf(
				"warning: fragment %s must start with '- `%s` — '", base, it.frag.hash))
			it.text = body[0]
		default:
			it.text = body[0]
		}
		items = append(items, it)
		count++
	}
	if count == 0 {
		return Result{Stdout: noPendingMsg}, nil
	}
	sort.Slice(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.frag.date != b.frag.date {
			return a.frag.date > b.frag.date
		}
		if a.ts != b.ts {
			return a.ts > b.ts
		}
		return a.frag.base < b.frag.base
	})
	lines := make([]string, 0, len(items))
	for _, it := range items {
		date, commit := it.frag.date, "no commit"
		if date == "" {
			date = "no date"
		}
		if it.frag.hash != "" {
			commit = "commit " + it.frag.hash
		}
		lines = append(lines, fmt.Sprintf("%s (%s, %s) — %s", it.frag.base, date, commit, it.text))
	}
	res.Stdout = strings.Join(lines, "\n") + "\n" +
		fmt.Sprintf("%d fragment(s) pending in changelog.d/ — fold them with 'factory changelog fold'\n", count)
	return res, nil
}

type folder struct {
	git  Git
	pw   Prettier
	root string

	names  []os.DirEntry
	count  int
	byDate map[string][]frag
	dates  []string

	lines    []string
	hadNL    bool
	headings []int
	sectDate []string
	merged   map[string]bool

	out []string
	res Result
}

func splitLines(data []byte) ([]string, bool) {
	if len(data) == 0 {
		return nil, false
	}
	hadNL := data[len(data)-1] == '\n'
	if hadNL {
		data = data[:len(data)-1]
	}
	return strings.Split(string(data), "\n"), hadNL
}

// staleTargets names the refs a fragment's commit must be reachable from
// for the fragment to be foldable: origin/master and HEAD, whichever the
// repo actually has.
func staleTargets(git Git, root string) []string {
	var targets []string
	for _, ref := range []string{"origin/master", "HEAD"} {
		if git.Verify(root, ref+"^{commit}") {
			targets = append(targets, ref)
		}
	}
	return targets
}

// staleFrag reports whether a fragment's commit is unreachable from every
// stale target — the hash no longer describes the real history, so folding
// it would mint a broken entry.
func staleFrag(git Git, root, hash string, targets []string) bool {
	if !git.Verify(root, hash+"^{commit}") {
		return true
	}
	for _, t := range targets {
		if git.Ancestor(root, hash+"^{commit}", t) {
			return false
		}
	}
	return true
}

func (f *folder) warnStale() error {
	targets := staleTargets(f.git, f.root)
	if len(targets) == 0 {
		return nil
	}
	for _, e := range f.names {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(f.root, "changelog.d", e.Name())
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		base := e.Name()
		hash := strings.TrimSuffix(base[11:], ".md")
		if staleFrag(f.git, f.root, hash, targets) {
			f.res.Warnings = append(f.res.Warnings, fmt.Sprintf(
				"warning: fragment %s references %s, which is not reachable from %s — a rebase or amend after the fragment was minted? while the fragment commit is unpushed, re-mint the fragment (new filename and lead) and amend the branch tip — the push stays a plain fast-forward; once pushed, the branch is frozen (every force-push flavor is denied), so fix forward: git reset --soft origin/<branch>, git mv the fragment to the new name, sed the lead to the new hash, git add, then commit and push the re-mint as a plain commit",
				base, hash, strings.Join(targets, " ")))
		}
	}
	return nil
}

func (f *folder) ordered(date string) []frag {
	fs := f.byDate[date]
	type keyed struct {
		ts   int64
		base string
		f    frag
	}
	ks := make([]keyed, 0, len(fs))
	for _, fr := range fs {
		ts := int64(sentinelTS)
		if s, ok := f.git.CommitTime(f.root, fr.hash); ok {
			if n, err := strconv.ParseInt(s, 10, 64); err == nil {
				ts = n
			}
		}
		ks = append(ks, keyed{ts: ts, base: fr.base, f: fr})
	}
	sort.Slice(ks, func(i, j int) bool {
		if ks[i].ts != ks[j].ts {
			return ks[i].ts > ks[j].ts
		}
		return ks[i].base < ks[j].base
	})
	out := make([]frag, 0, len(ks))
	for _, k := range ks {
		out = append(out, k.f)
	}
	return out
}

func (f *folder) build() error {
	firstH := len(f.lines)
	if len(f.headings) > 0 {
		firstH = f.headings[0]
	}
	f.out = append(f.out, f.lines[:firstH]...)

	emitted := map[string]bool{}
	n := len(f.headings)
	for s := 0; s < n; s++ {
		h := f.headings[s]
		d := f.sectDate[s]
		for _, nd := range f.dates {
			if emitted[nd] {
				continue
			}
			if nd > d {
				if err := f.emitNewSection(nd, f.ordered(nd)); err != nil {
					return err
				}
				emitted[nd] = true
			}
		}
		bodyEnd := len(f.lines)
		if s+1 < n {
			bodyEnd = f.headings[s+1]
		}
		f.out = append(f.out, f.lines[h])
		if f.merged[d] {
			if err := f.mergeIntoSection(h, bodyEnd, f.ordered(d)); err != nil {
				return err
			}
			emitted[d] = true
		} else {
			f.out = append(f.out, f.lines[h+1:bodyEnd]...)
		}
	}
	for _, nd := range f.dates {
		if emitted[nd] {
			continue
		}
		if err := f.emitNewSection(nd, f.ordered(nd)); err != nil {
			return err
		}
		emitted[nd] = true
	}
	return nil
}

func (f *folder) emitNewSection(d string, fs []frag) error {
	if len(f.out) > 0 && f.out[len(f.out)-1] != "" {
		f.out = append(f.out, "")
	}
	f.out = append(f.out, "## "+d, "")
	return f.emitEntries(fs)
}

func (f *folder) emitEntries(fs []frag) error {
	for _, fr := range fs {
		data, _ := os.ReadFile(fr.path)
		body, _ := splitLines(data)
		for len(body) > 0 && body[0] == "" {
			body = body[1:]
		}
		for len(body) > 0 && body[len(body)-1] == "" {
			body = body[:len(body)-1]
		}
		if len(body) == 0 {
			return errors.New("empty fragment: " + fr.base)
		}
		lead := "- `" + fr.hash + "` — "
		if !strings.HasPrefix(body[0], lead) {
			return fmt.Errorf("fragment %s must start with '- `%s` — '", fr.base, fr.hash)
		}
		f.out = append(f.out, body...)
		f.out = append(f.out, "")
	}
	return nil
}

func (f *folder) mergeIntoSection(h, bodyEnd int, fs []frag) error {
	pos := bodyEnd
	for k := h + 1; k < bodyEnd; k++ {
		if strings.HasPrefix(f.lines[k], "- ") {
			pos = k
			break
		}
	}
	if pos == bodyEnd {
		pos = h + 1
		for pos < bodyEnd && f.lines[pos] == "" {
			pos++
		}
	}
	for k := h + 1; k < pos; k++ {
		f.out = append(f.out, f.lines[k])
	}
	if pos == h+1 && pos < bodyEnd && strings.HasPrefix(f.lines[pos], "- ") {
		f.out = append(f.out, "")
	}
	if err := f.emitEntries(fs); err != nil {
		return err
	}
	f.out = append(f.out, f.lines[pos:bodyEnd]...)
	return nil
}

func (f *folder) write() (int, error) {
	changelog := filepath.Join(f.root, "CHANGELOG.md")
	tmp, err := os.CreateTemp(f.root, "CHANGELOG.md.tmp.XXXXXX")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	defer func() {
		os.Remove(tmpName)
		tmp.Close()
	}()

	var content []byte
	switch {
	case len(f.out) == 0:
	case f.hadNL:
		content = []byte(strings.Join(f.out, "\n") + "\n")
	default:
		content = []byte(strings.Join(f.out, "\n"))
	}
	if _, err := tmp.Write(content); err != nil {
		return 0, err
	}
	if err := tmp.Close(); err != nil {
		return 0, err
	}
	if err := os.Rename(tmpName, changelog); err != nil {
		return 0, err
	}

	removed := 0
	for _, e := range f.names {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		path := filepath.Join(f.root, "changelog.d", e.Name())
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return removed, err
		}
		removed++
	}
	return removed, nil
}
