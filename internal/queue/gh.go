package queue

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/ghapp"
)

const ghArtifactMin = "2.103.0"

const jqLinkedPr = `.[0] as $pr | if $pr == null then empty else [($pr.url // ""), ($pr.state // ""), ($pr.createdAt // ""), ($pr.mergedAt // "")] | .[] end`

func jqBrokenAt(label string) string {
	return `[.[] | select(.event == "labeled" and .label.name == ` + strconv.Quote(label) + `) | .created_at] | last // empty`
}

func GhApp(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := ghRun(e, false, args...)
	e.trace.ghLog(args, started, err)
	return out, err
}

func GhQuery(e *Env, args ...string) string {
	out, _ := GhApp(e, args...)
	return out
}

func ghAppCombined(e *Env, args ...string) (string, error) {
	started := time.Now()
	out, err := ghRun(e, true, args...)
	e.trace.ghLog(args, started, err)
	return out, err
}

// ghTokenTTL is how long a minted GitHub App installation token is
// trusted before the next gh call mints a fresh one: upstream
// installation tokens live an hour, and --watch reuses one Env
// across renders, so the refresh lands well inside that hour (#881).
const ghTokenTTL = 55 * time.Minute

// ghRun is the gh dispatcher behind GhApp and ghAppCombined: it
// serves the call from the Env's cached installation token instead
// of re-minting through gh-app-token on every invocation (#881). A
// failed mint comes back before any gh spawn — a call can never run
// on ambient or empty credentials. A 401-class rejection voids the
// cached token: one forced re-mint, then the call retries once.
func ghRun(e *Env, combined bool, args ...string) (string, error) {
	token, err := e.ghAccessToken()
	if err != nil {
		return "", err
	}
	out, err := ghSpawn(combined, token, args...)
	if err != nil && ghAuthFailure(combined, out, err) {
		token, err = e.ghRefreshToken()
		if err != nil {
			return "", err
		}
		out, err = ghSpawn(combined, token, args...)
	}
	return out, err
}

// ghSpawn runs gh once with the minted token in GH_TOKEN. The plain
// stream attaches gh's stderr to the error (withStderr — the GhApp
// contract); the combined stream already carries it in out.
func ghSpawn(combined bool, token string, args ...string) (string, error) {
	env := ghChildEnv(token)
	if combined {
		return runCombinedEnv(env, "gh", args...)
	}
	out, err := runOutEnv(env, "gh", args...)
	if err != nil {
		err = withStderr(err)
	}
	return out, err
}

// ghChildEnv builds gh's spawn env: the ambient env minus its own
// token variables (an inherited GH_TOKEN would answer gh's
// credential lookup first — the ambient fallback the mint exists to
// replace) plus GH_TOKEN pointing at the minted token.
func ghChildEnv(token string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch name {
		case "GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GH_TOKEN="+token)
}

// ghAuthFailure reports whether a failed gh call rejected the token
// itself — the 401 class, where re-minting can help. Missing
// permissions and rate limits answer 403: a re-mint does not change
// them, and retrying a rejected call would hammer the API. The
// combined stream lands gh's message in out; the plain stream has it
// folded into err by withStderr.
func ghAuthFailure(combined bool, out string, err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if combined {
		msg += "\n" + out
	}
	return strings.Contains(msg, "Bad credentials") || strings.Contains(msg, "HTTP 401")
}

// ghAccessToken returns the Env's cached installation token, minting
// one through the token helper on first use and again once
// ghTokenTTL lapses. The fill runs under ghTokenMu so the concurrent
// gh callers (the list row pool) share one mint instead of racing
// their own.
func (e *Env) ghAccessToken() (string, error) {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	if e.ghToken != "" && time.Since(e.ghTokenAt) < ghTokenTTL {
		return e.ghToken, nil
	}
	return e.ghMintTokenLocked()
}

// ghRefreshToken discards the cached token and mints a fresh one:
// ghRun's forced refresh when gh rejects the cached token as bad.
func (e *Env) ghRefreshToken() (string, error) {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	e.ghToken = ""
	return e.ghMintTokenLocked()
}

// ghMintTokenLocked runs the token helper once; the caller holds
// ghTokenMu. The mint is repo-scoped whenever a slug is resolvable
// (the configured Repo, then the repo dir's origin remote), plain
// token when none is. The helper's stdout is the token: it is
// trimmed and stored, never logged, traced, or printed; a mint that
// printed nothing is an error (an empty credential would silently
// push gh onto ambient auth), and a failed mint is never cached. A
// failed mint is wrapped in ghMintError so Setup's call sites can tell
// the mint apart from gh errors raised by the same call.
func (e *Env) ghMintTokenLocked() (string, error) {
	mintArgs := []string{"token"}
	if e.Repo != "" || e.RepoDir != "" {
		if slug, ok := RepoSlug(e); ok {
			mintArgs = append(mintArgs, "--repo", slug)
		}
	}
	started := time.Now()
	token, err := e.ghMintRun(mintArgs)
	if err != nil {
		err = &ghMintError{err: err}
	}
	e.trace.tokenMint(mintArgs, started, err)
	if err != nil {
		return "", err
	}
	e.ghToken = token
	e.ghTokenAt = time.Now()
	return e.ghToken, nil
}

// ghMintRun is the single mint under ghMintTokenLocked's caching and
// tracing: the external helper when one is installed (foreign helpers
// included — they mint, factory never overrides them), else the
// built-in ghapp implementation at the ambient resolution (#890 — a
// release binary with no checkout keeps minting, no symlink needed).
// A helper that exists but fails is never silently retried through the
// built-in helper: one leg, one error. The token rides the return, is
// never logged, and an empty-but-successful mint is an error in both
// legs (an empty credential would silently push gh onto ambient auth).
func (e *Env) ghMintRun(mintArgs []string) (string, error) {
	if executable(e.TokenBin) {
		out, err := runOut(e.TokenBin, mintArgs...)
		if err != nil {
			return "", withStderr(err)
		}
		token := strings.TrimSpace(out)
		if token == "" {
			return "", fmt.Errorf("no token printed by %s", e.TokenBin)
		}
		return token, nil
	}
	stdout, stderr, code := ghapp.Run(mintArgs, ghapp.Options{})
	if code != 0 {
		return "", fmt.Errorf("%s", strings.TrimRight(strings.ReplaceAll(stderr, "\n", " "), " "))
	}
	token := strings.TrimSpace(stdout)
	if token == "" {
		return "", fmt.Errorf("no token printed by the built-in gh-app helper")
	}
	return token, nil
}

// appHelperReady reports whether the GitHub App mint has a working
// leg: the external helper binary (~/.local/bin/gh-app-token, foreign
// installs included) or the built-in ghapp implementation resolving
// the env-or-conf pair (#890). The prerequisite gates — checkGhPrereqs,
// the status rows, clean's gh checks and setup's preflight — key on
// this pair verdict instead of the symlink's existence alone.
func (e *Env) appHelperReady() bool {
	return executable(e.TokenBin) || ghapp.BuiltInReady()
}

// ghMintError marks a failure from the GitHub App token mint itself —
// the helper died or printed nothing — as distinct from errors raised
// by the gh call behind the same GhApp result. Setup's probe and label
// step key on it (#881): a helper refusal belongs to
// credentialPreflight's classification (#779/#746), never to that
// stage's own hard abort. Detection is errors.As, never matching on
// the helper's die text; Error() delegates byte-identical to the
// wrapped error, so classification keyed on the withStderr'd message
// keeps working.
type ghMintError struct{ err error }

func (e *ghMintError) Error() string { return e.err.Error() }
func (e *ghMintError) Unwrap() error { return e.err }

func checkPrereqs(e *Env) error {
	if !lookPath("opencode") {
		return errors.New("opencode not installed — re-run: opencode/install.sh")
	}
	return checkGhPrereqs(e, "issue artifacts need")
}

// checkGhPrereqs is the GitHub-side half of checkPrereqs: what the
// verbs that only talk to GitHub (resume) need, no opencode required.
func checkGhPrereqs(e *Env, what string) error {
	if !lookPath("gh") {
		return errors.New("gh not installed — install it, then re-run: make gh-app-install")
	}
	ghVer := ghVersion()
	if versionBefore(ghVer, ghArtifactMin) {
		shown := ghVer
		if shown == "" {
			shown = "unknown"
		}
		return fmt.Errorf("gh %s is too old — %s gh >= %s; upgrade gh, then re-run: make gh-app-install", shown, what, ghArtifactMin)
	}
	if !e.appHelperReady() {
		return fmt.Errorf("GitHub App helper not found — re-run: make gh-app-install")
	}
	return nil
}

// CheckGhPrereqs is the exported checkGhPrereqs for other packages'
// GitHub-only verbs, like triage install; what fills the error's needs
// clause, e.g. "triage install needs".
func CheckGhPrereqs(e *Env, what string) error {
	return checkGhPrereqs(e, what)
}

func ghVersion() string {
	out, _ := runOutEnv(ghProbeEnv(), "gh", "--version")
	firstLine, _, _ := strings.Cut(out, "\n")
	fields := strings.Fields(firstLine)
	if len(fields) >= 3 {
		return fields[2]
	}
	return ""
}

// ghProbeEnv pins a throwaway home for the stateless gh --version
// probe: real gh writes gh state (a device-id) on every invocation,
// and with HOME unset and XDG_STATE_HOME set-but-empty its XDG
// defaults resolve CWD-relative — a full test run then leaves
// .local/state/gh/device-id inside the package dir (#374). --version
// needs no gh state (unwritable or missing probe state changes
// nothing on stdout), so HOME and the XDG homes all point at one
// throwaway dir under os.TempDir(); gh creates whatever tree it
// wants there. Other gh spawns (ghRun's child) keep the inherited
// env minus its own token variables — the minted token rides in on
// GH_TOKEN.
func ghProbeEnv() []string {
	probe := filepath.Join(os.TempDir(), "factory-gh-probe")
	_ = os.MkdirAll(probe, 0o700)
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		switch name {
		case "HOME", "XDG_STATE_HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME":
			continue
		}
		env = append(env, kv)
	}
	return append(env,
		"HOME="+probe,
		"XDG_STATE_HOME="+filepath.Join(probe, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(probe, "config"),
		"XDG_DATA_HOME="+filepath.Join(probe, "data"),
	)
}

func versionBefore(a, b string) bool {
	return compareVersion(a, b) < 0
}

func compareVersion(a, b string) int {
	as := strings.Split(a, ".")
	bs := strings.Split(b, ".")
	n := len(as)
	if len(bs) > n {
		n = len(bs)
	}
	for i := 0; i < n; i++ {
		av, bv := "", ""
		if i < len(as) {
			av = as[i]
		}
		if i < len(bs) {
			bv = bs[i]
		}
		if av == bv {
			continue
		}
		ai, aOK := strconv.Atoi(av)
		bi, bOK := strconv.Atoi(bv)
		if aOK == nil && bOK == nil {
			if ai != bi {
				return int(sign(ai - bi))
			}
			continue
		}
		return strings.Compare(av, bv)
	}
	return 0
}

func sign(v int) int {
	if v < 0 {
		return -1
	}
	if v > 0 {
		return 1
	}
	return 0
}

func RepoSlug(e *Env) (string, bool) {
	if e.Repo != "" {
		return e.Repo, true
	}
	url := query("git", "-C", e.RepoDir, "remote", "get-url", "origin")
	rest := ""
	switch {
	case strings.HasPrefix(url, "https://github.com/"):
		rest = url[len("https://github.com/"):]
	case strings.HasPrefix(url, "git@github.com:"):
		rest = url[len("git@github.com:"):]
	default:
		return "", false
	}
	rest = strings.TrimSuffix(rest, ".git")
	if !strings.Contains(rest, "/") {
		return "", false
	}
	return rest, true
}
