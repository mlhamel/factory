package changelog

import (
	"os"
	"path/filepath"
	"testing"
)

const sinceCutTS = int64(1797347169) // the v0.1.0 cut, 2026-12-15

func TestSinceListsUnreleasedAfterTag(t *testing.T) {
	const changelog = "" +
		"## 2026-12-16\n\n" +
		"- `aaaaaaa` — add the changelog view\n\n" +
		"- `a11ce5b` — dedupe folded entries\n\n" +
		"## 2026-12-15\n\n" +
		"- `bbbbbbb` — fold the pending pipeline\n\n" +
		"- `ccccccc` — late fix committed after the cut\n\n" +
		"## 2026-12-01\n\n" +
		"- `ddddddd` — boot the queue\n"
	r := newRepo(t, changelog)
	r.tag("v0.1.0", sinceCutTS)
	r.commit("aaaaaaa", 1797500000)
	r.commit("a11ce5b", 1797450000)
	r.commit("ccccccc", sinceCutTS+1) // one second past the cut, same section date
	r.commit("bbbbbbb", 1797000000)
	r.inTag("bbbbbbb", "v0.1.0")
	r.commit("ddddddd", 1796000000)
	r.inTag("ddddddd", "v0.1.0")
	r.commit("7b879b3", 1797400000)
	r.commit("3b937cc", sinceCutTS+600) // shipped with the release: ancestry wins over its later time
	r.inTag("3b937cc", "v0.1.0")
	r.frag(t, "2026-12-16-7b879b3.md", "- `7b879b3` — wire the drain slots")
	r.frag(t, "2026-12-16-a11ce5b.md", "- `a11ce5b` — dedupe folded entries") // folded: listed once
	r.frag(t, "2026-12-15-3b937cc.md", "- `3b937cc` — mint release notes")

	res, err := Since(r.git)
	noErr(t, err)
	want := "changes since v0.1.0:\n" +
		"- `aaaaaaa` — add the changelog view\n" +
		"- `a11ce5b` — dedupe folded entries\n" +
		"- `7b879b3` — wire the drain slots\n" +
		"- `ccccccc` — late fix committed after the cut\n" +
		"4 change(s) since v0.1.0\n"
	if res.Stdout != want {
		t.Fatalf("since must list the unreleased changes only, changelog order first:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if n := len(res.Warnings); n != 0 {
		t.Fatalf("%d warnings %v: want none", n, res.Warnings)
	}

	// Read-only: nothing on disk may move.
	if got := r.folded(t); got != changelog {
		t.Fatalf("since must not touch CHANGELOG.md:\nwant:\n%s\ngot:\n%s", changelog, got)
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, "changelog.d"))
	noErr(t, err)
	if len(entries) != 3 {
		t.Fatalf("%d fragments left in changelog.d/: want 3", len(entries))
	}
}

func TestSinceWithoutTagListsEverythingAsUnreleased(t *testing.T) {
	r := newRepo(t, ""+
		"## 2026-12-20\n\n"+
		"- `eeeeeee` — land the slots\n\n"+
		"## 2026-12-10\n\n"+
		"- `ddddddd` — boot the queue\n")
	r.commit("eeeeeee", 1798000000)
	r.commit("ddddddd", 1796000000)
	r.frag(t, "2026-12-15-1a2b3c4.md", "- `1a2b3c4` — sketch the view")

	res, err := Since(r.git)
	noErr(t, err)
	want := "no release tag reachable from HEAD — listing all unreleased changes:\n" +
		"- `eeeeeee` — land the slots\n" +
		"- `1a2b3c4` — sketch the view\n" +
		"- `ddddddd` — boot the queue\n" +
		"3 unreleased change(s)\n"
	if res.Stdout != want {
		t.Fatalf("without a reachable tag Since must say so plainly and list every change:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if n := len(res.Warnings); n != 0 {
		t.Fatalf("%d warnings %v: want none", n, res.Warnings)
	}
}

func TestSinceNoChangesSaysSoAndExitsClean(t *testing.T) {
	t.Run("since tag", func(t *testing.T) {
		r := newRepo(t, "## 2026-12-01\n\n- `ddddddd` — boot the queue\n")
		r.tag("v0.1.0", sinceCutTS)
		r.commit("ddddddd", 1796000000)
		r.inTag("ddddddd", "v0.1.0")

		res, err := Since(r.git)
		noErr(t, err)
		if want := "no changes since v0.1.0\n"; res.Stdout != want {
			t.Fatalf("since must say the view is empty:\nwant: %q\ngot:  %q", want, res.Stdout)
		}
		if n := len(res.Warnings); n != 0 {
			t.Fatalf("%d warnings %v: want none", n, res.Warnings)
		}
	})
	t.Run("no tag, no changelog, no fragments", func(t *testing.T) {
		r := newRepo(t, "")

		res, err := Since(r.git)
		noErr(t, err)
		if want := "no unreleased changes\n"; res.Stdout != want {
			t.Fatalf("since must say the view is empty:\nwant: %q\ngot:  %q", want, res.Stdout)
		}
		wantWarn := []string{"warning: CHANGELOG.md not found"}
		if !equalStrings(res.Warnings, wantWarn) {
			t.Fatalf("warnings:\nwant: %v\ngot:  %v", wantWarn, res.Warnings)
		}
	})
}

func TestSincePicksNewestReachableSemverTag(t *testing.T) {
	r := newRepo(t, ""+
		"## 2026-12-16\n\n"+
		"- `eeeeeee` — fresh work\n\n"+
		"## 2026-12-01\n\n"+
		"- `ddddddd` — boot the queue\n")
	r.tag("v0.1.0", 1795000000)
	r.tag("v0.2.0", 1796000000)
	r.tag("v1.2.3", sinceCutTS)
	r.git.tags = append(r.git.tags, "v9.9.9") // reachable? no: tag hangs off an abandoned branch
	r.git.times["v9.9.9"] = 1799000000
	r.git.known["v9.9.9"] = true
	r.git.tags = append(r.git.tags, "unrelated-tag") // not a release version
	r.commit("eeeeeee", 1797500000)
	r.commit("ddddddd", 1796000000)
	r.inTag("ddddddd", "v1.2.3")

	res, err := Since(r.git)
	noErr(t, err)
	want := "changes since v1.2.3:\n" +
		"- `eeeeeee` — fresh work\n" +
		"1 change(s) since v1.2.3\n"
	if res.Stdout != want {
		t.Fatalf("since must cut against the newest reachable semver tag, unreachable and\nnon-version tags skipped:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if n := len(res.Warnings); n != 0 {
		t.Fatalf("%d warnings %v: want none", n, res.Warnings)
	}
}

func TestSinceReleaseCutFallsBackThroughAncestryTimeThenDate(t *testing.T) {
	r := newRepo(t, ""+
		"## 2026-12-20\n\n"+
		"- `eeeeeee` — amended into the release later\n\n"+
		"## 2026-12-15\n\n"+
		"- `fffffff` — one second under the cut\n\n"+
		"## 2026-12-10\n\n"+
		"- `f0f0f0f` — ghost hash, only the section date survives\n\n"+
		"## 2026-12-01\n\n"+
		"- mint the release notes\n\n"+
		"## 2026-12-16\n\n"+
		"- `9a9a9a9` — committed after the cut\n")
	r.tag("v0.1.0", sinceCutTS)
	r.commit("eeeeeee", sinceCutTS+3600)
	r.inTag("eeeeeee", "v0.1.0") // ancestry beats its later commit time
	r.commit("fffffff", sinceCutTS-1)
	// f0f0f0f: no commit stub at all — CommitTime misses and the section date settles it.
	// The hashless entry settles on its section date alone.
	r.commit("9a9a9a9", sinceCutTS+100)

	res, err := Since(r.git)
	noErr(t, err)
	want := "changes since v0.1.0:\n" +
		"- `9a9a9a9` — committed after the cut\n" +
		"1 change(s) since v0.1.0\n"
	if res.Stdout != want {
		t.Fatalf("ancestry, then committer time, then section date must decide the cut,\nand none of them may swallow a post-cut change:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if n := len(res.Warnings); n != 0 {
		t.Fatalf("%d warnings %v: want none", n, res.Warnings)
	}
}

func TestSinceWarnsButKeepsListingBrokenFragments(t *testing.T) {
	r := newRepo(t, "") // no CHANGELOG.md: warn and keep going
	r.frag(t, "2026-12-16-e4d2e4d.md", "")
	r.frag(t, "notes.md", "- a stray thought")

	res, err := Since(r.git)
	noErr(t, err)
	want := "no release tag reachable from HEAD — listing all unreleased changes:\n" +
		"(empty fragment)\n" +
		"- a stray thought\n" +
		"2 unreleased change(s)\n"
	if res.Stdout != want {
		t.Fatalf("broken fragments must be warned about, not hidden:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	wantWarn := []string{
		"warning: CHANGELOG.md not found",
		"warning: empty fragment: 2026-12-16-e4d2e4d.md",
		"warning: malformed fragment name: notes.md (want YYYY-MM-DD-<commithash>.md)",
	}
	if !equalStrings(res.Warnings, wantWarn) {
		t.Fatalf("warnings:\nwant: %v\ngot:  %v", wantWarn, res.Warnings)
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, "changelog.d"))
	noErr(t, err)
	if len(entries) != 2 {
		t.Fatalf("%d fragments left in changelog.d/: want 2", len(entries))
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
