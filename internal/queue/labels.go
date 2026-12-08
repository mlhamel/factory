package queue

import (
	"encoding/json"
	"strings"
)

// RelabelIssue performs a combined relabel in one transaction: it reads
// the issue's current labels and emits --remove-label flags only for
// labels the issue actually carries. Real gh aborts the whole `issue
// edit` when a --remove-label names a missing label, so a blind combined
// edit silently loses its --add-label whenever any removal target is
// absent (#325). Removals precede the add; when nothing remains to
// emit, no edit runs at all. When the current labels cannot be read,
// the removals are skipped rather than fired blind and the add — the
// invariant-bearing part — still lands.

func RelabelIssue(e *Env, repo, n, add string, removes ...string) error {
	present, ok := issueLabels(e, repo, n)
	base := []string{"issue", "edit", n, "--repo", repo}
	args := append([]string(nil), base...)
	if ok {
		for _, r := range removes {
			if r != "" && r != add && present[r] {
				args = append(args, "--remove-label", r)
			}
		}
	}
	if add != "" {
		args = append(args, "--add-label", add)
	}
	if len(args) == len(base) {
		return nil
	}
	_, err := GhApp(e, args...)
	return err
}

// issueLabels returns the names of the labels the issue carries. The
// bool reports whether they could be read at all.

func issueLabels(e *Env, repo, n string) (map[string]bool, bool) {
	out, err := GhApp(e, "issue", "view", n, "--repo", repo,
		"--json", "labels", "--jq", "[.labels[].name]")
	if err != nil {
		return nil, false
	}
	var names []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &names); err != nil {
		return nil, false
	}
	present := make(map[string]bool, len(names))
	for _, name := range names {
		present[name] = true
	}
	return present, true
}
