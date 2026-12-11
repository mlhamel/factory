package queue

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// The drainer's claim comment is the only GitHub artifact the live
// progress of a session can be pinned to without spamming the issue
// with fresh comments: the URL `gh issue comment` prints at claim time
// carries the comment ID, and everything after that edits the same
// comment in place. The ID is captured into the claim sidecar next to
// the session log — `issue-<n>-<stamp>.claim.json`, the estimate
// sidecar's sibling. A session whose ID was never captured stays
// silent: the updater never guesses a comment to edit, never appends
// a hidden marker, and a missing or unresolvable ID is
// indistinguishable from no progress update.
const (
	claimProgressMarker = "Live progress: "
	claimEditGap        = 3 * time.Minute
	claimEditStep       = 5
)

// claimStateFileRe matches the base session logs the run pass names
// by construction (`issue-<n>-<stamp>.log`) and only those: review-pass
// `-<kind>` variants have no claim comment of their own.
var claimStateFileRe = regexp.MustCompile(`^issue-(\d+)-(\d{8}-\d{6})\.log$`)

var claimCommentIDRe = regexp.MustCompile(`#issuecomment-(\d+)`)

type claimState struct {
	CommentID   string `json:"comment_id"`
	LastPercent int    `json:"last_percent"`
	LastStep    string `json:"last_step"`
	LastEditAt  string `json:"last_edit_at"`
	Done        bool   `json:"done"`
	DoneNote    string `json:"done_note"`
}

func claimFile(logFile string) string {
	return strings.TrimSuffix(logFile, ".log") + ".claim.json"
}

func claimPathFor(e *Env, issue, stamp string) string {
	name := claimFile("issue-" + issue + "-" + stamp + ".log")
	if e.LogDir == "" {
		return name
	}
	return filepath.Join(e.LogDir, name)
}

func loadClaimState(path string) (claimState, bool) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return claimState{}, false
	}
	var st claimState
	if json.Unmarshal(raw, &st) != nil || st.CommentID == "" {
		return claimState{}, false
	}
	return st, true
}

func saveClaimState(path string, st claimState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o644)
}

// captureClaimCommentID stores the comment URL printed at claim time
// into the sidecar, best effort: a URL without a comment ID or a
// failed write leaves nothing behind, and the session renders as a
// never-captured one. The capture must not break the claim itself.
func captureClaimCommentID(e *Env, issue, stamp, out string) {
	m := claimCommentIDRe.FindStringSubmatch(out)
	if m == nil {
		return
	}
	path := claimPathFor(e, issue, stamp)
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	_ = saveClaimState(path, claimState{CommentID: m[1], LastPercent: -1})
}

// spliceClaimProgress replaces the trailing `Live progress:` section
// with seg, or appends the section when the body does not carry one
// yet: the marker is the only thing the updater ever rewrites in the
// claim body.
func spliceClaimProgress(body, seg string) string {
	if i := strings.LastIndex(body, claimProgressMarker); i >= 0 {
		return body[:i+len(claimProgressMarker)] + seg
	}
	return body + "\n\n" + claimProgressMarker + seg
}

func claimCommentBody(e *Env, repo, id string) (string, bool) {
	out, err := GhApp(e, "api", "repos/"+repo+"/issues/comments/"+id,
		"--jq", ".body")
	if err != nil {
		return "", false
	}
	body := strings.TrimSuffix(out, "\n")
	if strings.TrimSpace(body) == "" {
		return "", false
	}
	return body, true
}

func claimCommentPatch(e *Env, repo, id, body string) error {
	_, err := GhApp(e, "api", "repos/"+repo+"/issues/comments/"+id,
		"--method", "PATCH", "-f", "body="+body)
	return err
}

// freezeClaimProgress writes the done flag into the sidecar and, when
// a note is given, the final `Live progress:` line into the claim
// comment — best effort, since the done/block comment that follows is
// the artifact of record and the freeze only retires the live-progress
// section. The flag is persisted before the comment is patched, so a
// respond pass that reads the sidecar after the save sees a retired
// session and the final line stays put; a pass racing the save from
// the other side is not fenced off — the worst it does is one live
// update in the final line's place.
// Already-frozen or never-captured sessions are no-ops.
func freezeClaimProgress(e *Env, repo, path, note string) {
	st, ok := loadClaimState(path)
	if !ok || st.Done {
		return
	}
	st.Done = true
	st.DoneNote = note
	if saveClaimState(path, st) != nil {
		return
	}
	if note != "" {
		if body, ok := claimCommentBody(e, repo, st.CommentID); ok {
			_ = claimCommentPatch(e, repo, st.CommentID, spliceClaimProgress(body, note))
		}
	}
}

func claimProgressChanged(st claimState, est stepEstimate) bool {
	if st.LastPercent < 0 {
		return true
	}
	if est.Step != st.LastStep {
		return true
	}
	d := est.Percent - st.LastPercent
	if d < 0 {
		d = -d
	}
	return d >= claimEditStep
}

func claimEditDue(st claimState, now time.Time) bool {
	if st.LastEditAt == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339, st.LastEditAt)
	if err != nil {
		return true
	}
	return now.Sub(t) >= claimEditGap
}

// updateClaimProgress refreshes every live claim comment from the
// estimate sidecar beside its session log — the respond pass's edit of
// the `Live progress:` section, one comment per captured session, rate
// guarded and silent on anything unresolvable. It returns the pass
// notes to say.
func updateClaimProgress(e *Env, repo string, now time.Time) string {
	if e == nil || e.LogDir == "" {
		return ""
	}
	files, err := filepath.Glob(filepath.Join(e.LogDir, "issue-*.log"))
	if err != nil {
		return ""
	}
	sort.Strings(files)
	var b strings.Builder
	for _, logPath := range files {
		m := claimStateFileRe.FindStringSubmatch(filepath.Base(logPath))
		if m == nil {
			continue
		}
		if out := touchClaimComment(e, repo, m[1], claimFile(logPath), logPath, now); out != "" {
			b.WriteString(out)
		}
	}
	return b.String()
}

func touchClaimComment(e *Env, repo, issue, sidecar, logPath string, now time.Time) string {
	st, ok := loadClaimState(sidecar)
	if !ok || st.Done {
		return ""
	}
	est, at, ok := readEstimate(logPath, now)
	if !ok {
		return ""
	}
	if !claimProgressChanged(st, est) || !claimEditDue(st, now) {
		return ""
	}
	seg := estimateSegment(est)
	if est.Step != "" {
		seg += " · " + est.Step
	}
	if !at.IsZero() {
		seg += " · updated " + estimateAgo(now.Sub(at)) + " ago"
	}
	body, ok := claimCommentBody(e, repo, st.CommentID)
	if !ok {
		return ""
	}
	if err := claimCommentPatch(e, repo, st.CommentID, spliceClaimProgress(body, seg)); err != nil {
		return ""
	}
	st.LastPercent = est.Percent
	st.LastStep = est.Step
	st.LastEditAt = now.UTC().Format(time.RFC3339)
	_ = saveClaimState(sidecar, st)
	return fmt.Sprintf("queue: respond: live progress for #%s — %s\n", issue, seg)
}
