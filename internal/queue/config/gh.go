package config

import (
	"fmt"
	"github.com/mlhamel/factory/internal/ghapp"
	"strings"
	"time"
)

// GhTokenTTL is how long a minted GitHub App installation token is
// trusted before the next gh call mints a fresh one: upstream
// installation tokens live an hour, and --watch reuses one Env
// across renders, so the refresh lands well inside that hour (#881).
const GhTokenTTL = 55 * time.Minute

// GhAccessToken returns the Env's cached installation token, minting
// one through the token helper on first use and again once
// GhTokenTTL lapses. The fill runs under ghTokenMu so the concurrent
// gh callers (the list row pool) share one mint instead of racing
// their own.
func (e *Env) GhAccessToken() (string, error) {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	if e.ghToken != "" && time.Since(e.ghTokenAt) < GhTokenTTL {
		return e.ghToken, nil
	}
	return e.ghMintTokenLocked()
}

// GhRefreshToken discards the cached token and mints a fresh one:
// ghRun's forced refresh when gh rejects the cached token as bad.
func (e *Env) GhRefreshToken() (string, error) {
	e.ghTokenMu.Lock()
	defer e.ghTokenMu.Unlock()
	e.ghToken = ""
	return e.ghMintTokenLocked()
}

// ghMintTokenLocked mints one installation token; the caller holds
// ghTokenMu. The mint is repo-scoped whenever a slug is resolvable
// (the configured Repo, then the repo dir's origin remote), plain
// token when none is. The mint's stdout is the token: it is
// trimmed and stored, never logged, traced, or printed; a mint that
// printed nothing is an error (an empty credential would silently
// push gh onto ambient auth), and a failed mint is never cached. A
// failed mint is wrapped in GhMintError so Setup's call sites can tell
// the mint apart from gh errors raised by the same call.
//
// #891: the mint has two legs, exactly one per call. A TokenBin that
// names an executable helper (standard location or explicit override)
// runs that helper. Anything else — the resolver's no-helper result,
// with no repo checkout consulted — mints through the built-in ghapp
// implementation in process: no helper binary, no token crossing a
// pipe; a failed ambient mint flattens to one single-line error
// keeping the verbatim "ghapp: ERROR: " text (appMintInProc's
// contract).
func (e *Env) ghMintTokenLocked() (string, error) {
	mintArgs := []string{"token"}
	if e.Repo != "" || e.RepoDir != "" {
		if slug, ok := RepoSlug(e); ok {
			mintArgs = append(mintArgs, "--repo", slug)
		}
	}
	started := time.Now()
	// #1218: the limiter hold precedes any helper invocation — the
	// mint is the API spend, and a red window's refusals are already
	// known; the gate's refusal keeps the die vocabulary the
	// classifications key on.
	if err := limiterGate(e, started); err != nil {
		e.trace.tokenMint(mintArgs, started, err)
		return "", err
	}
	var out string
	var err error
	if Executable(e.TokenBin) {
		out, err = RunOut(e.TokenBin, mintArgs...)
	} else {
		stdout, stderr, code := ghapp.Run(mintArgs, ghapp.Options{})
		if code != 0 {
			err = fmt.Errorf("%s", strings.TrimRight(strings.ReplaceAll(stderr, "\n", " "), " "))
		} else {
			out = strings.TrimRight(stdout, "\n")
		}
	}
	token := ""
	if err == nil {
		if token = strings.TrimSpace(out); token == "" {
			err = fmt.Errorf("no token printed by %s", e.TokenBin)
		}
	}
	if err != nil {
		err = &GhMintError{err: WithStderr(err)}
	}
	e.trace.tokenMint(mintArgs, started, err)
	if err != nil {
		// #1218: a 403 die names the reset — record the hold, clear
		// it on success; both best-effort, the mint's own result
		// unchanged.
		limiterMintNote(e, err)
		return "", err
	}
	limiterMintNote(e, nil)
	e.ghToken = token
	e.ghTokenAt = time.Now()
	return e.ghToken, nil
}

// GhMintError marks a failure from the GitHub App token mint itself —
// the helper died or printed nothing — as distinct from errors raised
// by the gh call behind the same GhApp result. Setup's probe and label
// step key on it (#881): a helper refusal belongs to
// credentialPreflight's classification (#779/#746), never to that
// stage's own hard abort. Detection is errors.As, never matching on
// the helper's die text; Error() delegates byte-identical to the
// wrapped error, so classification keyed on the withStderr'd message
// keeps working.
type GhMintError struct{ err error }

func (e *GhMintError) Error() string { return e.err.Error() }
func (e *GhMintError) Unwrap() error { return e.err }

func RepoSlug(e *Env) (string, bool) {
	if e.Repo != "" {
		return e.Repo, true
	}
	url := Query("git", "-C", e.RepoDir, "remote", "get-url", "origin")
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
