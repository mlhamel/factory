package telemetry

import (
	"regexp"
	"time"
)

// Seam to the queue's plumbing: the package never imports it. The
// queue wires these in its init (telemetrywiring.go); a nil seam
// reached at runtime is a wiring bug, not a degrade path. Log-name
// helpers are no seams — config.LogStamp / config.NewestLogInDir /
// config.PickNewestLog come straight from internal/queue/config
// (#1183 carved them there), and the token extractor needs no seam
// either: ExtractSessionUsage moved here wholesale (usage.go).
var (
	// GhFatal runs one gh CLI call through the queue's fatal-on-error
	// helper (the unproductive park comment needs it).
	GhFatal func(e *Env, args ...string) (string, error)

	// StatusNow reads the queue's clock through the statusNow var:
	// the closure the queue installs dereferences the package var at
	// call time, so queue tests reassigning statusNow stay visible
	// to the moved code. Telemetry tests assign the seam directly.
	StatusNow func() time.Time

	// StampZone is where session log stamps live, read through the
	// queue's stampZone var the same way StatusNow reads statusNow.
	StampZone func() *time.Location

	// StampPattern matches a well-formed session-log stamp. The
	// queue's stampPattern is a never-reassigned package var, so a
	// snapshot wired at init keeps parity; no queue test stubs it.
	StampPattern *regexp.Regexp

	// LiveDur renders a live-view duration the way the HUD spells it
	// (45s, 18m, 1h24m): the queue's liveDur stays the owner of the
	// spelling, the stats live frame borrows it.
	LiveDur func(d time.Duration) string
)

var (
	// SlotCheckpoint reads a slot's git checkpoint state (branch, pushed
	// tip, unpushed count) through the queue's git funnel: SlotCheckpoint
	// stays queue-side, the moved autopsy and usage renderers borrow it.
	SlotCheckpoint func(e *Env, dir string) (CheckpointInfo, bool)

	// CommentPosted reports whether an issue already carries a marker
	// comment — the queue's gh-backed CommentPosted.
	CommentPosted func(e *Env, repo, n, want string) bool

	// BreakerOpen reports the queue's repeated-failure breaker state
	// (the breaker.go funnel stays queue-side with its own tests).
	BreakerOpen func(e *Env) bool

	// ReconSubIssues lists an issue's sub-issues through the queue's
	// gh-backed recon reader.
	ReconSubIssues func(e *Env, repo string, number int) ([]ReconSubIssue, error)

	// RelabelIssue relabels an issue through the queue's gh call helper.
	RelabelIssue func(e *Env, repo, n, add string, removes ...string) error

	// ArgError builds the queue's usage-error for a bad flag value.
	ArgError func(cmd, msg string) error
)
