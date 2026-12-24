package changelog

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type stubGit struct {
	root      string
	times     map[string]int64
	known     map[string]bool
	ancestors map[[2]string]bool
	tags      []string
}

func (g *stubGit) Toplevel() (string, bool) {
	return g.root, g.root != ""
}

func (g *stubGit) Verify(_, ref string) bool {
	return g.known[strings.TrimSuffix(ref, "^{commit}")]
}

func (g *stubGit) Ancestor(_, ref, target string) bool {
	return g.ancestors[[2]string{strings.TrimSuffix(ref, "^{commit}"), strings.TrimSuffix(target, "^{commit}")}]
}

func (g *stubGit) CommitTime(_, hash string) (string, bool) {
	ts, ok := g.times[hash]
	if !ok {
		return "", false
	}
	return strconv.FormatInt(ts, 10), true
}

func (g *stubGit) Tags(_ string) []string {
	return g.tags
}

type stubPrettier struct {
	present bool
	fail    bool
	log     []string
}

func (p *stubPrettier) OnPath() bool { return p.present }

func (p *stubPrettier) Write(path string) error {
	p.log = append(p.log, "prettier --write "+path)
	if p.fail {
		return errors.New("exit status 1")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString("<!-- prettier-wrote -->\n")
	return err
}

type repo struct {
	dir string
	git *stubGit
}

func newRepo(t *testing.T, changelog string) *repo {
	t.Helper()
	dir := t.TempDir()
	if changelog != "" {
		if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(changelog), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &repo{dir: dir, git: &stubGit{root: dir, times: map[string]int64{}, known: map[string]bool{"HEAD": true}, ancestors: map[[2]string]bool{}}}
}

func (r *repo) commit(hash string, ts int64) {
	r.git.times[hash] = ts
	r.git.known[hash] = true
	r.git.ancestors[[2]string{hash, "HEAD"}] = true
}

// tag mints a release tag the Since tests see as reachable from HEAD and
// dated ts. For an unreachable tag, delete the ancestry edge by hand:
// delete(git.ancestors, [2]string{name, "HEAD"}).
func (r *repo) tag(name string, ts int64) {
	r.git.tags = append(r.git.tags, name)
	r.git.times[name] = ts
	r.git.known[name] = true
	r.git.ancestors[[2]string{name, "HEAD"}] = true
}

// inTag wires commit hash as an ancestor of tag: the change predates the
// tag cut, whatever its committer time says.
func (r *repo) inTag(hash, tag string) {
	r.git.ancestors[[2]string{hash, tag}] = true
}

func (r *repo) frag(t *testing.T, name, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(r.dir, "changelog.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.dir, "changelog.d", name), []byte(body+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (r *repo) folded(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.dir, "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (r *repo) fragDirEmpty(t *testing.T) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.dir, "changelog.d"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Fatalf("changelog.d not empty: %s", e.Name())
	}
}

func wantErr(t *testing.T, err error, substr string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want error containing %q, got nil", substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("error %q does not contain %q", err.Error(), substr)
	}
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("want no error, got %v", err)
	}
}

func staleFragWarnings(warnings []string) []string {
	var out []string
	for _, w := range warnings {
		if strings.HasPrefix(w, "warning: fragment") {
			out = append(out, w)
		}
	}
	return out
}

const foldFoldedChangelog = `# Changelog

All notable changes to this repo.

## 2026-02-01

- ` + "`1111111`" + ` — old feb entry body.

## 2026-01-01

- ` + "`2222222`" + ` — old jan entry body.
`

func TestChangelogFoldAndRemove(t *testing.T) {
	r := newRepo(t, foldFoldedChangelog)
	h1, h2 := "aa11bb2", "cc33dd4"
	r.commit(h1, 1767200000)
	r.commit(h2, 1767300000)
	r.frag(t, "2026-02-01-"+h1+".md", "- `"+h1+"` — feb entry, merge lands atop the feb section.")
	r.frag(t, "2026-03-01-"+h2+".md", "- `"+h2+"` — march entry, new newest section.")

	pw := &stubPrettier{}
	res, err := Fold(r.git, pw)
	noErr(t, err)
	if res.Stdout != "folded 2 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q: want the fragment count line", res.Stdout)
	}
	if n := len(staleFragWarnings(res.Warnings)); n != 0 {
		t.Fatalf("%d stale-fragment warnings %v: want none", n, res.Warnings)
	}
	want := `# Changelog

All notable changes to this repo.

## 2026-03-01

- ` + "`" + h2 + "`" + ` — march entry, new newest section.

## 2026-02-01

- ` + "`" + h1 + "`" + ` — feb entry, merge lands atop the feb section.

- ` + "`1111111`" + ` — old feb entry body.

## 2026-01-01

- ` + "`2222222`" + ` — old jan entry body.
`
	if got := r.folded(t); got != want {
		t.Fatalf("folded bytes mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
	r.fragDirEmpty(t)

	before := r.folded(t)
	res2, err := Fold(r.git, pw)
	noErr(t, err)
	if res2.Stdout != "no fragments in changelog.d/ — nothing to fold\n" {
		t.Fatalf("stdout %q: want the noop line", res2.Stdout)
	}
	if got := r.folded(t); got != before {
		t.Fatal("second run must leave CHANGELOG.md byte-identical")
	}
}

func TestChangelogDateOrder(t *testing.T) {
	r := newRepo(t, `# Changelog

All notable changes to this repo.

## 2026-01-01

- `+"`1111111`"+` — jan entry.

## 2025-06-01

- `+"`3333333`"+` — jun entry.
`)
	hN, hM, hO := "7770abc", "8888abc", "9999abc"
	r.commit(hN, 1767300000)
	r.commit(hM, 1767200000)
	r.commit(hO, 1767100000)
	r.frag(t, "2026-03-01-"+hN+".md", "- `"+hN+"` — march entry, newest section.")
	r.frag(t, "2026-02-01-"+hM+".md", "- `"+hM+"` — feb entry, new section above jan.")
	r.frag(t, "2024-12-31-"+hO+".md", "- `"+hO+"` — dec entry, appended oldest section.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "folded 3 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
	want := `# Changelog

All notable changes to this repo.

## 2026-03-01

- ` + "`" + hN + "`" + ` — march entry, newest section.

## 2026-02-01

- ` + "`" + hM + "`" + ` — feb entry, new section above jan.

## 2026-01-01

- ` + "`1111111`" + ` — jan entry.

## 2025-06-01

- ` + "`3333333`" + ` — jun entry.

## 2024-12-31

- ` + "`" + hO + "`" + ` — dec entry, appended oldest section.

`
	if got := r.folded(t); got != want {
		t.Fatalf("folded bytes mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestChangelogEntryOrder(t *testing.T) {
	mkRepo := func(dir string) *repo {
		r := &repo{dir: dir, git: &stubGit{root: dir, times: map[string]int64{}, known: map[string]bool{"HEAD": true}, ancestors: map[[2]string]bool{}}}
		if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte("# Changelog\n\nAll notable changes to this repo.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r.commit("aa2b3c4", 1767400000)
		r.commit("bb3c4d5", 1767300000)
		r.commit("cc4d5e6", 1767200000)
		frag := func(name, body string) {
			if err := os.MkdirAll(filepath.Join(dir, "changelog.d"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "changelog.d", name), []byte(body+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		frag("2026-02-01-aa2b3c4.md", "- `aa2b3c4` — alpha entry, newest ts.")
		frag("2026-02-01-bb3c4d5.md", "- `bb3c4d5` — beta entry, middle ts.")
		frag("2026-02-01-cc4d5e6.md", "- `cc4d5e6` — gamma entry, oldest ts.")
		frag("2026-02-01-cafeb00.md", "- `cafeb00` — unknown hash, kept after known entries.")
		frag("2026-02-01-deadbee.md", "- `deadbee` — another unknown hash.")
		return r
	}
	r := mkRepo(t.TempDir())

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "folded 5 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
	want := `# Changelog

All notable changes to this repo.

## 2026-02-01

- ` + "`aa2b3c4`" + ` — alpha entry, newest ts.

- ` + "`bb3c4d5`" + ` — beta entry, middle ts.

- ` + "`cc4d5e6`" + ` — gamma entry, oldest ts.

- ` + "`cafeb00`" + ` — unknown hash, kept after known entries.

- ` + "`deadbee`" + ` — another unknown hash.

`
	if got := r.folded(t); got != want {
		t.Fatalf("folded bytes mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}

	r2 := mkRepo(t.TempDir())
	if _, err := Fold(r2.git, &stubPrettier{}); err != nil {
		t.Fatal(err)
	}
	if r.folded(t) != r2.folded(t) {
		t.Fatal("two repos with identical fragments and commit times must fold byte-identically")
	}
}

func TestChangelogNoop(t *testing.T) {
	r := newRepo(t, `# Changelog

All notable changes to this repo.

## 2026-01-01

- `+"`1111111`"+` — jan entry.
`)
	before := r.folded(t)
	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "no fragments in changelog.d/ — nothing to fold\n" {
		t.Fatalf("stdout %q: want the noop line", res.Stdout)
	}
	if got := r.folded(t); got != before {
		t.Fatal("empty changelog.d must leave CHANGELOG.md byte-identical")
	}

	if err := os.RemoveAll(filepath.Join(r.dir, "changelog.d")); err != nil {
		t.Fatal(err)
	}
	res, err = Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "no fragments in changelog.d/ — nothing to fold\n" {
		t.Fatalf("stdout %q: want the noop line", res.Stdout)
	}
	if got := r.folded(t); got != before {
		t.Fatal("missing changelog.d must leave CHANGELOG.md byte-identical")
	}
}

func TestChangelogNoTrailingNewline(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n\n## 2026-01-01\n\n- `2222222` — old jan entry body.")
	if data, err := os.ReadFile(filepath.Join(r.dir, "CHANGELOG.md")); err != nil || strings.HasSuffix(string(data), "\n") {
		t.Fatal("fixture must not end with a newline")
	}
	r.commit("ff00aa1", 1767200000)
	r.frag(t, "2026-01-01-ff00aa1.md", "- `ff00aa1` — jan entry, merge atop.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
	want := "# Changelog\n\nAll notable changes to this repo.\n\n## 2026-01-01\n\n- `ff00aa1` — jan entry, merge atop.\n\n- `2222222` — old jan entry body."
	if got := r.folded(t); got != want {
		t.Fatalf("folded bytes mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestChangelogBadName(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	before := r.folded(t)
	r.frag(t, "2026-02-01-notahash.md", "- notahash — body does not matter, the name is bad.")

	_, err := Fold(r.git, &stubPrettier{})
	wantErr(t, err, "malformed fragment name: 2026-02-01-notahash.md (want YYYY-MM-DD-<commithash>.md)")
	if got := r.folded(t); got != before {
		t.Fatal("aborted fold must leave CHANGELOG.md byte-identical")
	}
}

func TestChangelogBadBody(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	before := r.folded(t)
	h := "bb3c4d5"
	r.commit(h, 1767300000)
	r.frag(t, "2026-02-01-"+h+".md", "body without the dash-hash-dash prefix")

	_, err := Fold(r.git, &stubPrettier{})
	wantErr(t, err, "fragment 2026-02-01-"+h+".md must start with")
	if got := r.folded(t); got != before {
		t.Fatal("aborted fold must leave CHANGELOG.md byte-identical")
	}

	r.frag(t, "2026-02-01-"+h+".md", "- `deadbee` — body hash differs from the filename.")
	_, err = Fold(r.git, &stubPrettier{})
	wantErr(t, err, "fragment 2026-02-01-"+h+".md must start with '- `"+h+"` — '")
	if got := r.folded(t); got != before {
		t.Fatal("aborted fold must leave CHANGELOG.md byte-identical")
	}
}

func TestChangelogEmptyFragment(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	r.commit("aa11bb2", 1767200000)
	r.frag(t, "2026-02-01-aa11bb2.md", "")
	r.frag(t, "2026-02-01-bb3c4d5.md", "\n\n")

	_, err := Fold(r.git, &stubPrettier{})
	wantErr(t, err, "empty fragment: ")
	if got := r.folded(t); got != "# Changelog\n\nAll notable changes to this repo.\n" {
		t.Fatal("aborted fold must leave CHANGELOG.md byte-identical")
	}
}

func TestChangelogBlankHeadTailTrims(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	r.commit("aa11bb2", 1767200000)
	r.frag(t, "2026-02-01-aa11bb2.md", "\n- `aa11bb2` — trimmed of blank edges.\n\n")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
	want := "# Changelog\n\nAll notable changes to this repo.\n\n## 2026-02-01\n\n- `aa11bb2` — trimmed of blank edges.\n\n"
	if got := r.folded(t); got != want {
		t.Fatalf("folded bytes mismatch:\n--- got ---\n%s--- want ---\n%s", got, want)
	}
}

func TestChangelogStaleHashUnresolvable(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	r.commit("1111111", 1767100000)
	r.frag(t, "2026-02-01-0ddba11.md", "- `0ddba11` — entry naming a hash that resolves nowhere.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	stale := staleFragWarnings(res.Warnings)
	if len(stale) != 1 {
		t.Fatalf("want exactly one stale-fragment warning, got %d: %v", len(stale), res.Warnings)
	}
	w := stale[0]
	if !strings.Contains(w, "fragment 2026-02-01-0ddba11.md references 0ddba11, which is not reachable from HEAD — ") {
		t.Fatalf("warning %q: want fragment, hash and refs named", w)
	}
	if !strings.Contains(w, "re-mint the fragment") {
		t.Fatalf("warning %q: want the re-mint advice", w)
	}
	if !strings.Contains(w, "amend the branch tip") || !strings.Contains(w, "the push stays a plain fast-forward") {
		t.Fatalf("warning %q: want the amend-while-unpushed case", w)
	}
	if !strings.Contains(w, "fix forward") || !strings.Contains(w, "every force-push flavor is denied") {
		t.Fatalf("warning %q: want the fix-forward-once-pushed case", w)
	}
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q: the stale-hash fold still folds", res.Stdout)
	}
	if got := r.folded(t); !strings.Contains(got, "- `0ddba11` — entry naming a hash") {
		t.Fatal("the stale-hash entry is still stamped into CHANGELOG.md")
	}
}

func TestChangelogStaleHashUnreachable(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	h1 := "ee6f708"
	r.commit(h1, 1767200000)
	delete(r.git.ancestors, [2]string{h1, "HEAD"})
	r.frag(t, "2026-02-01-"+h1+".md", "- `"+h1+"` — entry for the change commit the amend killed.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	stale := staleFragWarnings(res.Warnings)
	if len(stale) != 1 {
		t.Fatalf("want exactly one stale-fragment warning, got %d: %v", len(stale), res.Warnings)
	}
	if !strings.Contains(stale[0], "fragment 2026-02-01-"+h1+".md references "+h1+", which is not reachable from") {
		t.Fatalf("warning %q: want the fragment and its dead hash named", stale[0])
	}
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q: the unreachable-hash fold still folds", res.Stdout)
	}
	if got := r.folded(t); !strings.Contains(got, "- `"+h1+"` — entry for the change commit") {
		t.Fatal("the unreachable-hash entry is still stamped")
	}
}

func TestChangelogFreshHashSilent(t *testing.T) {
	r := newRepo(t, "# Changelog\n\nAll notable changes to this repo.\n")
	h := "ff00aa1"
	r.commit(h, 1767200000)
	r.frag(t, "2026-02-01-"+h+".md", "- `"+h+"` — fresh entry naming the change commit at the branch tip.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if n := len(staleFragWarnings(res.Warnings)); n != 0 {
		t.Fatalf("%d stale-fragment warnings %v: a reachable commit raises none", n, res.Warnings)
	}
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
}

func TestChangelogPrettierReflow(t *testing.T) {
	r := newRepo(t, `# Changelog

All notable changes to this repo.

## 2026-01-01

- `+"`2222222`"+` — old jan entry body.
`)
	h := "ff00aa1"
	r.commit(h, 1767200000)
	r.frag(t, "2026-01-01-"+h+".md", "- `"+h+"` — jan entry, hand-wrapped on purpose.")

	pw := &stubPrettier{present: true}
	res, err := Fold(r.git, pw)
	noErr(t, err)
	if len(pw.log) != 1 || pw.log[0] != "prettier --write "+filepath.Join(r.dir, "CHANGELOG.md") {
		t.Fatalf("prettier log %v: want exactly one --write on the folded changelog", pw.log)
	}
	if got := r.folded(t); !strings.Contains(got, "<!-- prettier-wrote -->") {
		t.Fatal("prettier wrote the folded changelog")
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings %v: no missing-prettier warning when prettier runs", res.Warnings)
	}
	if got := r.folded(t); !strings.Contains(got, "- `"+h+"` — jan entry, hand-wrapped on purpose.\n\n- `2222222` — old jan entry body.") {
		t.Fatal("merge must land atop the existing entries")
	}
}

func TestChangelogPrettierMissing(t *testing.T) {
	r := newRepo(t, `# Changelog

All notable changes to this repo.

## 2026-01-01

- `+"`2222222`"+` — old jan entry body.
`)
	h := "ff00aa1"
	r.commit(h, 1767200000)
	r.frag(t, "2026-01-01-"+h+".md", "- `"+h+"` — jan entry, hand-wrapped on purpose.")

	res, err := Fold(r.git, &stubPrettier{})
	noErr(t, err)
	if res.Stdout != "folded 1 fragment(s) into CHANGELOG.md\n" {
		t.Fatalf("stdout %q", res.Stdout)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "WARNING: prettier not on PATH; CHANGELOG.md was folded but not reflowed" {
		t.Fatalf("warnings %v: want the missing-prettier warning", res.Warnings)
	}
	r.fragDirEmpty(t)
	if got := r.folded(t); !strings.Contains(got, "- `"+h+"` — jan entry, hand-wrapped on purpose.") {
		t.Fatal("folding without prettier keeps the entry as written")
	}
}

func TestChangelogPrettierFails(t *testing.T) {
	r := newRepo(t, `# Changelog

All notable changes to this repo.

## 2026-01-01

- `+"`2222222`"+` — old jan entry body.
`)
	h := "ff00aa1"
	r.commit(h, 1767200000)
	r.frag(t, "2026-01-01-"+h+".md", "- `"+h+"` — jan entry, hand-wrapped on purpose.")

	pw := &stubPrettier{present: true, fail: true}
	res, err := Fold(r.git, pw)
	wantErr(t, err, "prettier --write failed; CHANGELOG.md is folded but not reflowed")
	r.fragDirEmpty(t)
	if got := r.folded(t); !strings.Contains(got, "- `"+h+"` — jan entry, hand-wrapped on purpose.") {
		t.Fatal("folded entry survives the prettier failure")
	}
	_ = res
}
