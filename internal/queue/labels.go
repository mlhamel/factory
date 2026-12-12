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
//
// PO decision for the read-failure path (#405): keep the drop-and-add
// degradation at every call site — no retry, no abort, no needs-human
// fallback — because the add is invariant-bearing at every site
// (claimed / human / running / reviewable / resumed / prioritized) and
// a labels-read blip must never cost it. No retry: the edit rides the
// same transport as the read, so a persistent failure fails the edit
// too and surfaces through the caller's skip/warn handling — retrying
// the read would only add latency to every drain. No needs-human
// fallback: it diverts healthy tickets (claim, resume, triage) and the
// fallback write rides the same failing transport. Degraded states
// converge in a normal pass: the drain picks open agent-ready issues
// by label presence (firstReadyIssue), so re-claim, re-triage, restore
// or reap re-processes — and cleans — the stale remnant; on
// human-owned issues the stale removal is cosmetic.
//
// Site map: claim (run.go, ready→working), block (run.go,
// working + ready→needs-human — the ready strip keeps firstReadyIssue
// from re-picking a parked issue every pass, #721), review blocked
// (review.go, done→needs-human),
// launch + restore + exhausted (relabelLaunchIssue, review.go:
// done→working, working→done, working→needs-human), resume (resume.go,
// needs-human→ready), reap (clean.go, working→needs-human), triage
// priority (triage actions.go: priority add, needs-triage + other
// priority removals). #402 counted eight call sites; rebase.go's direct
// call has since folded into the relabelLaunchIssue family, leaving
// seven direct invocations — the count drift is consolidation, not a
// lost site.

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
