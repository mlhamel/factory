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

func (f *folder) warnStale() error {
	var targets []string
	for _, ref := range []string{"origin/master", "HEAD"} {
		if f.git.Verify(f.root, ref+"^{commit}") {
			targets = append(targets, ref)
		}
	}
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
		ok := false
		if f.git.Verify(f.root, hash+"^{commit}") {
			for _, t := range targets {
				if f.git.Ancestor(f.root, hash+"^{commit}", t) {
					ok = true
					break
				}
			}
		}
		if !ok {
			f.res.Warnings = append(f.res.Warnings, fmt.Sprintf(
				"warning: fragment %s references %s, which is not reachable from %s — a rebase or amend after the fragment was minted? re-mint the fragment (new filename and lead) and amend the branch tip",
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
