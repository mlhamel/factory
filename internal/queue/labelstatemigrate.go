package queue

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The last bytes factory setup ever seeded for the per-repo label-state
// pair (#909): the templates were deleted when #908 stopped seeding, so
// these go:embed'ed goldens exist only to identify stale copies in
// repos seeded by earlier runs — byte-identical is factory-managed,
// anything else on the path is human-owned. They are captured from
// e51b939^ (the merge that removed the templates, with #899's
// agent-blocked already in the script's STATE_LABELS) and live under
// testdata/ next to the tests that pin them: go:embed matches
// testdata/, so the migration and the tests read one source of truth.
var (
	//go:embed testdata/label-state-migration/enforce-label-state.golden
	enforceLabelStateGolden []byte
	//go:embed testdata/label-state-migration/label-state.yml.golden
	labelStateYmlGolden []byte
)

// labelStateMigrationTargets pairs each once-seeded checkout path with
// the last shipped bytes of that artifact.
var labelStateMigrationTargets = []struct {
	rel    string
	golden []byte
}{
	{filepath.Join("opencode", "bin", "enforce-label-state"), enforceLabelStateGolden},
	{filepath.Join(".github", "workflows", "label-state.yml"), labelStateYmlGolden},
}

// labelStateMigrationStage scans the target checkout for the per-repo
// label-state pair earlier `factory setup` runs seeded (#909): a
// byte-identical copy is factory-managed and stale (the drainer pass
// reconciles label state since #907), a differing or unreadable one is
// not. A write pass removes the factory-managed copies itself and each
// finding is one detail line — the removed path plus what to commit
// ("safe to commit: removal"); modified copies are never deleted or
// overwritten, only named by exact path with the instruction to review
// and remove by hand. A checkout without the pair (or one whose stale
// copies a previous pass already removed) produces no lines at all —
// the stage is idempotent. With check the file bytes are never touched:
// the would-remove lines report what a full pass would delete.
func labelStateMigrationStage(root string, check bool) ([]string, []setupStep, error) {
	var lines []string
	var removed, modified []string
	for _, target := range labelStateMigrationTargets {
		path := filepath.Join(root, target.rel)
		body, err := os.ReadFile(path)
		switch {
		case os.IsNotExist(err):
			continue
		case err != nil:
			// Unclassifiable: only a file whose bytes provably match
			// the goldens may be removed, so anything else on the path
			// stays and goes to the human.
			lines = append(lines, fmt.Sprintf("label-state migration: unreadable %s — not factory-managed; review and remove by hand", target.rel))
			modified = append(modified, target.rel)
		case string(body) == string(target.golden):
			if check {
				lines = append(lines, fmt.Sprintf("label-state migration: would remove %s — safe to commit: removal (--check)", target.rel))
				removed = append(removed, target.rel)
				continue
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return nil, nil, err
			}
			removed = append(removed, target.rel)
			lines = append(lines, fmt.Sprintf("label-state migration: removed %s — safe to commit: removal", target.rel))
		default:
			lines = append(lines, fmt.Sprintf("label-state migration: locally modified %s — not factory-managed; review and remove by hand", target.rel))
			modified = append(modified, target.rel)
		}
	}
	return lines, labelStateMigrationSteps(removed, modified, check), nil
}

// labelStateMigrationSteps derives the consolidated-report row (#746)
// from the scan findings: a modified copy is manual work in either
// mode (action), a would-remove in --check points at the pass that
// removes it, a write pass's removals are its own settled work
// (removed), and a clean checkout contributes no row. When both
// findings appear in one --check pass the modified row wins and the
// would-removal hint stays on the detail lines — the detail lines name
// every finding; the row only summarizes the open work.
func labelStateMigrationSteps(removed, modified []string, check bool) []setupStep {
	const name = "label-state migration"
	switch {
	case len(modified) > 0:
		return []setupStep{{name, setupActionRequired, "review and remove by hand: " + strings.Join(modified, ", ")}}
	case len(removed) > 0 && check:
		return []setupStep{{name, setupActionRequired, "run: factory setup (removes the factory-managed copies)"}}
	case len(removed) > 0:
		return []setupStep{{name, setupRemoved, ""}}
	default:
		return nil
	}
}
