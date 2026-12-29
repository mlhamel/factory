package setup

import "fmt"

// PassUnitPrefix namespaces the transient pass units `factory spawn`
// dispatches (issue #636): each timer tick and `factory run` never
// share a unit — the drainer's per-repo lock makes overlapping passes
// safe, so they run side by side under their own names.
func PassUnitPrefix(slug string) string {
	return fmt.Sprintf("opencode-queue-pass-%s-", slug)
}

// CadencePhrase phrases the cadence half of the running status line:
// the human-readable statement of how often the installed timer fires
// (status #679 reads it back from the unit's OnCalendar).
func CadencePhrase(n int) string {
	if n == 1 {
		return "a pass every 1 minute"
	}
	return fmt.Sprintf("a pass every %d minutes", n)
}
