package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// FactoryTomlName is the per-repo queue configuration file, read from
// the repo checkout root (Env.RepoDir): the drainer's per-repo
// behavior knobs with the precedence built-in defaults < factory.toml
// < QUEUE_* env var. Machine paths, repo identity and tokens stay
// env-only, never in the file.
const FactoryTomlName = "factory.toml"

// configKnobs is the v1 factory.toml surface, in display order.
// timer_interval (#679) is the one install-rendered knob: it only
// reaches the units on the next `factory install`.
var configKnobs = []struct {
	fileKey string
}{
	{"max_parallel"},
	{"model"},
	{"provider"},
	{"advisor"},
	{"advisor_model"},
	{"advisor_budget_count"},
	{"advisor_budget_cost"},
	{"advisor_strikes"},
	{"advisor_redemptions"},
	{"signals"},
	{"conflict_max_attempts"},
	{"ci_max_attempts"},
	{"stall_seconds"},
	{"stall_max_attempts"},
	{"consult_max"},
	{"timeout_seconds"},
	{"egress_allow_hosts"},
	{"image"},
	{"timer_interval"},
}

// timerIntervalDefault is the drain-pass cadence the timer ships with
// when nothing overrides it — the cadence every doc and golden expects.
const timerIntervalDefault = 1

// validTimerInterval reports whether n minutes is a legal drain-pass
// cadence: a whole number from 1 to 30 that divides 60 evenly. The
// divisor rule keeps OnCalendar=*:0/N uniform — a non-divisor (7) fires
// at :56 then :00, a four-minute drift at the hour wrap.
func validTimerInterval(n int) bool {
	return n >= 1 && n <= 30 && 60%n == 0
}

// timerIntervalNames is the spelled-out vocabulary the validators use,
// so an error never leaves the user guessing which values pass.
func timerIntervalNames() string {
	names := make([]string, 0, 11)
	for n := 1; n <= 30; n++ {
		if validTimerInterval(n) {
			names = append(names, strconv.Itoa(n))
		}
	}
	return strings.Join(names, ", ")
}

// repoConfigSignalTokens is the csv vocabulary of the signals knob,
// mirroring Env.GetSignals().
var repoConfigSignalTokens = []string{"conflicts", "ci", "reviews"}

// ProviderNames is the vocabulary of the provider knob: the OpenCode
// providers the drainer reaches today (#854's split — later children
// wire setup, sessions and sandbox onto this). backend is an accepted
// alias writing the same knob.
var ProviderNames = []string{"anthropic", "ollama", "openai"}

// repoConfig holds the values one factory.toml sets. values carries
// the canonical string form (signals normalized to its csv), set
// remembers which knobs the file actually defined.
type repoConfig struct {
	values map[string]string
	set    map[string]bool
}

// ParseRepoConfig reads the per-repo config at path. A missing file is
// (nil, nil) — no file is today's behavior, never an error. Every
// syntax or validation problem fails with the file and line named, so
// a typo'd key can never silently fall back to its default.
func ParseRepoConfig(path string) (*repoConfig, error) {
	body, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	cfg := &repoConfig{values: map[string]string{}, set: map[string]bool{}}
	for i, line := range strings.Split(string(body), "\n") {
		if err := parseRepoConfigLine(path, i+1, line, cfg); err != nil {
			return nil, err
		}
	}
	if cfg.set["advisor_model"] && !cfg.set["advisor"] {
		// #1239: a model with no advisor switch is an inert knob —
		// silently-disabled config, exactly the silent fallback the
		// advisor block refuses to be.
		return nil, fmt.Errorf("%s: advisor_model set without advisor — the advisor stays disabled without its provider, set both or comment the pair out", path)
	}
	// #1241: the four budget knobs ride the same pair rule — each one
	// is dead weight while the advisor is off, and a file may not
	// trade a silent no-op for a typo.
	for _, key := range []string{"advisor_budget_count", "advisor_budget_cost", "advisor_strikes", "advisor_redemptions"} {
		if cfg.set[key] && !cfg.set["advisor"] {
			return nil, fmt.Errorf("%s: %s set without advisor — the advisor stays disabled without its provider, set both or comment the pair out", path, key)
		}
	}
	return cfg, nil
}

// parseRepoConfigLine parses one `key = value` line. The parser is a
// strict TOML subset — flat keys, `#` comments, quoted strings and
// bare integers only; anything richer (sections, arrays, escapes,
// booleans) fails rather than parses halfway.
func parseRepoConfigLine(path string, lineno int, line string, cfg *repoConfig) error {
	where := func(kind string) error {
		return fmt.Errorf("%s: line %d: %s", path, lineno, kind)
	}
	text := strings.TrimSpace(stripConfigComment(line))
	if text == "" {
		return nil
	}
	eq := strings.Index(text, "=")
	if eq < 0 {
		return where(fmt.Sprintf("want `key = value`, got %q", text))
	}
	key := strings.TrimSpace(text[:eq])
	if !validConfigKey(key) {
		return where(fmt.Sprintf("%q is not a bare lowercase key (a-z, 0-9, _)", key))
	}
	if cfg.set[key] && key != "provider" && key != "backend" {
		return where(fmt.Sprintf("duplicate key %q — one entry per key", key))
	}
	raw := strings.TrimSpace(text[eq+1:])
	if raw == "" {
		return where(fmt.Sprintf("key %q has no value", key))
	}
	switch key {
	case "consult_max":
		// #1240: unlike the other integer knobs, 0 is a legal value
		// here — the documented kill switch; a negative is not.
		n, err := strconv.Atoi(raw)
		if err != nil {
			return where(fmt.Sprintf("%s takes an integer, got %q", key, raw))
		}
		if n < 0 {
			return where(fmt.Sprintf("%s must be >= 0, got %d", key, n))
		}
		cfg.values[key] = raw
		cfg.set[key] = true
		return nil
	case "advisor_budget_count", "advisor_strikes", "advisor_redemptions":
		// #1241: like consult_max, 0 is a legal value here — the
		// count's explicit zero budget, the strike rule's explicit
		// off and the redemption cap that never arms (one episode
		// parks at the threshold instead); a negative is not a
		// legal value.
		n, err := strconv.Atoi(raw)
		if err != nil {
			return where(fmt.Sprintf("%s takes an integer, got %q", key, raw))
		}
		if n < 0 {
			return where(fmt.Sprintf("%s must be >= 0, got %d", key, n))
		}
		cfg.values[key] = raw
		cfg.set[key] = true
		return nil
	case "advisor_budget_cost":
		// #1241: a USD ceiling for one issue's consults estimated
		// over the pricing table; 0 and unset read as no ceiling.
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return where(fmt.Sprintf("%s takes a number, got %q", key, raw))
		}
		if f < 0 {
			return where(fmt.Sprintf("%s must be >= 0, got %g", key, f))
		}
		cfg.values[key] = raw
		cfg.set[key] = true
		return nil
	case "max_parallel", "conflict_max_attempts", "ci_max_attempts", "stall_seconds", "stall_max_attempts", "timeout_seconds":
		n, err := strconv.Atoi(raw)
		if err != nil {
			return where(fmt.Sprintf("%s takes an integer, got %q", key, raw))
		}
		if n < 1 {
			return where(fmt.Sprintf("%s must be >= 1, got %d", key, n))
		}
		cfg.values[key] = raw
		cfg.set[key] = true
		return nil
	case "model":
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		if value == "" {
			return where("model is empty — comment the key out for the opencode default")
		}
		cfg.values[key] = value
		cfg.set[key] = true
		return nil
	case "provider", "backend":
		// backend is an alias for provider: one knob, two file keys.
		// Both normalize into values["provider"]; a disagreement is a
		// parse error because one knob cannot carry two values.
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return where("provider is empty — comment the key out to stay on the opencode default")
		}
		if !SlicesContains(ProviderNames, value) {
			// The value is not echoed: a key mis-pasted into `provider =`
			// must never surface in config-error output.
			return where("unknown provider — provider takes " + strings.Join(ProviderNames, ", "))
		}
		if cfg.set["provider"] && cfg.values["provider"] != value {
			return where(fmt.Sprintf("provider and backend disagree (%q vs %q) — they are the same knob, keep one", cfg.values["provider"], value))
		}
		cfg.values["provider"] = value
		cfg.set["provider"] = true
		return nil
	case "advisor":
		// #1239: the opt-in advisor provider switch. Unset = the
		// advisor machinery stays off everywhere downstream; enabling
		// it demands the same credential posture as the worker (the
		// gate rides in LoadRepoConfig).
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			return where("advisor is empty — comment the key out to leave the advisor disabled")
		}
		if !SlicesContains(ProviderNames, value) {
			// The value is not echoed: a key mis-pasted into
			// `advisor =` must never surface in config-error output.
			return where("unknown advisor provider — advisor takes " + strings.Join(ProviderNames, ", "))
		}
		cfg.values["advisor"] = value
		cfg.set["advisor"] = true
		return nil
	case "advisor_model":
		// The model id the later advisor slices address — stored raw
		// like `model`; consumption points trim it.
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		if value == "" {
			return where("advisor_model is empty — comment the key out until an advisor runs")
		}
		cfg.values["advisor_model"] = value
		cfg.set["advisor_model"] = true
		return nil
	case "signals":
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		var tokens []string
		seen := map[string]bool{}
		for _, tok := range strings.Split(value, ",") {
			tok = strings.TrimSpace(strings.ToLower(tok))
			if tok == "" || seen[tok] {
				continue
			}
			if !SlicesContains(repoConfigSignalTokens, tok) {
				return where(fmt.Sprintf("unknown signal %q — signals takes a csv of conflicts, ci, reviews", tok))
			}
			seen[tok] = true
			tokens = append(tokens, tok)
		}
		if len(tokens) == 0 {
			return where("no signal survives — comment the key out for the default (conflicts,ci,reviews)")
		}
		cfg.values[key] = strings.Join(tokens, ",")
		cfg.set[key] = true
		return nil
	case "egress_allow_hosts":
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		tokens := []string{}
		for _, tok := range strings.Split(value, ",") {
			tok = strings.TrimSpace(tok)
			if tok == "" {
				continue
			}
			tokens = append(tokens, tok)
		}
		if len(tokens) == 0 {
			return where("no host survives — comment the key out for the default allow-list")
		}
		cfg.values[key] = strings.Join(tokens, ",")
		cfg.set[key] = true
		return nil
	case "image":
		value, err := unquoteConfigValue(path, lineno, raw)
		if err != nil {
			return err
		}
		if strings.TrimSpace(value) == "" {
			return where("image is empty — comment the key out for the base image")
		}
		cfg.values[key] = value
		cfg.set[key] = true
		return nil
	case "timer_interval":
		n, err := strconv.Atoi(raw)
		if err != nil {
			return where(fmt.Sprintf("timer_interval takes a whole number of minutes, got %q", raw))
		}
		if !validTimerInterval(n) {
			return where(fmt.Sprintf("timer_interval %d is not a legal cadence — a whole number of minutes from 1 to 30 that divides 60 evenly (%s)", n, timerIntervalNames()))
		}
		cfg.values[key] = raw
		cfg.set[key] = true
		return nil
	default:
		known := make([]string, 0, len(configKnobs))
		for _, knob := range configKnobs {
			known = append(known, knob.fileKey)
		}
		return where(fmt.Sprintf("unknown key %q — known keys: %s", key, strings.Join(known, ", ")))
	}
}

// stripConfigComment cuts a `#` comment off the line, honoring quotes
// so a `#` inside a string value survives.
func stripConfigComment(line string) string {
	inDouble := false
	inSingle := false
	for i, r := range line {
		switch {
		case r == '"' && !inSingle:
			inDouble = !inDouble
		case r == '\'' && !inDouble:
			inSingle = !inSingle
		case r == '#' && !inDouble && !inSingle:
			return line[:i]
		}
	}
	return line
}

// validConfigKey accepts the bare lowercase keys the v1 surface uses:
// [a-z_][a-z0-9_]*.
func validConfigKey(key string) bool {
	for i, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r == '_':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return key != ""
}

// unquoteConfigValue resolves one raw value token as a TOML string:
// a `"basic"` or `'literal'` quoted value (escapes are outside the
// subset), else an error pointing at the quoted-string form — the
// string keys refuse bare tokens so `model = gpt-5` can never parse
// as a surprise string.
func unquoteConfigValue(path string, lineno int, raw string) (string, error) {
	where := func(kind string) error {
		return fmt.Errorf("%s: line %d: %s", path, lineno, kind)
	}
	quoted := func(quote rune) (string, bool, error) {
		if len(raw) < 2 || !strings.HasPrefix(raw, string(quote)) {
			return "", false, nil
		}
		end := strings.IndexRune(raw[1:], quote)
		if end < 0 {
			return "", true, where(fmt.Sprintf("unterminated %c%c string", quote, quote))
		}
		if rest := strings.TrimSpace(raw[end+2:]); rest != "" {
			return "", true, where(fmt.Sprintf("unexpected text after the value: %q", rest))
		}
		value := raw[1 : end+1]
		if strings.ContainsRune(value, '\\') {
			return "", true, where("escape sequences are outside this file's subset")
		}
		return value, true, nil
	}
	if value, ok, err := quoted('"'); ok || err != nil {
		if err != nil {
			return "", err
		}
		return value, nil
	}
	if value, ok, err := quoted('\''); ok || err != nil {
		if err != nil {
			return "", err
		}
		return value, nil
	}
	return "", where(fmt.Sprintf("takes a quoted string (\"...\" or '...'), got %q", raw))
}

func SlicesContains(list []string, want string) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// applyRepoConfig folds the file values under the env values and
// returns the per-knob source map: env beats file beats the built-in
// default. The raw knob strings are read off the Env fields (NewEnv
// fills them straight from the QUEUE_* vars), so the Env keeps
// today's semantics — the raw string, empty meaning default — and the
// file only ever fills a gap the env left.
func applyRepoConfig(e *Env, cfg *repoConfig) map[string]string {
	raw := map[string]string{
		"max_parallel":          e.MaxParallel,
		"model":                 e.Model,
		"provider":              e.Provider,
		"advisor":               e.Advisor,
		"advisor_model":         e.AdvisorModel,
		"advisor_budget_count":  e.AdvisorBudgetCount,
		"advisor_budget_cost":   e.AdvisorBudgetCost,
		"advisor_strikes":       e.AdvisorStrikes,
		"advisor_redemptions":   e.AdvisorRedemptions,
		"signals":               e.Signals,
		"conflict_max_attempts": e.ConflictMaxAttempts,
		"ci_max_attempts":       e.CIMaxAttempts,
		"stall_seconds":         e.StallSeconds,
		"stall_max_attempts":    e.StallMaxAttempts,
		"consult_max":           e.ConsultMax,
		"timeout_seconds":       e.TimeoutSeconds,
		"egress_allow_hosts":    e.EgressAllowHosts,
		"image":                 e.DockerImage,
		"timer_interval":        e.TimerInterval,
	}
	sources := make(map[string]string, len(configKnobs))
	for _, knob := range configKnobs {
		switch {
		case strings.TrimSpace(raw[knob.fileKey]) != "":
			sources[knob.fileKey] = "env"
		case cfg != nil && cfg.set[knob.fileKey]:
			sources[knob.fileKey] = "file"
			val := cfg.values[knob.fileKey]
			switch knob.fileKey {
			case "max_parallel":
				e.MaxParallel = val
			case "model":
				e.Model = val
			case "provider":
				e.Provider = val
			case "advisor":
				// Parsed lowercased; the env layer normalizes the
				// same way so both sources fold into one value.
				e.Advisor = val
			case "advisor_model":
				// Stored raw like `model`; consumption points trim.
				e.AdvisorModel = val
			case "advisor_budget_count":
				// Stored raw like consult_max; consumption points
				// parse and default.
				e.AdvisorBudgetCount = val
			case "advisor_budget_cost":
				e.AdvisorBudgetCost = val
			case "advisor_strikes":
				e.AdvisorStrikes = val
			case "advisor_redemptions":
				e.AdvisorRedemptions = val
			case "signals":
				e.Signals = val
			case "conflict_max_attempts":
				e.ConflictMaxAttempts = val
			case "ci_max_attempts":
				e.CIMaxAttempts = val
			case "stall_seconds":
				e.StallSeconds = val
			case "stall_max_attempts":
				e.StallMaxAttempts = val
			case "consult_max":
				e.ConsultMax = val
			case "timeout_seconds":
				e.TimeoutSeconds = val
			case "egress_allow_hosts":
				e.EgressAllowHosts = val
			case "image":
				// Trimmed like the env layer (FromEnv) so the display
				// and the docker run below see the same tag.
				e.DockerImage = strings.TrimSpace(val)
			case "timer_interval":
				e.TimerInterval = val
			}
		default:
			sources[knob.fileKey] = "default"
		}
	}
	return sources
}

// RepoConfigScaffold is what `factory setup` writes when the repo has
// no factory.toml: every key commented out — the numeric knobs at
// their built-in defaults, the rest illustrative examples — so the
// scaffold alone changes nothing; uncommenting a key is the opt-in.
const RepoConfigScaffold = `# factory.toml — per-repo queue drainer config (v1).
# Precedence: built-in defaults < this file < the QUEUE_* env vars.
# Every key below is commented out — the numeric knobs at their
# built-in defaults, the rest illustrative examples; uncomment to set.
# Machine paths, repo identity and tokens stay env-only, never here.
# Full docs: docs/queue-drainer.md in the factory checkout.

# Concurrent agent sessions per pass (>= 1).
# max_parallel = 2

# Model passed to headless opencode sessions (unset: opencode default).
# model = "provider/model"

# Cloud provider the sessions run on via OpenCode: anthropic, ollama
# or openai. Unset stays on whatever opencode defaults to. Set together
# with a stored API key (see the key store) and model ids the provider
# understands. backend = "..." is accepted as an alias — same knob.
# provider = "anthropic"

# Opt-in advisor (#1239): a second provider/model the later advisor
# slices (consult engine #1240 and on) read. Unset = the advisor stays
# disabled and behavior is byte-identical to before. The advisor key
# rides the same env-only path as the worker key — its standard env
# var or the factory key store under the advisor provider's name —
# never this file. advisor_model needs advisor.
# advisor = "anthropic"
# advisor_model = "claude-sonnet-4-5"

# Respond tick order, csv of conflicts, ci, reviews.
# signals = "conflicts,ci,reviews"

# Conflict sessions one head sha may get before pinning needs-human (>= 1).
# conflict_max_attempts = 3

# CI-fix sessions one head sha may get before pinning needs-human (>= 1):
# the first launch plus the retries — a session that dies without
# pushing or commenting earns one retry; a settled-but-still-red head
# relaunches until the count reaches this number.
# ci_max_attempts = 2

# Stall window in seconds: a session log showing no meaningful activity
# this long is killed as provider-hung and the issue is requeued (>= 1).
# stall_seconds = 900

# Stalled sessions one issue may burn through before the issue is parked
# needs-human (>= 1). A non-stalled run resets the count.
# stall_max_attempts = 3

# Advisor consults (#1240) a pass may spend per phase — plan/split,
# unproductive requeue, pre-review diff — when an advisor provider is
# configured (default 1; 0 turns the consult machinery off entirely;
# the phases are independent budgets). No advisor, no consults.
# consult_max = 1

# Advisor budget (#1241): the ceiling on one issue's consults — a
# maximum count across every session and phase (default 6; 0 denies
# every consult attempt), and optionally a spend ceiling in USD
# computed from the consult records over the per-model pricing table
# (unset = no ceiling). A capped-out consult is denied and recorded,
# never fired.
# advisor_budget_count = 6
# advisor_budget_cost = 0.50

# Advisor stop rule (#1241): how many applied unproductive-requeue
# consults an issue may accumulate before its next tallied claim
# escalates to the strong model — the session rides the advisor model
# and consults stop (default 2; 0 leaves the escalation rule off).
# advisor_strikes = 2

# Advisor redemption cap (#1241): how many times one unproductive
# episode may arm the escalation above — each arming grants its
# tallied claim one strong-model pass and denies the consults until
# that pass runs (default 1; 0 = the rule never arms, the tallied
# claim parks at the threshold instead).
# advisor_redemptions = 1

# One drainer session's timeout in seconds (>= 1).
# timeout_seconds = 3600

# Extra hosts a session container may reach through the fence proxy,
# csv — additive to the shared default list, which can never be
# revoked. No lowercasing: the hostname must match exactly as written.
# egress_allow_hosts = "host.docker.internal, registry.example.org"

# Session image docker-mode drainer sessions run in. Unset: the base
# image session-run.sh derives from the versions.env pin
# (factory-queue-factory:<opencode-pin>).
# image = "ghcr.io/example/example-session:1.0.0"

# Drain-pass cadence in minutes: a whole number from 1 to 30 that
# divides 60 evenly (1, 2, 3, 4, 5, 6, 10, 12, 15, 20 or 30). Applied
# only by the factory install command — changing it means
# re-running the install so the timer unit is re-rendered.
# timer_interval = 1
`

// SeedRepoConfig scaffolds the per-repo factory.toml at the checkout
// root: absent means written, present means left as is — the file is
// the repo owner's, setup never rewrites it.
func SeedRepoConfig(root string) (string, error) {
	path := filepath.Join(root, FactoryTomlName)
	if _, err := os.Stat(path); err == nil {
		return "config: factory.toml already present — left as is", nil
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if err := os.WriteFile(path, []byte(RepoConfigScaffold), 0o644); err != nil {
		return "", err
	}
	return "config: scaffolded factory.toml — every key commented out; uncomment to set", nil
}

// SeedRepoConfigCheck is the read-only --check mirror of SeedRepoConfig
// (#746): absent scaffolds nothing, it only reports what a full pass
// would write.
func SeedRepoConfigCheck(root string) (string, error) {
	path := filepath.Join(root, FactoryTomlName)
	if _, err := os.Stat(path); err == nil {
		return "config: factory.toml already present — left as is", nil
	} else if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return "config: absent (factory.toml) — factory setup would scaffold it (--check)", nil
}

// configKnobPatterns pairs the two assignment regexes the setup #858
// writer needs per knob: an existing real assignment and the scaffold's
// commented example. The key anchors the pattern at the line start, so
// comments (`# provider = ...`) never read as assignments.
var configKnobPatterns = map[string]struct {
	assign, comment *regexp.Regexp
}{
	"provider": {
		regexp.MustCompile(`(?m)^provider\s*=.*$`),
		regexp.MustCompile(`(?m)^# provider\s*=.*$`),
	},
	"model": {
		regexp.MustCompile(`(?m)^model\s*=.*$`),
		regexp.MustCompile(`(?m)^# model\s*=.*$`),
	},
}

// configKnobOrder fixes the write order of the two #858 knobs; the
// scaffold carries the same order.
var configKnobOrder = []string{"provider", "model"}

// ApplyRepoConfigKnobs persists the provider and model knobs (#858)
// into the per-repo factory.toml at the checkout root. A scaffold's
// commented example flips to a real assignment, an existing assignment
// rewrites in place, a file carrying neither gains an appended one;
// a knob already holding exactly the wanted value makes no change, so
// idempotent re-runs stay byte-identical. An absent file starts from
// the scaffold — the setup pass always runs configStep first, so this
// is the belt-and-braces path, not the usual one.
//
// An empty value writes nothing: a knob can never be un-set by a
// rewrite, only by hand-editing the file back to the commented
// example. An unknown provider is refused here the way the parser
// refuses it at drain time — and like the parser, the offending value
// is never echoed: a key mis-pasted into `provider =` must not
// surface in error output. The bool reports whether the file's bytes
// changed.
func ApplyRepoConfigKnobs(root, provider, model string) (bool, error) {
	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider != "" && !SlicesContains(ProviderNames, provider) {
		return false, fmt.Errorf("unknown provider — provider takes %s", strings.Join(ProviderNames, ", "))
	}
	path := filepath.Join(root, FactoryTomlName)
	base, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if os.IsNotExist(err) {
		base = []byte(RepoConfigScaffold)
	}
	text := string(base)
	changed := false
	for _, key := range configKnobOrder {
		wanted := ""
		switch key {
		case "provider":
			wanted = provider
		case "model":
			wanted = model
		}
		if wanted == "" {
			continue
		}
		line := key + ` = ` + strconv.Quote(wanted)
		p := configKnobPatterns[key]
		if got := p.assign.FindString(text); got == line {
			continue // exactly as wanted — nothing to write
		} else if got != "" {
			text = p.assign.ReplaceAllString(text, line)
			changed = true
			continue
		}
		// No assignment yet: flip the scaffold's commented example,
		// appending when the file carries neither form.
		if p.comment.MatchString(text) {
			text = p.comment.ReplaceAllString(text, line)
		} else {
			if !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			text += line + "\n"
		}
		changed = true
	}
	if !changed {
		return false, nil
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// loadRepoConfig probes the per-repo factory.toml under RepoDir,
// folding its values under the env values (env beats file beats the
// built-in default) and recording the per-knob source map. A parse
// failure goes to ConfigErr — the dispatch gates refuse to run — so a
// typo'd key can never silently fall back to its default.
func (e *Env) LoadRepoConfig() {
	path := filepath.Join(e.RepoDir, FactoryTomlName)
	e.ConfigPath = path
	cfg, err := ParseRepoConfig(path)
	if err != nil {
		e.ConfigErr = err
		e.ConfigSources = map[string]string{}
		return
	}
	e.ConfigPresent = cfg != nil
	e.ConfigSources = applyRepoConfig(e, cfg)
	if err := advisorCredentialErr(e); err != nil {
		e.ConfigErr = err
	}
}

// advisorCredentialErr pins the #1239 opt-in posture: with an advisor
// provider configured the credential must resolve exactly like the
// worker's — the standard env var overrides, the key store under the
// advisor provider's name is the default — so an unknown provider or
// a missing-key/shape failure refuses at dispatch with a named error
// and never a silent fallback. The value is resolved only to validate
// it: nothing copies it, prints it or carries it further.
func advisorCredentialErr(e *Env) error {
	advisor := strings.ToLower(strings.TrimSpace(e.Advisor))
	if advisor == "" {
		return nil
	}
	if _, err := ResolveProviderKey(advisor, strings.TrimSpace(e.AdvisorModel)); err != nil {
		return fmt.Errorf("advisor: %v", err)
	}
	return nil
}

// QueueConfig renders the drainer's effective configuration — the v1
// knobs with each one's effective value and its source (default, file,
// env) — the visibility half of the factory.toml contract. Always
// exits 0, like Status; a broken factory.toml is a startup error the
// dispatch gate rejects before any command runs.
func QueueConfig(e *Env) (string, error) {
	b := &strings.Builder{}
	where := e.ConfigPath + ": absent — every knob takes its default (scaffold: factory setup)"
	if e.ConfigPresent {
		where = e.ConfigPath + " (file overrides the defaults; env overrides the file)"
	}
	fmt.Fprintf(b, "queue config: %s\n", where)
	for _, knob := range configKnobs {
		fmt.Fprintf(b, "%-22s %-20s %s\n", knob.fileKey, configValue(e, knob.fileKey), e.ConfigSources[knob.fileKey])
	}
	fmt.Fprintf(b, "%-22s %-20s %s\n", "egress_allow_list", effectiveEgressList(e), egressListSource(e))
	return b.String(), nil
}

// configValue resolves the effective value of one knob for display.
func configValue(e *Env, key string) string {
	switch key {
	case "max_parallel":
		return strconv.Itoa(e.GetEffectiveMaxParallel())
	case "model":
		if strings.TrimSpace(e.Model) == "" {
			return "(opencode default)"
		}
		return e.Model
	case "provider":
		if strings.TrimSpace(e.Provider) == "" {
			return "(none)"
		}
		return e.Provider
	case "advisor":
		// #1239: the opt-in advisor switch reads as disabled while
		// unset — the exact default posture the byte-identical pin
		// rides on.
		if strings.TrimSpace(e.Advisor) == "" {
			return "(disabled)"
		}
		return e.Advisor
	case "advisor_model":
		if strings.TrimSpace(e.AdvisorModel) == "" {
			return "(none)"
		}
		return e.AdvisorModel
	case "advisor_budget_count":
		return strconv.Itoa(e.GetAdvisorBudgetCount())
	case "advisor_budget_cost":
		if c := e.GetAdvisorBudgetCost(); c > 0 {
			return strconv.FormatFloat(c, 'f', -1, 64)
		}
		return "(none)"
	case "advisor_strikes":
		return strconv.Itoa(e.GetAdvisorStrikes())
	case "advisor_redemptions":
		return strconv.Itoa(e.GetAdvisorRedemptions())
	case "signals":
		if strings.TrimSpace(e.Signals) == "" {
			return "conflicts,ci,reviews"
		}
		return strings.TrimSpace(e.Signals)
	case "conflict_max_attempts":
		return strconv.Itoa(e.GetConflictMaxAttempts())
	case "ci_max_attempts":
		return strconv.Itoa(e.GetCiMaxAttempts())
	case "stall_seconds":
		return strconv.Itoa(e.GetStallSeconds())
	case "stall_max_attempts":
		return strconv.Itoa(e.GetStallMaxAttempts())
	case "consult_max":
		return strconv.Itoa(e.GetConsultMax())
	case "timeout_seconds":
		return e.GetTimeoutSeconds()
	case "egress_allow_hosts":
		if strings.TrimSpace(e.EgressAllowHosts) == "" {
			return "(none)"
		}
		return strings.TrimSpace(e.EgressAllowHosts)
	case "image":
		if v := strings.TrimSpace(e.DockerImage); v != "" {
			return v
		}
		return baseImageDisplay(e)
	case "timer_interval":
		return strconv.Itoa(e.GetTimerIntervalMinutes())
	}
	return ""
}

// baseImageDisplay names the session image the docker-mode run uses
// when neither the env nor factory.toml sets one: the literal
// factory-queue-factory:<pin> layer session-run.sh derives from the
// versions.env pin beside the script (#722). The nominal script path
// under RepoDir is the fallback when no QUEUE_DOCKER_SCRIPT override
// or real script exists; an unresolvable pin degrades to the
// (base image) placeholder — the renderer reports, never blocks.
func baseImageDisplay(e *Env) string {
	script, err := SandboxDockerScript(e, e.Sandbox, os.Getenv("QUEUE_DOCKER_SCRIPT"))
	if err != nil {
		script = filepath.Join(e.RepoDir, "docker", "session-run.sh")
	}
	pin, pinErr := SandboxImagePin(script)
	if pinErr != nil {
		return "(base image)"
	}
	return "factory-queue-factory:" + pin
}

// egressListSource names where the entries above the default list come
// from, mirroring the knob row's source vocabulary — per-repo extras
// as "file"/"env", the provider's API host (#860) as "provider".
func egressListSource(e *Env) string {
	source := "default"
	switch e.ConfigSources["egress_allow_hosts"] {
	case "file":
		source = "default + file"
	case "env":
		source = "default + env"
	}
	if ProviderEgressHost(e.Provider) != "" {
		source += " + provider"
	}
	return source
}

// egressDefaultHosts reads the runner's defaults data file beside the
// docker session script sandboxDockerScript resolves to (a
// QUEUE_DOCKER_SCRIPT override relocates the list with the script's
// dir; an unresolved script falls back to the <RepoDir>/docker/ copy).
// The parse mirrors docker/session-run.sh's loader: '#' strips a
// comment anywhere on the line, blanks drop. Any failure — swallowed
// DieError, unreadable file — returns nil: the renderer only ever
// reports visibility, never blocks on the runner's env.
func egressDefaultHosts(e *Env) []string {
	list := filepath.Join(e.RepoDir, "docker", "egress-allow-hosts.txt")
	if script, err := SandboxDockerScript(e, e.Sandbox, os.Getenv("QUEUE_DOCKER_SCRIPT")); err == nil {
		list = filepath.Join(filepath.Dir(script), "egress-allow-hosts.txt")
	}
	body, err := os.ReadFile(list)
	if err != nil {
		return nil
	}
	hosts := []string{}
	for _, line := range strings.Split(string(body), "\n") {
		if cut := strings.Index(line, "#"); cut >= 0 {
			line = line[:cut]
		}
		if line = strings.TrimSpace(line); line != "" {
			hosts = append(hosts, line)
		}
	}
	return hosts
}

// effectiveEgressList renders the allow-list the fence enforces: the
// shared defaults plus the per-repo extras, additive only, plus the
// selected provider's API host (#860) last — the same order
// session-run.sh assembles: defaults, extras, provider host. When the
// defaults file cannot be read the row leads with the not-found note
// and still keeps whatever extras the env or the file contribute, so
// the value and its source cannot disagree — the renderer reports,
// never blocks.
func effectiveEgressList(e *Env) string {
	hosts := []string{}
	if defaults := egressDefaultHosts(e); defaults == nil {
		hosts = append(hosts, "(docker/egress-allow-hosts.txt not found)")
	} else {
		hosts = append(hosts, defaults...)
	}
	if extras := strings.TrimSpace(e.EgressAllowHosts); extras != "" {
		for _, tok := range strings.Split(extras, ",") {
			if tok = strings.TrimSpace(tok); tok != "" {
				hosts = append(hosts, tok)
			}
		}
	}
	if host := ProviderEgressHost(e.Provider); host != "" {
		hosts = append(hosts, host)
	}
	return strings.Join(hosts, ",")
}

// Value returns the value for key, empty when unset; the exported
// read path for queue-side knob consumers (#1183).
func (c *repoConfig) Value(key string) string { return c.values[key] }
