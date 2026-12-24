package changelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const pendingOldChangelog = `# Changelog

All notable changes to this repo.

## 2026-11-01

- ` + "`aaaaaaa`" + ` — november body.
`

func TestChangelogPendingListsInFoldOrder(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 100)
	r.commit("0000002", 200)
	r.commit("0000003", 300)
	r.commit("0000004", 400)
	r.commit("0000005", 400)
	r.commit("0000010", 500)
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — oldest feature.")
	r.frag(t, "2026-12-14-0000002.md", "- `0000002` — second feature.")
	r.frag(t, "2026-12-15-0000003.md", "- `0000003` — newest feature.")
	r.frag(t, "2026-12-15-0000004.md", "- `0000004` — first feature.")
	r.frag(t, "2026-12-15-0000005.md", "- `0000005` — tie feature.")
	r.frag(t, "2026-12-01-0000010.md", "- `0000010` — dated feature.")

	want := `2026-12-15-0000004.md (2026-12-15, commit 0000004) — first feature.
2026-12-15-0000005.md (2026-12-15, commit 0000005) — tie feature.
2026-12-15-0000003.md (2026-12-15, commit 0000003) — newest feature.
2026-12-15-0000001.md (2026-12-15, commit 0000001) — oldest feature.
2026-12-14-0000002.md (2026-12-14, commit 0000002) — second feature.
2026-12-01-0000010.md (2026-12-01, commit 0000010) — dated feature.
6 fragment(s) pending in changelog.d/ — fold them with 'factory changelog fold'
`
	res, err := Pending(r.git)
	noErr(t, err)
	if res.Stdout != want {
		t.Fatalf("pending must list fragments in fold order (dates desc, commit ts desc, basename tiebreak):\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if n := len(res.Warnings); n != 0 {
		t.Fatalf("%d warnings %v: want none", n, res.Warnings)
	}

	// Read-only: nothing on disk may move.
	if got := r.folded(t); got != pendingOldChangelog {
		t.Fatalf("pending must not touch CHANGELOG.md:\nwant:\n%s\ngot:\n%s", pendingOldChangelog, got)
	}
	entries, err := os.ReadDir(filepath.Join(r.dir, "changelog.d"))
	noErr(t, err)
	if len(entries) != 6 {
		t.Fatalf("%d fragments left in changelog.d/: want 6", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(r.dir, "changelog.d", "2026-12-14-0000002.md"))
	noErr(t, err)
	if !strings.Contains(string(data), "second feature") {
		t.Fatalf("fragment content changed: %q", data)
	}
}

func TestChangelogPendingMissingFragDir(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	res, err := Pending(r.git)
	noErr(t, err)
	if res.Stdout != noPendingMsg {
		t.Fatalf("a repo without changelog.d/ must report nothing pending:\nwant: %q\ngot:  %q", noPendingMsg, res.Stdout)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings %v: want none", res.Warnings)
	}
}

func TestChangelogPendingEmptyDir(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	if err := os.MkdirAll(filepath.Join(r.dir, "changelog.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := Pending(r.git)
	noErr(t, err)
	if res.Stdout != noPendingMsg {
		t.Fatalf("an empty changelog.d/ must report nothing pending:\nwant: %q\ngot:  %q", noPendingMsg, res.Stdout)
	}
}

func TestChangelogPendingStaleWarnsButLists(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 400)
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — reachable feature.")
	r.frag(t, "2026-12-15-deadbee.md", "- `deadbee` — ghost entry.")

	wantWarn := "warning: fragment 2026-12-15-deadbee.md references deadbee, which is not reachable from HEAD — a rebase or amend after the fragment was minted? while the fragment commit is unpushed, re-mint the fragment (new filename and lead) and amend the branch tip — the push stays a plain fast-forward; once pushed, the branch is frozen (every force-push flavor is denied), so fix forward: git reset --soft origin/<branch>, git mv the fragment to the new name, sed the lead to the new hash, git add, then commit and push the re-mint as a plain commit"
	res, err := Pending(r.git)
	noErr(t, err)
	if len(res.Warnings) != 1 || res.Warnings[0] != wantWarn {
		t.Fatalf("warnings:\nwant: [%q]\ngot:  %v", wantWarn, res.Warnings)
	}
	wantList := "2026-12-15-0000001.md (2026-12-15, commit 0000001) — reachable feature."
	if !strings.Contains(res.Stdout, wantList) || !strings.Contains(res.Stdout, "2026-12-15-deadbee.md") {
		t.Fatalf("both entries must stay listed:\nstdout:\n%s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "(2026-12-15, commit deadbee) — ghost entry.") {
		t.Fatalf("the stale fragment must still show its date, commit and text:\nstdout:\n%s", res.Stdout)
	}
}

func TestChangelogPendingMalformedNameWarnsButLists(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 400)
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — proper feature.")
	r.frag(t, "notes.md", "a loose note.")

	wantWarn := "warning: malformed fragment name: notes.md (want YYYY-MM-DD-<commithash>.md)"
	res, err := Pending(r.git)
	noErr(t, err)
	if len(res.Warnings) != 1 || res.Warnings[0] != wantWarn {
		t.Fatalf("warnings:\nwant: [%q]\ngot:  %v", wantWarn, res.Warnings)
	}
	want := `2026-12-15-0000001.md (2026-12-15, commit 0000001) — proper feature.
notes.md (no date, no commit) — a loose note.
2 fragment(s) pending in changelog.d/ — fold them with 'factory changelog fold'
`
	if res.Stdout != want {
		t.Fatalf("the unparseable fragment must list last:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
}

func TestChangelogPendingWarnsOnBadContent(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 300)
	r.commit("0000007", 200)
	r.commit("0000009", 100)
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — proper feature.")
	r.frag(t, "2026-12-15-0000007.md", "")
	r.frag(t, "2026-12-15-0000009.md", "wrong lead line")

	res, err := Pending(r.git)
	noErr(t, err)
	want := []string{
		"warning: empty fragment: 2026-12-15-0000007.md",
		"warning: fragment 2026-12-15-0000009.md must start with '- `0000009` — '",
	}
	if len(res.Warnings) != len(want) {
		t.Fatalf("warnings %v: want %v", res.Warnings, want)
	}
	for i, w := range want {
		if res.Warnings[i] != w {
			t.Fatalf("warning %d:\nwant: %q\ngot:  %q", i, w, res.Warnings[i])
		}
	}
	if !strings.Contains(res.Stdout, "2026-12-15-0000007.md (2026-12-15, commit 0000007) — (empty fragment)") {
		t.Fatalf("the empty fragment must still be listed:\nstdout:\n%s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "2026-12-15-0000009.md (2026-12-15, commit 0000009) — wrong lead line") {
		t.Fatalf("the mis-shapen fragment's raw line must stay visible:\nstdout:\n%s", res.Stdout)
	}
	if !strings.Contains(res.Stdout, "2026-12-15-0000001.md (2026-12-15, commit 0000001) — proper feature.") {
		t.Fatalf("bad fragments must not hide the valid entries:\nstdout:\n%s", res.Stdout)
	}
}

func TestChangelogPendingSkipsDotfilesAndNonRegular(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 300)
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — real feature.")
	r.frag(t, ".draft.md", "half-written note.")
	if err := os.Mkdir(filepath.Join(r.dir, "changelog.d", "2026-12-15-dead100.md"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := Pending(r.git)
	noErr(t, err)
	want := `2026-12-15-0000001.md (2026-12-15, commit 0000001) — real feature.
1 fragment(s) pending in changelog.d/ — fold them with 'factory changelog fold'
`
	if res.Stdout != want {
		t.Fatalf("dotfiles and non-regular entries must not surface:\nwant:\n%s\ngot:\n%s", want, res.Stdout)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("warnings %v: want none", res.Warnings)
	}
}

func TestChangelogPendingSortsMissingTimestampLast(t *testing.T) {
	r := newRepo(t, pendingOldChangelog)
	r.commit("0000001", 300)
	// Verify-able but never timed: CommitTime misses, so the fragment
	// carries the sentinel timestamp and must sort last within its date,
	// the same fallback fold's ordering applies.
	r.git.known["0000002"] = true
	r.git.ancestors[[2]string{"0000002", "HEAD"}] = true
	r.frag(t, "2026-12-15-0000002.md", "- `0000002` — untimed feature.")
	r.frag(t, "2026-12-15-0000001.md", "- `0000001` — timed feature.")

	res, err := Pending(r.git)
	noErr(t, err)
	want := []string{
		"2026-12-15-0000001.md (2026-12-15, commit 0000001) — timed feature.",
		"2026-12-15-0000002.md (2026-12-15, commit 0000002) — untimed feature.",
	}
	got := strings.Split(strings.TrimSuffix(res.Stdout, "\n"), "\n")
	if len(got) != len(want)+1 {
		t.Fatalf("unexpected stdout shape:\n%s", res.Stdout)
	}
	for i, w := range want {
		if got[i] != w {
			t.Fatalf("order mismatch at %d:\nwant: %q\ngot:  %q", i, w, got[i])
		}
	}
}
