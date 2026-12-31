package config

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

// notInstalledLine stays here: the config-side verbose test renders it
// directly, and config cannot reach queue's copy (queue imports config).
const notInstalledLine = "queue: not installed — re-run: factory install"

type Labels struct {
	Ready      string
	Working    string
	Done       string
	NeedsHuman string
	Triage     string
	Blocked    string
}

func (l Labels) ok() bool {
	return l.Ready != "" && l.Working != "" && l.Done != "" && l.NeedsHuman != "" && l.Blocked != ""
}

type Env struct {
	Repo                string
	RepoDir             string
	Slug                string
	Root                string
	LogDir              string
	TokenBin            string
	UnitDir             string
	LockFile            string
	WorktreeDir         string
	MaxParallel         string
	TimerInterval       string
	Pgrep               string
	StaleMinutes        string
	StatsQuietMinutes   string
	TimeoutSeconds      string
	WatchSeconds        string
	ConflictMaxAttempts string
	CIMaxAttempts       string
	StallSeconds        string
	StallMaxAttempts    string
	ConsultMax          string
	StallRecover        string
	StallProbe          string
	CheckpointGrace     string
	Sandbox             string
	EgressAllowHosts    string
	DockerImage         string
	Signals             string
	Model               string
	Provider            string
	// #1239: the opt-in advisor provider/model. Both default to the
	// zero string — the advisor stays disabled while unset, and the
	// credential, never stored on Env, is resolved only to validate.
	Advisor      string
	AdvisorModel string
	// #1241: the per-issue consult budget. The count defaults to six
	// consults per issue (0 = an explicit zero budget), the cost cap
	// is unset by default — no ceiling — and the contradiction
	// threshold defaults to two (0 = the escalation stop rule off).
	AdvisorBudgetCount string
	AdvisorBudgetCost  string
	AdvisorStrikes     string
	// #1241: the per-episode strong-model redemption cap — how many
	// times one unproductive episode is allowed to arm the escalation
	// (default 1; 0 = the stop rule never arms and the tallied claim
	// parks; malformed or negative falls back to 1).
	AdvisorRedemptions    string
	BotUser               string
	ReviewStateFile       string
	CIStateFile           string
	ConflictsStateFile    string
	LintStateFile         string
	UnproductiveStateFile string
	BreakerStateFile      string
	LimiterStateFile      string
	CostFile              string
	DrainFile             string
	DefaultBranch         string
	Labels                Labels
	// Per-repo queue config (factory.toml at the checkout root,
	// #521): ConfigPath names the probed file, ConfigPresent whether
	// it exists, ConfigErr its parse error — checked at dispatch so
	// a typo'd key can never silently fall back to its default — and
	// ConfigSources the per-knob source (default/file/env) that
	// `queue config` renders.
	ConfigPath    string
	ConfigPresent bool
	ConfigErr     error
	ConfigSources map[string]string
	Progress      io.Writer
	// HUD carries the steampunk palette for the stdout-bound status
	// surface: the zero palette writes plain bytes, so tests, JSON
	// output and piped runs stay byte-identical. The CLI decides it
	// once, per process, from theme.For on the final sink.
	HUD theme.Palette
	// WavePhase is the watch tick driving the animated waveRule: each
	// watch render advances it by one, shifting the wave's colors through
	// the rule. One-shot runs leave it zero — today's static sweep.
	WavePhase int
	Verbose   bool
	// TraceOut receives the live -v trace (steps, gh calls, disk
	// reads); nil disables it.
	TraceOut io.Writer
	trace    *vtrace

	branchOnce  sync.Once
	branchValue string

	// logIdx is the one-shot LogDir index behind newestLogInDir; built
	// once per Env on first use (List pre-builds it before its row
	// pool starts). logIdxOnce guards the pointer itself so concurrent
	// newestLogInDir callers can't race the lazy init.
	logIdxOnce sync.Once
	logIdx     *logIndex

	// ghToken is the Env's cached GitHub App installation token:
	// minted once through the token helper — re-minted past
	// GhTokenTTL or when gh rejects the cached token — instead of on
	// every gh call (#881). ghTokenMu guards both fields; a failed
	// mint is never cached.
	ghTokenMu sync.Mutex
	ghToken   string
	ghTokenAt time.Time
}

// VerboseTargets returns the one-line verbose detail for setup: the
// resolved paths Setup is about to write to.
func (e *Env) VerboseTargets() string {
	return fmt.Sprintf("queue: setup detail: root %s · logs %s · worktrees %s · units %s · token helper %s\n",
		e.Root, e.LogDir, e.WorktreeDir, e.UnitDir, e.TokenBin)
}

func (e *Env) GetTimeoutSeconds() string {
	if e.TimeoutSeconds == "" {
		return "3600"
	}
	return e.TimeoutSeconds
}

// timerIntervalMinutes is the effective drain-pass cadence in minutes:
// the QUEUE_TIMER_INTERVAL override or the file value folded in by
// applyRepoConfig when both are whole legal minutes, else the built-in
// 5. Garbage on the env side follows the max_parallel precedent — fall
// back to the default, never die: the file validator is the fail-fast
// half of the contract.
func (e *Env) GetTimerIntervalMinutes() int {
	if n, err := strconv.Atoi(strings.TrimSpace(e.TimerInterval)); err == nil && validTimerInterval(n) {
		return n
	}
	return timerIntervalDefault
}

// watchSeconds is the sleep between respond ticks (seconds): the
// QUEUE_WATCH_SECONDS override (the legacy REVIEW_WATCH_SECONDS
// name still works), else 60. Kept at 10 or more so a hot loop can
// never hammer GitHub.
func (e *Env) GetWatchSeconds() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.WatchSeconds))
	if err != nil || n < 10 {
		return 60
	}
	return n
}

// conflictMaxAttempts is how many conflict sessions one head sha may
// get before the signal gives up (the QUEUE_CONFLICT_MAX_ATTEMPTS
// override, else 3): every attempt that finishes without merging is
// relaunchable by the next tick until the count reaches this number —
// then the head is pinned exhausted and flagged needs-human.
func (e *Env) GetConflictMaxAttempts() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.ConflictMaxAttempts))
	if err != nil || n < 1 {
		return 3
	}
	return n
}

// ciMaxAttempts is how many CI-fix sessions one head sha may get
// before the signal gives up (the QUEUE_CI_MAX_ATTEMPTS override, else
// 2): the first launch and, when a settled attempt leaves the checks
// red or a session dies without settling, the relaunched retries —
// like conflictMaxAttempts, once the count reaches this number the
// head is pinned exhausted and flagged needs-human (#1017).
func (e *Env) GetCiMaxAttempts() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.CIMaxAttempts))
	if err != nil || n < 1 {
		return 2
	}
	return n
}

// stallSeconds is how long a session log may show no meaningful
// activity before the stall watcher kills the session (the
// QUEUE_STALL_SECONDS override, else the stall.go default of 900s).
// A non-second, or under a second, value falls back to the default —
// a typo never disables the detector (#760).
func (e *Env) GetStallSeconds() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.StallSeconds))
	if err != nil || n < 1 {
		return StallSecondsDefault
	}
	return n
}

// statsQuietSeconds is how long a session log may show no write before
// `factory stats` stops counting the session as running (the
// QUEUE_STATS_QUIET_MINUTES override, else the 15-minute stall default
// — the drain's stall watcher kills a log quiet that long, so stats
// may call the session dead too, #992). A non-minute, or under a
// minute, value falls back to the default — a typo never hides live
// sessions, the same contract stallSeconds holds.
func (e *Env) GetStatsQuietSeconds() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.StatsQuietMinutes))
	if err != nil || n < 1 {
		return StallSecondsDefault
	}
	if n > math.MaxInt64/60 {
		n = math.MaxInt64 / 60
	}
	return n * 60
}

// stallMaxAttempts is how many stalled sessions one issue may burn
// through before the drain gives up and blocks it needs-human (the
// QUEUE_STALL_MAX_ATTEMPTS override, else 3). Every non-stall run
// returns the issue's grace — the count is a per-limp-mode retry
// budget, not a lifetime tally (#760).
func (e *Env) GetStallMaxAttempts() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.StallMaxAttempts))
	if err != nil || n < 1 {
		return 3
	}
	return n
}

// GetConsultMax is the #1240 per-phase advisor-consult budget: how
// many consults one (issue, stamp, trigger) triple may spend. The
// default is one consult per phase; a malformed or negative setting
// falls back to it. Exactly 0 disables the consult machinery without
// touching the advisor provider configuration — the explicit off.
func (e *Env) GetConsultMax() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.ConsultMax))
	if err != nil || n < 0 {
		return 1
	}
	return n
}

// GetAdvisorBudgetCount is the #1241 per-issue consult ceiling: how
// many advisor consults one issue may spend across every session,
// stamp and phase. The default is six; a malformed or negative
// setting falls back to it. Exactly 0 is the explicit zero budget —
// every consult attempt is denied and recorded. Like the rest of the
// budget, it is read but never enforced while the advisor is unset.
func (e *Env) GetAdvisorBudgetCount() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.AdvisorBudgetCount))
	if err != nil || n < 0 {
		return 6
	}
	return n
}

// GetAdvisorBudgetCost is the #1241 per-issue consult spend ceiling
// in USD, estimated from the consult records over the #1176 pricing
// table. Zero — the unset default, and the fallback for a malformed
// or negative value — arms no ceiling.
func (e *Env) GetAdvisorBudgetCost() float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(e.AdvisorBudgetCost), 64)
	if err != nil || f < 0 {
		return 0
	}
	return f
}

// GetAdvisorStrikes is the #1241 contradiction threshold: how many
// applied unproductive-requeue consults an issue may accumulate
// before the stop rule escalates its next tallied claim to the
// strong model. The default is two; a malformed or negative setting
// falls back to it. Exactly 0 leaves the escalation rule off — the
// budget caps still apply, but the tallied claim parks as before.
func (e *Env) GetAdvisorStrikes() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.AdvisorStrikes))
	if err != nil || n < 0 {
		return 2
	}
	return n
}

// GetAdvisorRedemptions is the #1241 per-episode strong-model
// redemption cap: how many times one unproductive episode may arm the
// escalation and hand its tallied claim the strong-model pass instead
// of the park. The default is one redemption; a malformed or negative
// setting falls back to it. Exactly 0 is the explicit off — the stop
// rule never arms and the tallied claim parks as before. Like the
// rest of the budget, inert while the advisor is unset.
func (e *Env) GetAdvisorRedemptions() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.AdvisorRedemptions))
	if err != nil || n < 0 {
		return 1
	}
	return n
}

// EnvOff reads a raw string field as a boolean switch: the explicit
// off spellings turn a default-on feature off, everything else — a
// typo included — leaves it on. The stall switches hold the same
// fail-safe direction the numeric stall knobs do (#760): an operator
// mistake quiets nothing.
func EnvOff(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "false", "off", "no", "disabled":
		return true
	}
	return false
}

// stallRecover reports whether a stalled native session may attempt
// one in-session recovery turn before the requeue ladder starts
// burning stall attempts (the QUEUE_STALL_RECOVER switch, default on).
func (e *Env) GetStallRecover() bool {
	return !EnvOff(e.StallRecover)
}

// stallProbe reports whether a stalled session dials the provider's
// public egress host to confirm the transport before naming the
// silence (the QUEUE_STALL_PROBE switch, default on).
func (e *Env) GetStallProbe() bool {
	return !EnvOff(e.StallProbe)
}

// checkpointGrace is how old a missing checkpoint may get before a
// claimed session is reported visibly unhealthy (the
// QUEUE_CHECKPOINT_GRACE override, in minutes, else 15 — the first
// checkpoint the prompt contract asks for at 10–15 minutes, with the
// grace a little over that so one slow start never flags). Every
// resolved checkpoint resets the clock: the flag only ever speaks
// about the gap since the last push or, when nothing was pushed yet,
// since the claim.
func (e *Env) GetCheckpointGrace() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.CheckpointGrace))
	if err != nil || n < 1 {
		return 15
	}
	return n
}

// signals parses the QUEUE_SIGNALS csv into the order respond
// asks them in one tick (the tick order: conflicts, then ci, then
// reviews, then flip). Unset or empty is the default set — flip is
// opt-in — and an unknown token is a hard error so a typo never
// silently disables a signal.
func (e *Env) GetSignals() ([]string, error) {
	raw := strings.TrimSpace(e.Signals)
	if raw == "" {
		return []string{"conflicts", "ci", "reviews"}, nil
	}
	var out []string
	seen := map[string]bool{}
	for _, tok := range strings.Split(raw, ",") {
		tok = strings.TrimSpace(strings.ToLower(tok))
		if tok == "" || seen[tok] {
			continue
		}
		switch tok {
		case "conflicts", "ci", "reviews", "flip":
			seen[tok] = true
			out = append(out, tok)
		default:
			return nil, DieError{Msg: fmt.Sprintf("unknown signal %q — QUEUE_SIGNALS takes a csv of conflicts, ci, reviews, flip", tok)}
		}
	}
	if len(out) == 0 {
		return []string{"conflicts", "ci", "reviews"}, nil
	}
	return out, nil
}

func (e *Env) GetEffectiveMaxParallel() int {
	n, err := strconv.Atoi(strings.TrimSpace(e.MaxParallel))
	if err != nil || n <= 0 {
		return 2
	}
	return n
}

func (e *Env) SlotLockPath(i int) string {
	return filepath.Join(filepath.Dir(e.LockFile), fmt.Sprintf("queue-slot-%d.lock", i))
}

// EffectiveDefaultBranch resolves the branch that per-repo maintenance
// work branches from: the QUEUE_DEFAULT_BRANCH override, then a
// probe of the origin heads (master, then main). Resolved once per pass.
func (e *Env) EffectiveDefaultBranch() string {
	if e.DefaultBranch != "" {
		return e.DefaultBranch
	}
	e.branchOnce.Do(func() {
		if e.RepoDir == "" {
			e.branchValue = "master"
			return
		}
		for _, branch := range []string{"master", "main"} {
			if out := Query("git", "-C", e.RepoDir, "ls-remote", "--heads", "origin", branch); strings.TrimSpace(out) != "" {
				e.branchValue = branch
				break
			}
		}
		if e.branchValue == "" {
			e.branchValue = "master"
		}
	})
	return e.branchValue
}

var DefaultLabels = Labels{
	Ready:      "agent-ready",
	Working:    "agent-working",
	Done:       "agent-done",
	NeedsHuman: "needs-human",
	Triage:     "needs-triage",
	Blocked:    "agent-blocked",
}

func LabelsFromEnv() Labels {
	labels := Labels{
		Ready:      os.Getenv("QUEUE_LABEL_READY"),
		Working:    os.Getenv("QUEUE_LABEL_WORKING"),
		Done:       os.Getenv("QUEUE_LABEL_DONE"),
		NeedsHuman: os.Getenv("QUEUE_LABEL_NEEDS_HUMAN"),
		Triage:     os.Getenv("QUEUE_LABEL_TRIAGE"),
		Blocked:    os.Getenv("QUEUE_LABEL_BLOCKED"),
	}
	if !labels.ok() {
		return DefaultLabels
	}
	if labels.Triage == "" {
		labels.Triage = DefaultLabels.Triage
	}
	return labels
}

// ContextLine names the checkout this Env operates on: "queue: repo
// <owner/repo> · dir <path>". Every dispatched queue command prints it
// first so every output says which repo and which directory it is
// about. The repo comes from QUEUE_REPO, else the checkout's origin
// remote (probed only when the dir is set — tests and bare Envs stay
// deterministic); unresolvable prints "(unresolved)". A relative dir
// prints absolutized.
func (e *Env) ContextLine() string {
	repo := e.Repo
	if repo == "" && e.RepoDir != "" {
		if r, ok := RepoSlug(e); ok {
			repo = r
		}
	}
	if repo == "" {
		repo = "(unresolved)"
	}
	p := e.HUD
	return fmt.Sprintf("queue: repo %s%s%s · dir %s%s%s",
		p.Or, repo, p.Reset, p.Fer, e.displayDir(), p.Reset)
}

func (e *Env) displayDir() string {
	if e.RepoDir == "" {
		return "."
	}
	if !filepath.IsAbs(e.RepoDir) {
		if abs, err := filepath.Abs(e.RepoDir); err == nil {
			return abs
		}
	}
	return e.RepoDir
}

var slugSanitize = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// StateSlug maps a GitHub repo (owner/repo) to the per-repo state
// directory suffix: owner/repo becomes owner--repo.
func StateSlug(repo string) string {
	slug := strings.ReplaceAll(repo, "/", "--")
	slug = slugSanitize.ReplaceAllString(slug, "-")
	if strings.Trim(slug, "-.") == "" {
		return "default"
	}
	return slug
}

func newStateRoot(repo, repoDir string) (string, string) {
	slug := StateSlug(repo)
	if repo == "" {
		if resolved, ok := RepoSlug(&Env{RepoDir: repoDir}); ok {
			slug = StateSlug(resolved)
		}
	}
	base := StateQueueBase()
	return filepath.Join(base, slug), slug
}

// FromEnv builds the Env the callers imply: the repo and the checkout
// come from QUEUE_REPO/QUEUE_REPO_DIR (the checkout defaults to the
// current directory and the repo is discovered from its origin
// remote), everything else hangs off those two or its own QUEUE_*
// override.
func FromEnv() *Env {
	home := Home()
	pathPrefix(home)
	return NewEnv(os.Getenv("QUEUE_REPO"), PathMaybeHome(os.Getenv("QUEUE_REPO_DIR"), "."))
}

// WithTarget re-derives the Env for the --repo/--dir pointers every
// dispatched queue command takes: each flag overrides its QUEUE_*
// variable when set, the other value falls back to the environment
// (QUEUE_REPO_DIR defaults to the current directory — discovering the
// repo from the checkout's origin remote stays the default), and
// every derived path (state root, slug, logs, lock, worktrees, state
// files) re-hangs off the new pair.
func WithTarget(repo, dir string) *Env {
	if repo == "" {
		repo = os.Getenv("QUEUE_REPO")
	}
	if dir == "" {
		dir = PathMaybeHome(os.Getenv("QUEUE_REPO_DIR"), ".")
	} else {
		dir = PathMaybeHome(dir, dir)
	}
	return NewEnv(repo, dir)
}

// A bot identity renders differently per GitHub surface: `gh pr list
// --json author` gives `app/mlhamel-factory-agent`, REST comments give
// `mlhamel-factory-agent[bot]` and plain comments the bare login (live
// probes in #469). normalizeLogin folds the optional `app/` prefix,
// `[bot]` suffix and case away so all renderings compare equal.
func normalizeLogin(login string) string {
	login = strings.ToLower(strings.TrimSpace(login))
	login = strings.TrimPrefix(login, "app/")
	login = strings.TrimSuffix(login, "[bot]")
	return login
}

// BotUserMatches reports whether login belongs to the bot user modulo
// the rendering differences normalizeLogin folds away. An empty side
// never matches, so an unset bot user filters nothing.
func BotUserMatches(login, botUser string) bool {
	if login == "" || botUser == "" {
		return false
	}
	return normalizeLogin(login) == normalizeLogin(botUser)
}

// DefaultBotUser is the queue's GitHub App bot login when QUEUE_BOT_USER
// is unset; GitHub names an app's bot account <app-slug>[bot], so the
// app slug is recoverable from the login itself.
const DefaultBotUser = "mlhamel-factory-agent[bot]"

// tokenBinProbePaths lists the standard locations the session-side
// gh-app-token helper lives at, most specific first. The ~ prefix
// expands against the caller's home at resolve time. Package-level so
// tests can trim the list — the release image and many dev boxes ship
// /usr/local/bin/gh-app-token, and a hermetic in-process-mint test
// needs a resolver that finds nothing (#891).
var tokenBinProbePaths = []string{
	"~/.local/bin/gh-app-token",
	"/usr/local/bin/gh-app-token",
}

// resolveTokenBin locates the session-side gh-app-token helper without
// consulting any repo checkout (#891). An explicit QUEUE_GH_APP_TOKEN
// override wins verbatim — with an inline ~ expanded — even when it
// names a file that is not there: a stale override stays loud in
// checkGhPrereqs instead of silently falling back. Otherwise the
// standard locations are probed and the first executable helper wins;
// when none holds one the result is the empty TokenBin that steers
// every mint through the built-in ghapp implementation in process —
// no helper binary on PATH, no checkout walk.
func resolveTokenBin(override string) string {
	if resolved := PathMaybeHome(override, ""); resolved != "" {
		return resolved
	}
	for _, probe := range tokenBinProbePaths {
		if path := PathMaybeHome(probe, ""); Executable(path) {
			return path
		}
	}
	return ""
}

func NewEnv(repo, repoDir string) *Env {
	home := Home()
	root, slug := newStateRoot(repo, repoDir)
	logDir := PathMaybeHome(os.Getenv("QUEUE_LOG_DIR"), filepath.Join(root, "logs"))
	botUser := os.Getenv("QUEUE_BOT_USER")
	if botUser == "" {
		// A generic install records the bot user next to the App id
		// when the conversion carried the slug — the conf is the
		// fallback between the environment and the factory default.
		botUser = AppConfBotUser(AppConfPath())
	}
	if botUser == "" {
		botUser = DefaultBotUser
	}
	e := &Env{
		Repo:                repo,
		RepoDir:             repoDir,
		Slug:                slug,
		Root:                root,
		LogDir:              logDir,
		TokenBin:            resolveTokenBin(os.Getenv("QUEUE_GH_APP_TOKEN")),
		UnitDir:             filepath.Join(home, ".config", "systemd", "user"),
		LockFile:            PathMaybeHome(os.Getenv("QUEUE_LOCK_FILE"), filepath.Join(root, "queue.lock")),
		WorktreeDir:         PathMaybeHome(os.Getenv("QUEUE_WORKTREE_DIR"), filepath.Join(root, "worktrees")),
		MaxParallel:         os.Getenv("QUEUE_MAX_PARALLEL"),
		TimerInterval:       os.Getenv("QUEUE_TIMER_INTERVAL"),
		Pgrep:               os.Getenv("QUEUE_PGREP"),
		StaleMinutes:        os.Getenv("QUEUE_REAP_STALE_MINUTES"),
		StatsQuietMinutes:   os.Getenv("QUEUE_STATS_QUIET_MINUTES"),
		TimeoutSeconds:      os.Getenv("QUEUE_TIMEOUT_SECONDS"),
		WatchSeconds:        watchSecondsFromEnv(),
		ConflictMaxAttempts: os.Getenv("QUEUE_CONFLICT_MAX_ATTEMPTS"),
		CIMaxAttempts:       os.Getenv("QUEUE_CI_MAX_ATTEMPTS"),
		StallSeconds:        os.Getenv("QUEUE_STALL_SECONDS"),
		StallMaxAttempts:    os.Getenv("QUEUE_STALL_MAX_ATTEMPTS"),
		ConsultMax:          os.Getenv("QUEUE_CONSULT_MAX"),
		AdvisorBudgetCount:  os.Getenv("QUEUE_ADVISOR_BUDGET_COUNT"),
		AdvisorBudgetCost:   os.Getenv("QUEUE_ADVISOR_BUDGET_COST"),
		AdvisorStrikes:      os.Getenv("QUEUE_ADVISOR_STRIKES"),
		AdvisorRedemptions:  os.Getenv("QUEUE_ADVISOR_REDEMPTIONS"),
		StallRecover:        os.Getenv("QUEUE_STALL_RECOVER"),
		StallProbe:          os.Getenv("QUEUE_STALL_PROBE"),
		CheckpointGrace:     os.Getenv("QUEUE_CHECKPOINT_GRACE"),
		Signals:             os.Getenv("QUEUE_SIGNALS"),
		Sandbox:             strings.TrimSpace(os.Getenv("QUEUE_SANDBOX")),
		EgressAllowHosts:    strings.TrimSpace(os.Getenv("QUEUE_EGRESS_ALLOW_HOSTS")),
		DockerImage:         strings.TrimSpace(os.Getenv("QUEUE_DOCKER_IMAGE")),
		Model:               os.Getenv("QUEUE_MODEL"),
		// Normalized like the file layer's provider knob: trimmed and
		// lowercased, so Anthropic/ANTHROPIC and anthropic are one
		// value.
		Provider: strings.ToLower(strings.TrimSpace(os.Getenv("QUEUE_PROVIDER"))),
		// #1239: the opt-in advisor switch — same normalization as
		// the worker provider; unset stays unset (advisor disabled).
		Advisor:               strings.ToLower(strings.TrimSpace(os.Getenv("QUEUE_ADVISOR"))),
		AdvisorModel:          strings.TrimSpace(os.Getenv("QUEUE_ADVISOR_MODEL")),
		BotUser:               botUser,
		ReviewStateFile:       PathMaybeHome(os.Getenv("QUEUE_REVIEW_STATE_FILE"), filepath.Join(root, "review-state.json")),
		CIStateFile:           PathMaybeHome(os.Getenv("QUEUE_CI_STATE_FILE"), filepath.Join(root, "ci-state.json")),
		ConflictsStateFile:    PathMaybeHome(os.Getenv("QUEUE_CONFLICTS_STATE_FILE"), filepath.Join(root, "conflicts-state.json")),
		LintStateFile:         PathMaybeHome(os.Getenv("QUEUE_LINT_STATE_FILE"), filepath.Join(root, "lint-state.json")),
		UnproductiveStateFile: PathMaybeHome(os.Getenv("QUEUE_UNPRODUCTIVE_STATE_FILE"), filepath.Join(root, "unproductive-state.json")),
		BreakerStateFile:      PathMaybeHome(os.Getenv("QUEUE_BREAKER_STATE_FILE"), filepath.Join(root, "breaker-state.json")),
		LimiterStateFile:      PathMaybeHome(os.Getenv("QUEUE_LIMITER_STATE_FILE"), filepath.Join(StateQueueBase(), "limiter-state.json")),
		CostFile:              PathMaybeHome(os.Getenv("QUEUE_COST_FILE"), filepath.Join(root, "costs.jsonl")),
		DrainFile:             PathMaybeHome(os.Getenv("QUEUE_RUN_LOG"), filepath.Join(root, "drain.log")),
		DefaultBranch:         strings.TrimSpace(os.Getenv("QUEUE_DEFAULT_BRANCH")),
		Labels:                LabelsFromEnv(),
	}
	e.LoadRepoConfig()
	return e
}

// watchSecondsFromEnv reads the respond-tick cadence: the
// QUEUE_WATCH_SECONDS override, else the legacy
// REVIEW_WATCH_SECONDS name, else "" (watchSeconds defaults to 60).
func watchSecondsFromEnv() string {
	if v := os.Getenv("QUEUE_WATCH_SECONDS"); strings.TrimSpace(v) != "" {
		return v
	}
	return os.Getenv("QUEUE_REVIEW_WATCH_SECONDS")
}

func LegacyStateRoot() string {
	home := Home()
	if home == "" {
		return ""
	}
	// The pre-rename state base (issue #135): live state moved from
	// ~/.local/share/factory/queue-drain to ~/.local/share/factory/queue,
	// so only migration helpers here may name the old location.
	return filepath.Join(home, ".local", "share", "factory", "queue-drain")
}

var legacyStateEnvOverrides = []string{
	"QUEUE_LOCK_FILE",
	"QUEUE_LOG_DIR",
	"QUEUE_WORKTREE_DIR",
	"QUEUE_REVIEW_STATE_FILE",
}

// MigrateLegacy folds the pre-rename state into the per-repo new
// root on first use. Both old layouts converge here (issue #135):
// the single-repo era kept review-state.json plus issue-*.log files
// flat at the old state base, and the template era kept them — plus
// conflicts-state.json, which the respond pass keys already-handled
// conflicts on — in a per-repo directory under that base. Locks are
// never migrated (their value is tied to a machine and they re-derive
// on next pass) and worktrees, patches and preserved are deliberately
// left at the legacy location — live sessions run there.
func MigrateLegacy(e *Env) {
	for _, key := range legacyStateEnvOverrides {
		if os.Getenv(key) != "" {
			return
		}
	}
	legacy := LegacyStateRoot()
	if legacy == "" || e.Root == "" || e.Root == legacy {
		return
	}
	for _, dir := range []string{e.LogDir, filepath.Dir(e.ReviewStateFile)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return
		}
	}
	move := func(src, dst string) {
		if src == dst || dst == "" {
			return
		}
		if _, err := os.Lstat(src); err != nil {
			return
		}
		if _, err := os.Lstat(dst); err == nil {
			return
		}
		if err := os.Rename(src, dst); err != nil {
			migrateLog(e, "could not move %s into %s: %v", filepath.Base(src), e.Root, err)
		}
	}
	moveLogs := func(dir, dst string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasPrefix(name, "issue-") || !strings.HasSuffix(name, ".log") {
				continue
			}
			move(filepath.Join(dir, name), filepath.Join(dst, name))
		}
	}
	// Single-repo era: review-state.json and issue-*.log sit flat at
	// the old state base.
	move(filepath.Join(legacy, "review-state.json"), e.ReviewStateFile)
	moveLogs(legacy, e.LogDir)
	// Template era: the same files under the per-repo directory of the
	// old base, plus the respond pass's conflicts-state.json.
	oldRepo := filepath.Join(legacy, e.Slug)
	if oldRepo == e.Root {
		return
	}
	move(filepath.Join(oldRepo, "review-state.json"), e.ReviewStateFile)
	move(filepath.Join(oldRepo, "conflicts-state.json"), e.ConflictsStateFile)
	move(filepath.Join(oldRepo, "ci-state.json"), e.CIStateFile)
	moveLogs(filepath.Join(oldRepo, "logs"), e.LogDir)
}

func migrateLog(e *Env, format string, args ...any) {
	if e.Progress == nil {
		return
	}
	fmt.Fprintf(e.Progress, "queue: legacy migration: "+format+"\n", args...)
}

func Home() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

func pathPrefix(home string) {
	if home == "" {
		return
	}
	for _, dir := range []string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".opencode", "bin"),
	} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			continue
		}
		if path := os.Getenv("PATH"); path != "" {
			os.Setenv("PATH", dir+":"+path)
		} else {
			os.Setenv("PATH", dir)
		}
	}
}

// EnsureOpenCodeDirs pre-creates the directories opencode makes at
// startup. Under concurrent cold starts opencode's own creation of a
// shared path can race and one session dies with
// "EEXIST: file already exists, mkdir ~/.config/opencode"
// (issue #247, opencode v2.4.3). This helper pre-creates them with
// os.MkdirAll — idempotent, concurrency-safe — so those mkdirs become
// no-ops. NOTE: opencode's global bootstrap already uses
// fs.promises.mkdir(..., { recursive: true }) concurrently over its
// seven roots — packages/util/src/global.ts as of v2.4.6, verified
// byte-identical from v2.4.3 through the v2.4.6 tag and the dev
// branch. Upstream's FSUtil.ensureDir (packages/util/src/fs-util.ts)
// re-checks isDir on EEXIST because Bun can throw EEXIST despite
// recursive mode (oven-sh/bun#21901), but the Global bootstrap takes
// the raw promise mkdir — pre-creating here is defense-in-depth, not
// a claim that opencode uses a plain non-recursive mkdir. Each base
// honors the XDG vars with the usual home fallback. The dir set
// follows what opencode creates at startup as of v2.4.6: its global
// bootstrap mkdirs <config>/opencode, <cache>/opencode,
// <cache>/opencode/bin, <data>/opencode, <data>/opencode/log,
// <data>/opencode/repos, <state>/opencode and <tmpdir>/opencode.
// The <tmpdir> entry is NOT pre-created here (issue #252; upstream
// tracks the shared-tmpdir crash as opencode #50259). opencode's
// OPENCODE_CONFIG_DIR override relocates the config base and is
// likewise left to opencode. Revisit this set if a newer opencode
// mkdirs different paths. Root is the drainer's own per-repo state
// root; a startup-dir symlink resolving inside it is stripped (see
// ensureOcDir, #265). When the strip hits
// the config dir and the checkout ships an opencode/ config of its
// own, the install symlink to it is re-created instead of a fresh
// empty dir (#281) — the link the worktree aliasing pointed there held
// real config, and a plain dir silently loses it. A nil e disables
// both the strip and the restore.
func EnsureOpenCodeDirs(e *Env) error {
	home := Home()
	if home == "" {
		return nil
	}
	xdg := func(envVar string, fallback ...string) string {
		if dir := os.Getenv(envVar); dir != "" {
			return dir
		}
		return filepath.Join(append([]string{home}, fallback...)...)
	}
	stateRoot, restore := "", ""
	if e != nil {
		stateRoot = e.Root
		restore = repoConfigCandidate(e)
	}
	if err := ensureOcDir(filepath.Join(xdg("XDG_CONFIG_HOME", ".config"), "opencode"), stateRoot, restore); err != nil {
		return err
	}
	cache := filepath.Join(xdg("XDG_CACHE_HOME", ".cache"), "opencode")
	data := filepath.Join(xdg("XDG_DATA_HOME", ".local", "share"), "opencode")
	for _, dir := range []string{
		cache,
		filepath.Join(cache, "bin"),
		data,
		filepath.Join(data, "log"),
		filepath.Join(data, "repos"),
		filepath.Join(xdg("XDG_STATE_HOME", ".local", "state"), "opencode"),
	} {
		if err := ensureOcDir(dir, stateRoot, ""); err != nil {
			return err
		}
	}
	return nil
}

// repoConfigCandidate returns the checkout's own opencode config dir
// (<repoDir>/opencode) when one exists — the target opencode/install.sh
// symlinks ~/.config/opencode to — or "" when the checkout ships no
// config, in which case a stripped startup-dir link can only be
// rebuilt as a plain dir. A relative repoDir is absolutized against
// the process cwd, since a symlink target has to be absolute.
func repoConfigCandidate(e *Env) string {
	if e.RepoDir == "" {
		return ""
	}
	dir := e.RepoDir
	if !filepath.IsAbs(dir) {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return ""
		}
		dir = abs
	}
	config := filepath.Join(dir, "opencode")
	if st, err := os.Stat(config); err == nil && st.IsDir() {
		return config
	}
	return ""
}

// ensureOcDir pre-creates one opencode startup dir, classifying what
// the path already holds through the one classifier, classifyPath
// (#287), instead of dying on the raw mkdir error
// (issue #254): a dangling symlink — the signature of the #240 docker
// sessions linking the host startup dir into a now-reaped slot
// worktree — is garbage by construction, so any dangling link along
// the path (the leaf or an ancestor, #256 left the ancestor case
// dying bare) is removed and the real dir rebuilt (the #247
// guarantee stands: a directory exists before exec). A real file
// keeps failing, but the message names the shallowest file component
// and the fix. A valid symlink to any directory is left alone, except
// one whose target resolves inside stateRoot — the drainer's own
// per-repo state tree (~/.local/share/factory/queue/<slug>, the
// worktrees included), which it reaps after the session: such a link
// is garbage by construction, live or dead (#265), so it is removed
// and the real dir rebuilt. A symlink resolving outside stateRoot
// (a deliberately relocated config) keeps working. When the removed
// state-root link is the leaf and restore names a directory, the
// install symlink to restore is re-created in place of the plain dir
// (#281): the link held the checkout's own config and a plain dir
// loses it; a lost race falls to the mkdir path, which still
// guarantees a usable dir. An empty stateRoot disables that check.
func ensureOcDir(dir, stateRoot, restore string) error {
	replaced := false
	switch classifyPath(dir, stateRoot) {
	case pathLiveInternal, pathDanglingInternal:
		if rerr := os.Remove(dir); rerr != nil {
			if !errors.Is(rerr, os.ErrNotExist) {
				return fmt.Errorf("%s is a symlink into drainer state and could not be removed: %w", dir, rerr)
			}
		} else {
			replaced = true
		}
	}
	if st, err := os.Stat(dir); err == nil {
		if st.IsDir() {
			return nil
		}
		return fmt.Errorf("%s is a file, not a directory — move it aside and re-run", dir)
	}
	for dangle := danglingLinkIn(dir, stateRoot); dangle != ""; dangle = danglingLinkIn(dir, stateRoot) {
		if rerr := os.Remove(dangle); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return fmt.Errorf("%s is a symlink whose target is gone and could not be removed: %w", dangle, rerr)
		}
	}
	if replaced && restore != "" {
		if serr := os.Symlink(restore, dir); serr == nil {
			return nil
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		if blocker := realFileInPath(dir); blocker != "" {
			return fmt.Errorf("%s is a file, not a directory — move it aside and re-run", blocker)
		}
		return err
	}
	return nil
}

// pathClass is the complete classification every startup-dir symlink
// decision consults: one vocabulary so a new branch in ensureOcDir
// starts from the full picture instead of one half-view of the links
// (#287 — the split between the EvalSymlinks-only live check and the
// readlink-only dangling check that #265 and #281 each had to extend).
type pathClass int

const (
	pathMissing          pathClass = iota // nothing at path
	pathPlainDir                          // real directory
	pathFile                              // real non-directory
	pathLiveInternal                      // live symlink resolving at/under stateRoot
	pathDanglingInternal                  // dangling symlink whose raw target points at/under stateRoot
	pathDanglingExternal                  // dangling symlink whose raw target lies outside stateRoot
	pathExternal                          // live symlink resolving outside stateRoot
)

// String names the classes for test and error output.
func (c pathClass) String() string {
	switch c {
	case pathMissing:
		return "missing"
	case pathPlainDir:
		return "plain-dir"
	case pathFile:
		return "file"
	case pathLiveInternal:
		return "live-internal"
	case pathDanglingInternal:
		return "dangling-internal"
	case pathDanglingExternal:
		return "dangling-external"
	case pathExternal:
		return "external"
	default:
		return fmt.Sprintf("pathClass(%d)", int(c))
	}
}

// classifyPath reports what path holds right now, the single
// classification for every startup-dir symlink decision (#287): a
// live symlink is traced with EvalSymlinks, a dangling one —
// unresolvable by construction, #254 — through its raw readlink
// target resolved against the link's dir (#281), the best a dead link
// allows; a Readlink failure lands in pathDanglingExternal, garbage
// to reap, never restore-eligible. An empty stateRoot has no
// internal/external split: live links stay external and dangling ones
// all fall to pathDanglingExternal, so a nil Env keeps the plain
// remove-any-dangle repair of #247/#254. Only the leaf of a startup
// dir shows up here; a dangling ancestor is danglingLinkIn's reap.
func classifyPath(path, stateRoot string) pathClass {
	info, lerr := os.Lstat(path)
	if lerr != nil {
		return pathMissing
	}
	if info.Mode()&os.ModeSymlink == 0 {
		if info.IsDir() {
			return pathPlainDir
		}
		return pathFile
	}
	if _, serr := os.Stat(path); serr == nil {
		if resolved, rerr := filepath.EvalSymlinks(path); rerr == nil &&
			stateRoot != "" && resolvesUnder(stateRoot, resolved) {
			return pathLiveInternal
		}
		return pathExternal
	}
	target, rlerr := os.Readlink(path)
	if stateRoot == "" || rlerr != nil {
		return pathDanglingExternal
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	if resolvesUnder(stateRoot, target) {
		return pathDanglingInternal
	}
	return pathDanglingExternal
}

// resolvesUnder reports whether target sits at or under root, the
// under-test behind classifyPath's internal/external split.
func resolvesUnder(root, target string) bool {
	if canonical, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = canonical
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(target))
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel))
}

// danglingLinkIn reports the component of path nearest the leaf that
// classifyPath shows dangling — pathDanglingInternal and
// pathDanglingExternal alike; both are garbage to reap, only the
// internal leaf is restore-eligible — or "" if there is none: the
// residue a reaped worktree leaves in the startup dirs (#254).
func danglingLinkIn(path, stateRoot string) string {
	for p := path; ; p = filepath.Dir(p) {
		switch classifyPath(p, stateRoot) {
		case pathDanglingInternal, pathDanglingExternal:
			return p
		}
		if parent := filepath.Dir(p); parent == p {
			return ""
		}
	}
}

// realFileInPath reports the component of path nearest the leaf that
// exists as a non-directory, so the error can say which file to move
// aside instead of a raw mkdir failure (#254).
func realFileInPath(path string) string {
	for p := path; ; p = filepath.Dir(p) {
		if st, serr := os.Stat(p); serr == nil && !st.IsDir() {
			return p
		}
		if parent := filepath.Dir(p); parent == p {
			return ""
		}
	}
}

func PathMaybeHome(value, fallback string) string {
	if value == "" {
		return fallback
	}
	if value == "~" || strings.HasPrefix(value, "~/") {
		if home := Home(); home != "" {
			return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(value, "~"), "/"))
		}
	}
	return value
}

// GhTokenCached exposes the cached installation token for tests and
// status callers; empty when nothing is cached (#1183 test hook).
func (e *Env) GhTokenCached() string {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	return e.ghToken
}

// GhTokenBackdate rolls the cache age forward by d to age a cached
// token instantly in tests (#1183 test hook).
func (e *Env) GhTokenBackdate(d time.Duration) {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	e.ghTokenAt = e.ghTokenAt.Add(-d)
}

// StateQueueBase is the parent of the per-repo state roots — the one
// dir holding every slug's queue.lock and slot locks. Both the watch
// loop and the restart guards derive lock paths from it, so a unit
// name alone identifies a queue's locks.
func StateQueueBase() string {
	return filepath.Join(Home(), ".local", "share", "factory", "queue")
}

// AppConfPath is queue's copy of the token helper's conf resolution
// (triage's appConf has the same shape, but its reader is unexported):
// GITHUB_APP_CONF wins, then the user config path.
func AppConfPath() string {
	if v := os.Getenv("GITHUB_APP_CONF"); v != "" {
		return v
	}
	return filepath.Join(Home(), ".config", "openhands", "github-app.conf")
}

// AppConfBotUser reads the QUEUE_BOT_USER line out of the conf file,
// quotes trimmed — the bot user a setup pass recorded when the
// conversion response carried the App's slug. Purely a fallback: an
// explicit QUEUE_BOT_USER in the environment wins (appConfID is the
// same reader idiom).
func AppConfBotUser(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "QUEUE_BOT_USER="); ok {
			return strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return ""
}
