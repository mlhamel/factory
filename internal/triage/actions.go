package triage

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

const triageWorkName = "triage-digest"

const (
	triageActionCap  = 20
	triageChildCap   = 6
	triageRefusalCap = 10
)

var triageActLabels = map[string]bool{"duplicate": true, "invalid": true, "wontfix": true, "P1": true, "P2": true, "P3": true}

var triageCloseLabels = map[string]bool{"duplicate": true, "invalid": true, "wontfix": true}

func isPriorityLabel(s string) bool {
	switch strings.ToLower(s) {
	case "p1", "p2", "p3":
		return true
	}
	return false
}

type triageChild struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type triageAction struct {
	Action   string        `json:"action"`
	Issue    int           `json:"issue"`
	Label    string        `json:"label,omitempty"`
	Title    string        `json:"title,omitempty"`
	Body     string        `json:"body,omitempty"`
	Children []triageChild `json:"children,omitempty"`
}

type triageRefusal struct {
	Line   int    `json:"line"`
	Detail string `json:"detail"`
}

func triageWorkdir(repoDir string) string {
	return filepath.Join(repoDir, ".opencode", "tmp", triageWorkName)
}

func writeTriageBody(e *queue.Env, name, content string) (string, error) {
	p := filepath.Join(triageWorkdir(e.RepoDir), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func triageTruncate(s, suffix string) string {
	runes := []rune(s)
	if len(runes) <= triageBodyCap {
		return s
	}
	return string(runes[:triageBodyCap-len([]rune(suffix))]) + suffix
}

func parseTriageActions(s string, pile map[int][]string) ([]triageAction, []triageRefusal) {
	var ok []triageAction
	var refused []triageRefusal
	priority := map[int]string{}
	for i, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		at := 1 + i
		var a triageAction
		err := json.Unmarshal([]byte(line), &a)
		if err == nil {
			err = validateTriageAction(a, pile)
		}
		if err == nil && a.Action == "label" && isPriorityLabel(a.Label) {
			if p, seen := priority[a.Issue]; seen {
				err = fmt.Errorf("#%d already has priority %s — one priority label per issue", a.Issue, p)
			}
		}
		if err != nil {
			refused = append(refused, triageRefusal{Line: at, Detail: err.Error()})
			continue
		}
		if len(ok) >= triageActionCap {
			refused = append(refused, triageRefusal{Line: at,
				Detail: fmt.Sprintf("over the %d-action cap per run", triageActionCap)})
			continue
		}
		if a.Action == "label" && isPriorityLabel(a.Label) {
			priority[a.Issue] = a.Label
		}
		ok = append(ok, a)
	}
	return ok, refused
}

func validateTriageAction(a triageAction, pile map[int][]string) error {
	if a.Issue == 0 {
		return fmt.Errorf("action needs an issue number")
	}
	if _, ok := pile[a.Issue]; !ok {
		return fmt.Errorf("#%d is not on the triage pile", a.Issue)
	}
	switch a.Action {
	case "label":
		if !triageActLabels[a.Label] {
			return fmt.Errorf("label %q is not allowed — only duplicate, invalid, wontfix or a priority P1/P2/P3", a.Label)
		}
	case "comment":
		if strings.TrimSpace(a.Body) == "" {
			return fmt.Errorf("comment needs a body")
		}
	case "edit":
		if strings.TrimSpace(a.Title) == "" && strings.TrimSpace(a.Body) == "" {
			return fmt.Errorf("edit needs a title or a body")
		}
	case "split":
		if len(a.Children) == 0 || len(a.Children) > triageChildCap {
			return fmt.Errorf("split needs 1 to %d children, got %d", triageChildCap, len(a.Children))
		}
		for _, c := range a.Children {
			if strings.TrimSpace(c.Title) == "" {
				return fmt.Errorf("split children need a title")
			}
		}
	case "close":
		if !triageCloseLabels[a.Label] {
			return fmt.Errorf("a close runs as duplicate, invalid or wontfix only, got %q", a.Label)
		}
		if strings.TrimSpace(a.Body) == "" {
			return fmt.Errorf("a close needs a one-line explanation")
		}
	default:
		return fmt.Errorf("unknown action %q", a.Action)
	}
	return nil
}

func triageEditParts(a triageAction) string {
	parts := make([]string, 0, 2)
	if a.Title != "" {
		parts = append(parts, "title")
	}
	if a.Body != "" {
		parts = append(parts, "body")
	}
	return strings.Join(parts, " + ")
}

func proposeTriageAction(a triageAction) string {
	switch a.Action {
	case "label":
		return fmt.Sprintf("#%d — add label `%s`", a.Issue, a.Label)
	case "comment":
		return fmt.Sprintf("#%d — comment on the issue", a.Issue)
	case "edit":
		return fmt.Sprintf("#%d — edit (%s)", a.Issue, triageEditParts(a))
	case "split":
		return fmt.Sprintf("#%d — split into %d sub-issues", a.Issue, len(a.Children))
	case "close":
		return fmt.Sprintf("#%d — close as `%s` (not planned)", a.Issue, a.Label)
	}
	return a.Action
}

func applyTriageActions(e *queue.Env, repo string, actions []triageAction, pile map[int][]string) ([]string, error) {
	applied := make([]string, 0, len(actions))
	for _, a := range actions {
		line, err := applyTriageAction(e, repo, a, pile)
		if err != nil {
			return applied, err
		}
		applied = append(applied, line)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, theme.Done(e.HUD, "triage: applied "+line)+"\n")
		}
	}
	return applied, nil
}

func applyTriageAction(e *queue.Env, repo string, a triageAction, pile map[int][]string) (string, error) {
	n := strconv.Itoa(a.Issue)
	switch a.Action {
	case "label":
		appliedLine := fmt.Sprintf("#%d — labeled `%s`", a.Issue, a.Label)
		var removes []string
		if isPriorityLabel(a.Label) {
			cleared := []string{fmt.Sprintf("`%s` cleared", e.Labels.Triage)}
			removes = append(removes, e.Labels.Triage)
			for _, l := range pile[a.Issue] {
				if l != a.Label && isPriorityLabel(l) {
					removes = append(removes, l)
					cleared = append(cleared, fmt.Sprintf("`%s` cleared", l))
				}
			}
			appliedLine = fmt.Sprintf("#%d — labeled `%s`, %s", a.Issue, a.Label, strings.Join(cleared, ", "))
		}
		if err := queue.RelabelIssue(e, repo, n, a.Label, removes...); err != nil {
			return "", err
		}
		return appliedLine, nil
	case "comment":
		p, err := writeTriageBody(e, fmt.Sprintf("comment-%d.md", a.Issue), a.Body)
		if err != nil {
			return "", err
		}
		if _, err := queue.GhApp(e, "issue", "comment", n, "--repo", repo, "--body-file", p); err != nil {
			return "", err
		}
		return fmt.Sprintf("#%d — commented", a.Issue), nil
	case "edit":
		args := []string{"issue", "edit", n, "--repo", repo}
		if a.Title != "" {
			args = append(args, "--title", a.Title)
		}
		if a.Body != "" {
			p, err := writeTriageBody(e, fmt.Sprintf("edit-%d.md", a.Issue), a.Body)
			if err != nil {
				return "", err
			}
			args = append(args, "--body-file", p)
		}
		if _, err := queue.GhApp(e, args...); err != nil {
			return "", err
		}
		return fmt.Sprintf("#%d — edited (%s)", a.Issue, triageEditParts(a)), nil
	case "split":
		return applyTriageSplit(e, repo, a)
	case "close":
		if _, err := queue.GhApp(e, "issue", "edit", n, "--repo", repo, "--add-label", a.Label); err != nil {
			return "", err
		}
		p, err := writeTriageBody(e, fmt.Sprintf("close-%d.md", a.Issue), a.Body)
		if err != nil {
			return "", err
		}
		if _, err := queue.GhApp(e, "issue", "comment", n, "--repo", repo, "--body-file", p); err != nil {
			return "", err
		}
		if _, err := queue.GhApp(e, "issue", "close", n, "--repo", repo, "--reason", "not planned"); err != nil {
			return "", err
		}
		return fmt.Sprintf("#%d — closed as `%s` (not planned)", a.Issue, a.Label), nil
	}
	return "", queue.Dief("unknown action %q", a.Action)
}

func applyTriageSplit(e *queue.Env, repo string, a triageAction) (string, error) {
	kids := make([]string, 0, len(a.Children))
	for i, c := range a.Children {
		body := fmt.Sprintf("Sub-issue of #%d — split during weekly triage.", a.Issue)
		if c.Body != "" {
			body += "\n\n" + c.Body
		}
		p, err := writeTriageBody(e, fmt.Sprintf("split-%d-%d.md", a.Issue, i), body)
		if err != nil {
			return "", err
		}
		out, err := queue.GhApp(e, "issue", "create", "--repo", repo, "--title", c.Title, "--body-file", p)
		if err != nil {
			return "", err
		}
		num := triageNumberFromURL(out)
		if num <= 0 {
			return "", queue.Dief("cannot read the new sub-issue number from %q", out)
		}
		id, err := queue.GhApp(e, "api", "repos/"+repo+"/issues/"+strconv.Itoa(num), "--jq", ".id")
		if err != nil {
			return "", err
		}
		if _, err := queue.GhApp(e, "api", fmt.Sprintf("repos/%s/issues/%d/sub_issues", repo, a.Issue),
			"-F", "sub_issue_id="+strings.TrimSpace(id)); err != nil {
			return "", err
		}
		kids = append(kids, "#"+strconv.Itoa(num))
	}
	comment := fmt.Sprintf("Split into %s as sub-issues during weekly triage (proposed by the digest).", strings.Join(kids, ", "))
	p, err := writeTriageBody(e, fmt.Sprintf("split-%d-parent.md", a.Issue), comment)
	if err != nil {
		return "", err
	}
	if _, err := queue.GhApp(e, "issue", "comment", strconv.Itoa(a.Issue), "--repo", repo, "--body-file", p); err != nil {
		return "", err
	}
	return fmt.Sprintf("#%d — split into %s", a.Issue, strings.Join(kids, ", ")), nil
}

func triageNumberFromURL(out string) int {
	url := strings.TrimSpace(out)
	if i := strings.IndexAny(url, "?#"); i >= 0 {
		url = url[:i]
	}
	n, err := strconv.Atoi(url[strings.LastIndex(url, "/")+1:])
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func triageDigestComment(digest string, burn string, act bool, actions []triageAction, applied []string,
	refused []triageRefusal, execErr error) string {
	var b strings.Builder
	b.WriteString(triageTruncate(strings.TrimSpace(digest), " …[capped]"))
	b.WriteString("\n\n---\n\n")
	if burn != "" {
		b.WriteString(burn)
		b.WriteString("\n---\n\n")
	}
	b.WriteString(triageActionsSection(act, actions, applied, refused, execErr, triageRefusalCap))
	return b.String()
}

func triageRunSummary(digest string, burn string, act bool, actions []triageAction, applied []string,
	refused []triageRefusal, execErr error) string {
	var b strings.Builder
	if act {
		fmt.Fprintf(&b, "## Triage digest — %d action(s) applied\n\n", len(applied))
	} else {
		fmt.Fprintf(&b, "## Triage digest — dry run, %d action(s) proposed\n\n", len(actions))
	}
	if burn != "" {
		b.WriteString(burn)
		b.WriteString("\n---\n\n")
	}
	b.WriteString(triageActionsSection(act, actions, applied, refused, execErr, len(refused)))
	b.WriteString("\n---\n\n")
	b.WriteString(strings.TrimSpace(digest))
	return b.String()
}

func triageActionsSection(act bool, actions []triageAction, applied []string,
	refused []triageRefusal, execErr error, refusalCap int) string {
	var b strings.Builder
	if act {
		b.WriteString("## Actions applied\n")
		if len(applied) == 0 && execErr == nil {
			b.WriteString("No obvious moves this week — the decisions below stay manual.\n")
		}
		for _, l := range applied {
			fmt.Fprintf(&b, "- %s\n", l)
		}
		if execErr != nil {
			fmt.Fprintf(&b, "- stopped after: %s\n", execErr.Error())
		}
	} else {
		b.WriteString("## Proposed (dry run)\n")
		if len(actions) == 0 {
			b.WriteString("No obvious moves proposed — the decisions below stay manual.\n")
		}
		for _, a := range actions {
			fmt.Fprintf(&b, "- %s\n", proposeTriageAction(a))
		}
	}
	if len(refused) > 0 {
		b.WriteString("\n## Refused (not executed)\n")
		for i, r := range refused {
			if i == refusalCap {
				fmt.Fprintf(&b, "- … and %d more refused line(s) — see the run summary\n", len(refused)-i)
				break
			}
			fmt.Fprintf(&b, "- line %d: %s\n", r.Line, r.Detail)
		}
	}
	return b.String()
}

func triageWriteStepSummary(e *queue.Env, say func(string), markdown string) {
	p := os.Getenv("GITHUB_STEP_SUMMARY")
	if p == "" || markdown == "" {
		return
	}
	if info, err := os.Stat(p); err == nil && info.Size() > 0 {
		markdown = "\n" + markdown
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("triage: cannot write GITHUB_STEP_SUMMARY — %v", err)) + "\n")
		return
	}
	defer f.Close()
	if _, err := f.WriteString(markdown); err != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("triage: cannot write GITHUB_STEP_SUMMARY — %v", err)) + "\n")
	}
}
