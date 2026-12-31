// The #880 GitHub App credentials stage: factory setup gains one stage
// with three shapes. --check reports the credential state read-only. An
// interactive run skips to verification when the pair already resolves
// (no second app), else walks the manifest flow — a one-shot localhost
// listener on a random port serves the auto-submit page whose form
// POSTs the manifest to github.com (webhook registered but inert, redirect to the
// listener), catches the ?code=&state= callback or a manually pasted
// code, converts once (one POST per code, loud non-201), and writes
// conf + PEM 0600 where the existing readers pick them up unchanged.
// A headless/non-interactive run prints the manual instructions
// instead of prompting, never hanging on the listener. The App ID and
// the PEM body never ride a report line, and a wrong manual pair is
// rejected before any file is written (JWT round trip through the
// built-in ghapp implementation, shape check as the fallback).
package setup

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/ghapp"
	"github.com/mlhamel/factory/internal/spinner"
)

// appManifestURL is the GitHub page the auto-submit form targets: the
// manifest parameter creates the App without the user editing any
// field beyond confirmation.
const appManifestURL = "https://github.com/settings/apps/new"

// The manifest-flow knob set hangs on package vars so in-package tests
// can point the conversions POST at an httptest server, shrink the
// listener deadline and the verification pacing: setupAPIBase is the
// GitHub API root the conversions call hits, appVerifyAttempts bounds
// the interactive install-wait loop and appListenerDeadline the
// callback wait.
var (
	setupAPIBase        = "https://api.github.com"
	appVerifyAttempts   = 6
	appListenerDeadline = 10 * time.Minute
)

// setupOpenBrowser opens the manifest page on the user's machine —
// best effort, because the URL is printed regardless (a headless or
// Windows-style host without an opener still shows it for a
// copy-paste open). Tests swap this hook to record the URL instead.
var setupOpenBrowser = func(page string) error {
	last := fmt.Errorf("no browser opener found")
	for _, opener := range []string{"xdg-open", "open"} {
		if p, err := exec.LookPath(opener); err == nil {
			return exec.Command(p, page).Start()
		}
	}
	return last
}

// appMissingStep is the consolidated-report row for a pass that ended
// without credentials on record: the state is an action, the fix is
// one line — the detail line carries the step-by-step instructions.
var appMissingStep = setupStep{"github-app", setupActionRequired,
	"record the App id and private key where the token helper reads them, then re-run factory setup"}

// githubAppSetupStage is the stage itself: with resolving credentials
// it verifies them by minting (idempotency — no second app, #880);
// with no credentials the shapes branch — --check reports read-only, a
// non-interactive pass prints the manual instructions and stops, and
// an interactive pass runs the manifest flow with the manual fallback
// leg. A true stop hands the pass an early report: nothing downstream
// needs the token yet, and the reach fail-fast must not run before the
// pair exists.
func githubAppSetupStage(e *Env, repo string, opts SetupOptions, sp *spinner.Spinner) (string, setupStep, bool, error) {
	id, keyPath, haveKey := appCredentialsResolve()
	switch {
	case id != "":
		// Idempotency first: the App id is on record — verify by
		// minting, never prompt for or create a second app. The
		// built-in leg signs the mint itself, so the key file is
		// the mint's own input: a missing or unreadable key cannot
		// mint, and the die classifies below — in write mode the
		// pair-fix row stops the pass (the id is on record, no
		// downstream shape can rescue it); --check keeps today's
		// unresolved drop-through.
		return appVerifyStage(e, repo, opts, sp, id, keyPath)
	case (haveKey || appKeyArtifact(keyPath)) && (opts.Check || !setupPromptsAllowed()):
		// A key with no id the queue can resolve still probes: the
		// mint runs with just the key pinned and dies before any
		// API call (an unreadable path — a directory, a socket —
		// dies the same way). Under --check the row degrades to
		// the unresolved drop-through; in a non-interactive run it
		// renders as the pair-fix report row and, the id being
		// unknown, stop stays false — the pass reaches its final
		// say. An absent key path stays the missing shape below.
		return appVerifyStage(e, repo, opts, sp, "", keyPath)
	case opts.Check || !setupPromptsAllowed():
		// Read-only shapes: report the gap with the manual
		// instructions and stop the pass — no prompt, no listener, no
		// browser, no file writes.
		return appManualInstructions(e, id, haveKey), appMissingStep, true, nil
	case haveKey:
		// A private key is on record but the id is unknown: completing
		// the existing pair is the manual leg — registering a fresh
		// App would orphan the key.
		return appManualPairStage(e, repo, sp, "github-app: a private key is on record but the App id is unknown — finish the pair manually:")
	case id != "":
		// The id is on record but the key is missing: same manual leg,
		// again never a second app.
		return appManualPairStage(e, repo, sp, "github-app: the App id is on record but the private key is missing — finish the pair manually:")
	}
	return appInteractiveStage(e, repo, sp)
}

// appCredentialsResolve mirrors the token helper's own resolution: the
// App id comes from the environment or the helper's conf fallback, the
// key from the file the helper signs with (GITHUB_APP_KEY_FILE then
// the config path — appKeyPath owns that precedence). Reading the key
// file's bytes is fine here: the hygiene rule is that they never print
// or persist anywhere new. The raw GITHUB_APP_KEY variable alone is
// not a resolvable pair — the helper signs from a file.
func appCredentialsResolve() (id, keyPath string, haveKey bool) {
	id = strings.TrimSpace(os.Getenv("GITHUB_APP_ID"))
	if id == "" {
		id = appConfID(config.AppConfPath())
	}
	keyPath = appKeyPath()
	data, err := os.ReadFile(keyPath)
	if err != nil || strings.TrimSpace(string(data)) == "" {
		return id, keyPath, false
	}
	return id, keyPath, true
}

// appKeyArtifact reports whether the key path exists on disk as any
// artifact — a directory, a socket, whatever Stat finds (stat only,
// never opening the key). The stage's missing shape needs the path
// absent, not merely non-regular: a present but unreadable path joins
// the resolvable-key leg, the built-in mint dies reading it before
// any API call, and the finding renders as a report row — the id
// being unknown, the pass reaches its final say instead of stopping
// mid-flight.
func appKeyArtifact(keyPath string) bool {
	_, err := os.Stat(keyPath)
	return err == nil
}

// appConfID reads the GITHUB_APP_ID line out of the conf file, quotes
// trimmed — the value the token helper would read back.
func appConfID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "GITHUB_APP_ID="); ok {
			return strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return ""
}

// appConfRecordLine appends one KEY=VALUE line to the conf file unless
// an identical line is already on record (per-line trimmed compare).
// It never rewrites or drops the other lines, and keeps the file
// readable with the writeTightened 0700/0600 bar.
func appConfRecordLine(path, line string) error {
	data, err := os.ReadFile(path)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("cannot read %s: %v", path, err)
	}
	if exists {
		for _, have := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(have) == line {
				return nil
			}
		}
	}
	var out []byte
	if exists {
		out = []byte(string(data) + line + "\n")
	} else {
		out = []byte(line + "\n")
	}
	return writeTightened(path, out)
}

// appRecoverSlug reads the App's real slug straight off GET /app with
// an App JWT minted from the pair — the identity the conversion
// response would have carried had the App been created through the
// manifest flow. The API root follows the mint probe's resolution (env
// GITHUB_API, else the setup base), so the stub tests redirect both
// legs with the one server.
func appRecoverSlug(id, keyPath string) (string, error) {
	base := os.Getenv("GITHUB_API")
	if base == "" {
		base = setupAPIBase
	}
	return ghapp.AppSlug(id, keyPath, base)
}

// appMintInProc mints through the built-in ghapp implementation (the
// core port of the four gh-app helper modes), in process: no
// checkout, no symlinked helper, no token crossing a pipe. The closure
// pins the exact pair being probed — never the ambient resolution —
// while every other variable (the GITHUB_API root included) falls
// through to the ambient environment, so tests redirect the API with a
// plain env var. A failed mint
// flattens the helper's die lines into one single-line error keeping
// the verbatim "ghapp: ERROR: " text — the classification sites
// contains-grep those messages.
func appMintInProc(id, keyPath string, args ...string) (string, error) {
	stdout, stderr, code := ghapp.Run(args, ghapp.Options{
		Environ: func(name string) (string, bool) {
			switch name {
			case "GITHUB_APP_ID":
				return id, true
			case "GITHUB_APP_KEY_FILE":
				return keyPath, true
			}
			return os.LookupEnv(name)
		},
	})
	if code != 0 {
		return "", fmt.Errorf("%s", strings.TrimRight(strings.ReplaceAll(stderr, "\n", " "), " "))
	}
	return strings.TrimRight(stdout, "\n"), nil
}

// appMintAmbient is appMintInProc with no pair to pin: the built-in
// mint runs on the ambient resolution — environment variables, else
// the conf/key fallback files read from disk — the fallback shape of
// appProbeMint when no executable external helper is on record.
func appMintAmbient(args ...string) (string, error) {
	stdout, stderr, code := ghapp.Run(args, ghapp.Options{})
	if code != 0 {
		return "", fmt.Errorf("%s", strings.TrimRight(strings.ReplaceAll(stderr, "\n", " "), " "))
	}
	return strings.TrimRight(stdout, "\n"), nil
}

// appProbeMint is appInstallationLine's one mint: the external helper
// when one is installed, else the built-in implementation (#890 — a
// release binary with no checkout must still probe and report the
// installation state). One leg per call, same as the runtime mint.
func appProbeMint(e *Env, args ...string) (string, error) {
	if config.Executable(e.TokenBin) {
		return config.RunOut(e.TokenBin, args...)
	}
	return appMintAmbient(args...)
}

// appSlugBackfill reconciles the bot identity the queue addresses the
// App with against the App's real slug: a pair recorded by hand (or
// created under someone else's account) carries no QUEUE_BOT_USER
// conf line, and without one the runtime falls back to the
// proposed-name default — wrong the moment the actual App name (hence
// the <slug>[bot] login) differs. The slug is read straight from GET
// /app with an App JWT (no installation needed) and recorded as a
// conf line; the returned slug re-addresses e.BotUser for the rest of
// the run. Skips: --check (read-only must mean read-only), a leg with
// no id or key, an explicit QUEUE_BOT_USER environment (the operator's
// say outweighs a derived one), and a conf that already names a bot
// user. Refusals are hints, never failures — the pair's own
// verification decides the pass.
func appSlugBackfill(opts SetupOptions, sp *spinner.Spinner, id, keyPath string) string {
	if opts.Check || id == "" || keyPath == "" {
		return ""
	}
	if v, ok := os.LookupEnv("QUEUE_BOT_USER"); ok && v != "" {
		return ""
	}
	if config.AppConfBotUser(config.AppConfPath()) != "" {
		return ""
	}
	slug, err := appRecoverSlug(id, keyPath)
	if err != nil {
		sp.Pause()
		fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: could not recover the App slug (%v) — if this App's bot login is not %s, set QUEUE_BOT_USER=<app slug>[bot] by hand\n", err, config.DefaultBotUser), setupPromptErr))
		sp.Resume()
		return ""
	}
	line := "QUEUE_BOT_USER=" + slug + "[bot]"
	if err := appConfRecordLine(config.AppConfPath(), line); err != nil {
		sp.Pause()
		fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: could not record %s in %s (%v) — set QUEUE_BOT_USER=<app slug>[bot] by hand\n", line, config.AppConfPath(), err), setupPromptErr))
		sp.Resume()
		return ""
	}
	return slug
}

// appVerifyStage proves a resolving pair by minting a repo-scoped
// installation token (the same one-mint-walks-the-chain probe the
// preflight uses): success is the verified row, the not-installed dies
// classify as the installation action and — on an interactive run —
// hand over to the reinstall wait, any other failure (unreadable key,
// non-numeric id, network) is a pair problem the waiting cannot fix.
// --check preserves today's drop-through: a broken pair keeps flowing
// into the reach fail-fast and its literal, write mode stops the pass
// early with the classified fix instead. Before the probe the stage
// backfills a missing bot-identity conf line from the App's real slug
// (appSlugBackfill — itself --check-gated, so a check run still writes
// nothing).
func appVerifyStage(e *Env, repo string, opts SetupOptions, sp *spinner.Spinner, id, keyPath string) (string, setupStep, bool, error) {
	if slug := appSlugBackfill(opts, sp, id, keyPath); slug != "" {
		e.BotUser = slug + "[bot]"
	}
	// A limiter record that already holds answers the quota question
	// before the probe mints (#1259): the mint is the API spend, and
	// the hold says the refusal is already known (#1218) — render the
	// waiting row without touching the API. Retries under the hold
	// spend no quota; the record clears at the first successful mint
	// after the reset, so re-running setup is an optional
	// confirmation, never an action.
	if hold, note := config.LimiterHoldNote(e); hold {
		action := appRateLimitAction(strings.TrimPrefix(note, "quota resets at "), time.Now())
		return fmt.Sprintf("github-app: the %s mint is rate limited (installation quota exhausted) — %s", repo, action),
			setupStep{"github-app", setupWaiting, action}, id != "", nil
	}
	_, err := appMintInProc(id, keyPath, "token", "--repo", repo)
	if err == nil {
		return fmt.Sprintf("github-app: credentials verified (repo-scoped token minted for %s)", repo),
			setupStep{"github-app", setupVerified, ""}, false, nil
	}
	msg := err.Error()
	if opts.Check {
		// Today's literal drop-through: the fail-fast below surfaces
		// the reach failure with its message, this row never renders.
		return fmt.Sprintf("github-app: unresolved — mint probe failed: %s", msg),
			setupStep{"github-app", setupActionRequired, msg}, false, nil
	}
	if reset, limited := config.AppRateLimited(msg); limited {
		// The quota is exhausted, the pair and the installation are
		// fine: no installation URL and no install wait fixes it, the
		// action is waiting out the window (classified first — the 403
		// shares the refusal's status). The fold renders waiting
		// (#1259): nothing for a human to fix, the limiter drops the
		// hold itself.
		action := appRateLimitAction(reset, time.Now())
		return fmt.Sprintf("github-app: the %s mint is rate limited (installation quota exhausted) — %s", repo, action),
			setupStep{"github-app", setupWaiting, action}, id != "", nil
	}
	if strings.Contains(msg, "App is not installed for") || strings.Contains(msg, "token cannot reach") {
		if setupPromptsAllowed() {
			return appInstallWait(e, repo, id, keyPath, sp,
				fmt.Sprintf("github-app: credentials verified (repo-scoped token minted for %s)", repo),
				setupStep{"github-app", setupVerified, ""})
		}
		return fmt.Sprintf("github-app: the App is not installed on %s — open %s and install the App for this repo", repo, appInstallURL(e)),
			setupStep{"github-app", setupActionRequired, "check the installation for this repo, then re-run factory setup"}, id != "", nil
	}
	return fmt.Sprintf("github-app: the recorded pair does not mint — %s", msg),
		setupStep{"github-app", setupActionRequired,
			fmt.Sprintf("fix the App id in %s and the private key at %s, then re-run factory setup", config.AppConfPath(), appKeyPath())}, id != "", nil
}

// appInstallWait is the bounded "install it, then press Enter" loop:
// the pair is fine, the installation is not, and reinstalling is the
// user's action. Each round prints the installation URL, the
// least-privilege install steps (only this repository — never All
// repositories), waits for an Enter, and re-mints. An installation
// awaiting the organization-owner's approval stays resumable: nothing
// recorded expires, so approving on the App's page and pressing Enter
// (or re-running setup) continues the pass. The
// attempts knob bounds the loop — a --check run never reaches it (no
// prompts in a check) and a non-interactive pass takes the action
// row instead. The minted token is dropped unprinted, as everywhere.
func appInstallWait(e *Env, repo, id, keyPath string, sp *spinner.Spinner, okLine string, okStep setupStep) (string, setupStep, bool, error) {
	owner := repo
	if i := strings.Index(owner, "/"); i > 0 {
		owner = owner[:i]
	}
	for n := 2; ; n++ {
		sp.Pause()
		fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf(`github-app: the boiler is cold — the App is not installed for %s yet. Fit it, then press Enter to re-pressurize (%d of %d tries left):
  1. open %s
  2. when the page asks which account or organization, choose %s
  3. Repository access → only select repositories (never All repositories)
  4. Select repositories → %s, then press Install/Configure
  5. return to the forge and press Enter
`, repo, appVerifyAttempts+1-n, appVerifyAttempts, appInstallURL(e), owner, repo), setupPromptAsk))
		_, _ = readPromptLine(setupStdin)
		sp.Resume()
		_, err := appMintInProc(id, keyPath, "token", "--repo", repo)
		if err == nil {
			return okLine, okStep, false, nil
		}
		if n >= appVerifyAttempts {
			break
		}
	}
	return fmt.Sprintf("github-app: still not installed after %d tries — open %s and install the App for this repo, then re-run factory setup",
			appVerifyAttempts, appInstallURL(e)),
		setupStep{"github-app", setupActionRequired, "install the App for this repo, then re-run factory setup"}, true, nil
}

// appManualInstructions is the read-only shape's text: how to create
// and record the pair by hand, triage-install style (numbered, every
// command copy-pasteable, no placeholder resolved from a secret). A
// half-resolved pair (only the id) gets the key-focused variant —
// nothing the id instruction would have clobbered.
func appManualInstructions(e *Env, id string, haveKey bool) string {
	conf, key := config.AppConfPath(), appKeyPath()
	switch {
	case id != "" && !haveKey:
		return fmt.Sprintf(`github-app: the App id is on record but the private key is missing — record the key:
  1. on the App's settings page (Developer settings) press Generate a private key
  2. install -m 600 /dev/null %s   # then copy or paste the downloaded .pem into it
  3. re-run factory setup, which verifies the pair by minting`, key)
	case haveKey && id == "":
		return fmt.Sprintf(`github-app: the private key is on record but the App id is not — record the id:
  1. read the App id from github.com/settings/apps (Developer settings, About)
  2. printf 'GITHUB_APP_ID=<app id>\n' > %s && chmod 600 %s
  3. re-run factory setup, which verifies the pair by minting`, conf, conf)
	default:
		return fmt.Sprintf(`github-app: no credentials yet — create the App manually:
  1. register the App at %s (repository permissions: contents write, pull requests write, checks read, statuses read; webhook: this repo's URL, uncheck Active — the App polls)
  2. on the App's settings page press Generate a private key and note the App id
  3. install the App for this repo: open %s
     - choose this account or organization, then Repository access → only select repositories (never All repositories) and select this repo
     - on an organization-owned repo, an owner may have to approve the request on the App's settings page — installation access does not expire, so approve and re-run
  4. printf 'GITHUB_APP_ID=<app id>\n' > %s && chmod 600 %s
     install -m 600 /dev/null %s   # then copy or paste the downloaded .pem into it
  5. re-run factory setup, which verifies the pair by minting`,
			appManifestURL, appInstallURL(e), conf, conf, key)
	}
}

// appInteractiveStage is the write shape: the manifest flow with the
// manual fallback leg, then the shared record-and-verify finish.
func appInteractiveStage(e *Env, repo string, sp *spinner.Spinner) (string, setupStep, bool, error) {
	sp.Pause()
	defer sp.Resume()
	id, slug, keyPEM, err := appManifestFlow(repo)
	if err != nil {
		// The browser flow did not land a pair — deadline, refused
		// conversion, no callback at all. Nothing was recorded: the
		// manual leg completes the pass from the App's settings page.
		manualID, manualPEM, legErr := appManualLeg(
			fmt.Sprintf("github-app: the browser flow did not land (%v) — finish the pair manually:", err))
		if legErr != nil {
			return fmt.Sprintf("github-app: no pair recorded — %v", legErr),
				setupStep{"github-app", setupActionRequired, "create the App and record the pair by hand, then re-run factory setup"}, true, nil
		}
		id, keyPEM = manualID, manualPEM
		slug = ""
	}
	return appFinishFresh(e, repo, id, slug, keyPEM, sp)
}

// appManualPairStage runs the manual leg on its own — the dispatcher
// half-recorded shapes that must never create a second App.
func appManualPairStage(e *Env, repo string, sp *spinner.Spinner, preamble string) (string, setupStep, bool, error) {
	sp.Pause()
	defer sp.Resume()
	id, keyPEM, err := appManualLeg(preamble)
	if err != nil {
		return fmt.Sprintf("github-app: no pair recorded — %v", err),
			setupStep{"github-app", setupActionRequired, "record the App id and private key by hand, then re-run factory setup"}, true, nil
	}
	return appFinishFresh(e, repo, id, "", keyPEM, sp)
}

// appFinishFresh records a validated pair and takes it through the
// same verification as the incumbent path: write PEM + conf 0600, then
// mint repo-scoped. The write only happens after the pair passed
// validation (the manifest leg's PEM comes from the conversion
// response — it is parsed before being persisted, same bar). The key
// goes down first: without a slug from the conversion (the pair was
// recorded by hand, or the App lives under another account) the slug
// is recovered straight off GET /app with an App JWT — which signs
// with the key at appKeyPath, so the file must exist first. The slug —
// recovered or from the conversion — lands on the conf line;
// a refusal records the pair without the bot line and prints a hint
// (never fails the pass). A known slug re-addresses e.BotUser in-run —
// the bot user this run's lines carry must be the one the
// just-recorded conf names even before a restart.
func appFinishFresh(e *Env, repo, id, slug string, keyPEM []byte, sp *spinner.Spinner) (string, setupStep, bool, error) {
	keyPath := appKeyPath()
	if err := appWriteKey(keyPEM); err != nil {
		return "", setupStep{}, true, fmt.Errorf("github-app: cannot record the pair — %v", err)
	}
	if slug == "" {
		recovered, err := appRecoverSlug(id, keyPath)
		if err != nil {
			fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: could not recover the App slug (%v) — if this App's bot login is not %s, set QUEUE_BOT_USER=<app slug>[bot] by hand\n", err, config.DefaultBotUser), setupPromptErr))
		} else {
			slug = recovered
		}
	}
	if err := appWriteConf(id, slug); err != nil {
		return "", setupStep{}, true, fmt.Errorf("github-app: cannot record the pair — %v", err)
	}
	if slug != "" {
		e.BotUser = slug + "[bot]"
	}
	base := fmt.Sprintf("github-app: pair recorded (App id in %s, private key at %s)", config.AppConfPath(), keyPath)
	// A limiter record that already holds answers the quota question
	// before the probe mints (#1259): the mint is the API spend, and
	// the hold says the refusal is already known (#1218). Retries
	// under the hold spend no quota; the record clears at the first
	// successful mint after the reset.
	if hold, note := config.LimiterHoldNote(e); hold {
		action := appRateLimitAction(strings.TrimPrefix(note, "quota resets at "), time.Now())
		return fmt.Sprintf("%s — the %s mint is rate limited (installation quota exhausted): %s", base, repo, action),
			setupStep{"github-app", setupWaiting, action}, true, nil
	}
	_, err := appMintInProc(id, keyPath, "token", "--repo", repo)
	if err == nil {
		return fmt.Sprintf("%s, verified (repo-scoped token minted for %s)", base, repo),
			setupStep{"github-app", setupCreated, ""}, false, nil
	}
	msg := err.Error()
	if reset, limited := config.AppRateLimited(msg); limited {
		// Rate-limited first: the quota 403 shares the refusal status,
		// and the action is waiting out the window — an installation
		// URL or the install wait cannot fix a quota. The fold renders
		// waiting (#1259): nothing for a human to fix, the limiter
		// drops the hold itself.
		action := appRateLimitAction(reset, time.Now())
		return fmt.Sprintf("%s — the %s mint is rate limited (installation quota exhausted): %s", base, repo, action),
			setupStep{"github-app", setupWaiting, action}, true, nil
	}
	if strings.Contains(msg, "App is not installed for") || strings.Contains(msg, "token cannot reach") {
		// A brand-new App has no installation yet: the interactive
		// pass waits for the user to install it, a scripted one takes
		// the action row with the installation URL.
		if setupPromptsAllowed() {
			return appInstallWait(e, repo, id, keyPath, sp,
				fmt.Sprintf("github-app: pair recorded and verified (repo-scoped token minted for %s)", repo),
				setupStep{"github-app", setupCreated, ""})
		}
		return fmt.Sprintf("%s — the App is not installed on %s: open %s and install the App for this repo", base, repo, appInstallURL(e)),
			setupStep{"github-app", setupActionRequired, "check the installation for this repo, then re-run factory setup"}, true, nil
	}
	return fmt.Sprintf("%s — the pair is on record but does not mint: %s", base, msg),
		setupStep{"github-app", setupActionRequired, "check the pair at the paths above, then re-run factory setup"}, true, nil
}

// appManualLeg prompts the pair by hand: a numeric App id, then the
// PEM either from a file path or pasted inline and terminated by a
// lone END line (never confusable with a PEM's own -----END ... KEY-----
// line). Every candidate pair is validated before anything is written,
// so a wrong pair is rejected — loudly, in the loop — and files only
// ever receive pairs that signed a JWT. Three consecutive empties
// abort the leg (piped stdin at EOF degrades to empty lines instead of
// blocking the pass). The multi-line paste echoes by construction and
// is never printed back or logged.
func appManualLeg(preamble string) (string, []byte, error) {
	if preamble != "" {
		fmt.Fprintln(setupPromptOut, dressSetupLine(preamble, setupPromptNote))
	}
	blanks := 0
	for {
		fmt.Fprint(setupPromptOut, dressSetupLine("github-app: App id from github.com/settings/apps (numbers only): ", setupPromptAsk))
		id, err := readPromptLine(setupStdin)
		if err != nil {
			return "", nil, err
		}
		id = strings.TrimSpace(id)
		if id == "" {
			blanks++
			if blanks >= 3 {
				return "", nil, fmt.Errorf("no App id given after three empty prompts")
			}
			continue
		}
		if !appNumericID(id) {
			fmt.Fprintln(setupPromptOut, dressSetupLine("github-app: the App id must be numeric — try again", setupPromptErr))
			continue
		}
		fmt.Fprint(setupPromptOut, dressSetupLine("github-app: path to the App's private key .pem, or paste the key lines ending with a lone END: ", setupPromptAsk))
		first, err := readPromptLine(setupStdin)
		if err != nil {
			return "", nil, err
		}
		first = strings.TrimSpace(first)
		if first == "" {
			blanks++
			if blanks >= 3 {
				return "", nil, fmt.Errorf("no private key given after three empty prompts")
			}
			continue
		}
		var keyPEM []byte
		if strings.HasPrefix(first, "-----BE") {
			keyPEM, err = appPastePEM(first)
		} else {
			keyPEM, err = os.ReadFile(first)
		}
		if err != nil {
			fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: %v — try again\n", err), setupPromptErr))
			continue
		}
		if err := appValidatePair(id, keyPEM); err != nil {
			fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: rejected before any write — %v — try again\n", err), setupPromptErr))
			continue
		}
		return id, keyPEM, nil
	}
}

// appPastePEM collects the pasted key lines until the lone END
// sentinel. Leading and trailing space never belongs in a PEM and the
// \r of a CRLF paste drops with the trim; a run of blank lines means
// the paste went wrong and aborts instead of spinning at EOF.
func appPastePEM(first string) ([]byte, error) {
	var b strings.Builder
	b.WriteString(strings.TrimSpace(first))
	b.WriteString("\n")
	blanks := 0
	for {
		ln, err := readPromptLine(setupStdin)
		if err != nil {
			return nil, err
		}
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			blanks++
			if blanks >= 3 {
				return nil, fmt.Errorf("the paste does not end — finish the key with a lone END line")
			}
			continue
		}
		blanks = 0
		if trimmed == "END" {
			return []byte(b.String()), nil
		}
		b.WriteString(trimmed)
		b.WriteString("\n")
	}
}

// appValidatePair rejects a wrong pair before any write: the in-shape
// check first (a PEM that decodes to a parseable RSA key), then the
// built-in jwt round trip — the offline RS256 sign through the same
// implementation the runtime mints with — which dies on a non-numeric
// id and on an unreadable or un-signable key file. Nothing below this
// line runs until both pass.
func appValidatePair(id string, keyPEM []byte) error {
	if err := appKeySanity(keyPEM); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "factory-app-pair")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	probe := filepath.Join(dir, "probe.pem")
	if err := os.WriteFile(probe, keyPEM, 0o600); err != nil {
		return err
	}
	if _, err := appMintInProc(id, probe, "jwt"); err != nil {
		return err
	}
	return nil
}

// appKeySanity is the no-child-process half of pre-write validation:
// the bytes must be a PEM whose DER parses as an RSA private key
// (PKCS#1 or PKCS#8). The key's bytes are never echoed by any failure.
func appKeySanity(keyPEM []byte) error {
	block, _ := pem.Decode(keyPEM)
	if block == nil {
		return fmt.Errorf("the key is not a PEM block")
	}
	if _, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return nil
	}
	pkcs8, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("the key does not parse as an RSA private key")
	}
	if _, ok := pkcs8.(*rsa.PrivateKey); !ok {
		return fmt.Errorf("the key is an RSA private key, not %T", pkcs8)
	}
	return nil
}

// appWriteCredentials records the pair where the token helper reads
// it, with the same create-then-tighten idiom the provider key store
// uses (an os.WriteFile mode only applies at create): the conf dir and
// key dir 0700, the conf file and the PEM 0600 — re-tightened even
// over an incumbent file. The PEM keeps a trailing newline, the conf
// line is exactly what triage's and the helper's GITHUB_APP_ID= parser
// reads back. A non-empty slug adds the QUEUE_BOT_USER= line (the bot
// user this repo's queue addresses the App with, newEnv's conf
// fallback): every reader tolerates extra lines, and the mint's
// in-process pinning keeps the helper unaffected.
// appWriteCredentials records the whole pair: conf line(s) first, then
// the private key — the shape every caller that writes both at once
// (and the tests) use.
func appWriteCredentials(id, slug string, keyPEM []byte) error {
	if err := appWriteConf(id, slug); err != nil {
		return err
	}
	return appWriteKey(keyPEM)
}

// appWriteConf writes the conf file: the App id line, plus the bot
// identity line when the slug is known.
func appWriteConf(id, slug string) error {
	confData := "GITHUB_APP_ID=" + id + "\n"
	if slug != "" {
		confData += "QUEUE_BOT_USER=" + slug + "[bot]\n"
	}
	return writeTightened(config.AppConfPath(), []byte(confData))
}

// appWriteKey writes the private key file as 0600 inside a 0700
// directory, a trailing newline normalized on.
func appWriteKey(keyPEM []byte) error {
	if !bytes.HasSuffix(keyPEM, []byte("\n")) {
		keyPEM = append(keyPEM, '\n')
	}
	return writeTightened(appKeyPath(), keyPEM)
}

// writeTightened creates file as 0600 inside a 0700 directory and
// re-tightens both even when the file (or directory) already existed —
// the storeProviderKey idiom, shared by the conf and the key.
func writeTightened(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %v", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return fmt.Errorf("cannot tighten %s to 0700: %v", dir, err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("cannot write %s: %v", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("cannot tighten %s to 0600: %v", path, err)
	}
	return nil
}

// appNumericID reports whether s is a bare decimal number — the shape
// the token helper requires of GITHUB_APP_ID before it signs anything.
func appNumericID(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// appNonce draws the flow's state token: 16 random bytes, hex —
// compared with crypto/subtle at the callback, so a forged or replayed
// redirect is refused.
func appNonce() (string, error) {
	n := make([]byte, 16)
	if _, err := rand.Read(n); err != nil {
		return "", fmt.Errorf("cannot draw the state nonce: %v", err)
	}
	return hex.EncodeToString(n), nil
}

// appMaxAppName is the documented cap on the App name the
// registration form accepts — the 35th character is rejected.
const appMaxAppName = 34

// appDefaultAppName is the name an empty or fully sanitized-derived
// name falls back to.
const appDefaultAppName = "factory-agent"

// appDeriveName derives the App's registration name from the repo's
// owner — <owner>-factory-agent, never repo-specific: an App is
// reusable across every repo the owner installs it on, so its name
// must not embed the first repo it happened to be created from. The
// name is slugged to the documented cap: only alphanumerics and
// hyphens survive (repeated separators collapse, the truncation to 34
// is followed by a trailing-hyphen strip), and the fallback name when
// nothing legible is left. GitHub enforces the uniqueness of the name
// at registration.
func appDeriveName(repo string) string {
	owner := repo
	if i := strings.Index(owner, "/"); i > 0 {
		owner = owner[:i]
	}
	parts := strings.FieldsFunc(owner+"-"+appDefaultAppName, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	})
	name := strings.Join(parts, "-")
	if len(name) > appMaxAppName {
		name = strings.TrimRight(name[:appMaxAppName], "-")
	}
	if name == "" {
		name = appDefaultAppName
	}
	return name
}

// appManifestJSON encodes the registration manifest the auto-sub form
// carries: the webhook stays registered but inert — hook_attributes
// points at the repo's own homepage with active:false — because
// GitHub's live manifest validation requires a webhook URL whether or
// not hook_attributes appears (observed in live e2e reruns:
// pre-creation fails with `Error "url" wasn't supplied.` both with
// the key omitted and without a nested url), and inactive means the
// App stays polling-only: no
// webhook events are delivered — redirect back to the one-shot
// listener, not a public app, and exactly the default permissions
// docs/github-app-opencode.md asks for — contents write, pull requests
// write, checks read, statuses read (GitHub rejects the dead
// `commit_statuses` manifest key pre-creation with
// `Default permission records resource is not included in the list`,
// as observed in live e2e reruns). The
// App's name derives
// from the repo's owner (<owner>-factory-agent, capped to
// appMaxAppName) — an App outlives any single repo, so the name stays
// generic to the owner; it is editable on the registration page, and
// the slug the runtime actually addresses comes back from the
// conversion.
func appManifestJSON(repo, redirect string) ([]byte, error) {
	homepage := "https://github.com/" + repo
	return json.Marshal(map[string]any{
		"name":         appDeriveName(repo),
		"url":          homepage,
		"description":  "factory task-queue drainer (created by factory setup)",
		"public":       false,
		"redirect_url": redirect,
		"hook_attributes": map[string]any{
			"url":    homepage,
			"active": false,
		},
		"default_permissions": map[string]any{
			"contents":      "write",
			"pull_requests": "write",
			"checks":        "read",
			"statuses":      "read",
		},
	})
}

// appRootPage is the listener's only interactive page: the manifest as
// a hidden field, submitted automatically, so the user lands straight
// on GitHub's registration confirmation (where the name can still be
// edited). The manifest is not a secret; escaping it keeps the JSON
// legible nowhere but harmless inside the attribute.
func appRootPage(action, manifest string) string {
	return fmt.Sprintf(`<!doctype html>
<html><head><meta charset="utf-8"><title>factory setup — register the App</title></head>
<body><p>Submitting the registration manifest to GitHub…</p>
<form method="POST" action="%s">
<input type="hidden" name="manifest" value="%s">
<noscript><button type="submit">Continue to github.com</button></noscript>
</form>
<script>document.forms[0].submit();</script></body></html>`,
		html.EscapeString(action), html.EscapeString(manifest))
}

// appManifestFlow walks the browser leg: a one-shot listener on a
// random local port serves the auto-submit page (the form POSTs the
// manifest plus a ?state= nonce to github.com) and the /app-manifest
// callback. The URL is printed before anything else because opening a
// browser is best effort; a host with no opener copies the URL into a
// browser on another machine or runs the printed curl one-liner, then
// pastes the returned code (or the whole callback URL) at the prompt.
// The first captured callback wins; its ?state= is compared with
// crypto/subtle against this run's nonce, and the code is converted
// exactly once — one POST per code, the endpoint's non-201 is loud.
// The pair the converter returns (id, slug, PEM — plain or base64) is
// sanity-checked before anything downstream writes it.
func appManifestFlow(repo string) (string, string, []byte, error) {
	want, err := appNonce()
	if err != nil {
		return "", "", nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, fmt.Errorf("opening the one-shot listener failed: %v", err)
	}
	root := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)
	redirect := strings.TrimSuffix(root, "/") + "/app-manifest"
	manifest, err := appManifestJSON(repo, redirect)
	if err != nil {
		return "", "", nil, err
	}
	target := fmt.Sprintf("%s?state=%s", appManifestURL, want)

	fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: opening %s — the page posts the registration manifest to %s\n", root, appManifestURL), setupPromptNote))
	fmt.Fprint(setupPromptOut, dressSetupLine(fmt.Sprintf("github-app: if no browser opens here, run this on any host that reaches github.com, then carry the redirect back to the forge:\n  curl -sS --data-urlencode 'manifest=%s' '%s'\n", string(manifest), target), setupPromptNote))

	mux := http.NewServeMux()
	codeCh, failCh := make(chan string, 1), make(chan error, 1)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, appRootPage(target, string(manifest)))
	})
	mux.HandleFunc("/app-manifest", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(want)) != 1 {
			fmt.Fprint(w, "<html><body><p>factory setup: the state on this callback does not match the registration this run made — return to the terminal.</p></body></html>")
			select {
			case failCh <- fmt.Errorf("the callback's state does not match this run's registration (forged or stale redirect)"):
			default:
			}
			return
		}
		if q.Get("code") == "" {
			fmt.Fprint(w, "<html><body><p>factory setup: the callback carries no code — return to the terminal.</p></body></html>")
			return
		}
		select {
		case codeCh <- q.Get("code"):
		default: // the listener is one-shot: a second callback is dropped
		}
		fmt.Fprint(w, "<html><body><p>factory setup captured the registration — return to the terminal.</p></body></html>")
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	_ = setupOpenBrowser(root)

	stdin := setupStdin
	pasted := make(chan string, 1)
	go func() {
		line, err := readPromptLine(stdin)
		if err == nil && strings.TrimSpace(line) != "" {
			pasted <- line
		}
	}()

	fmt.Fprint(setupPromptOut, dressSetupLine("github-app: or paste the code (or the full callback URL) here — press Enter alone to let the browser fly home: ", setupPromptAsk))
	var code, gotState string
	select {
	case err := <-failCh:
		return "", "", nil, err
	case line := <-pasted:
		var ok bool
		code, gotState, ok = appCallbackParts(line)
		if !ok {
			return "", "", nil, fmt.Errorf("the pasted text carries neither a code nor a callback URL")
		}
	case code = <-codeCh:
	case <-time.After(appListenerDeadline):
		return "", "", nil, fmt.Errorf("no callback or pasted code within %v", appListenerDeadline)
	}
	if gotState != "" && subtle.ConstantTimeCompare([]byte(gotState), []byte(want)) != 1 {
		return "", "", nil, fmt.Errorf("the pasted callback's state does not match this run's registration")
	}
	id, slug, keyPEM, err := appConvertManifest(code)
	if err != nil {
		return "", "", nil, err
	}
	if err := appKeySanity(keyPEM); err != nil {
		return "", "", nil, fmt.Errorf("the returned key does not look like an App private key: %v", err)
	}
	return id, slug, keyPEM, nil
}

// appCallbackParts digs the code (and the state, when there is one)
// out of a pasted /app-manifest callback URL or a bare code: a URL
// shape is query-parsed, anything else is treated as the code itself —
// no state to verify, but the code is single-use and unguessable.
func appCallbackParts(line string) (code, state string, ok bool) {
	line = strings.TrimSpace(line)
	if u, err := url.Parse(line); err == nil {
		q := u.Query()
		if c := strings.TrimSpace(q.Get("code")); c != "" {
			return c, strings.TrimSpace(q.Get("state")), true
		}
	}
	return line, "", line != ""
}

// appConvertManifest swaps a registration code for the App id, the
// App's slug and the private key: exactly one unauthenticated POST to
// /app-manifests/{code}/conversions — the code is single-use and the
// endpoint rate-limited, so there are no retries and the non-201 is
// loud, status and body snippet. The id arrives as a JSON number (or
// sometimes a string); the slug — present when the response carries
// one — names the QUEUE_BOT_USER conf line, the PEM arrives plain or
// base64 — whichever shape decodes to a PEM block is the one used.
func appConvertManifest(code string) (string, string, []byte, error) {
	req, err := http.NewRequest(http.MethodPost,
		fmt.Sprintf("%s/app-manifests/%s/conversions", strings.TrimSuffix(setupAPIBase, "/"), url.PathEscape(code)),
		strings.NewReader("{}"))
	if err != nil {
		return "", "", nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", nil, fmt.Errorf("the conversions call failed: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", "", nil, fmt.Errorf("reading the conversions response failed: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return "", "", nil, fmt.Errorf("conversions returned %s, expected 201: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	var out struct {
		ID   any    `json:"id"`
		PEM  string `json:"pem"`
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", "", nil, fmt.Errorf("the conversions response does not parse as JSON: %v", err)
	}
	keyPEM := appPEMFromWire(out.PEM)
	switch id := out.ID.(type) {
	case float64:
		return strconv.FormatInt(int64(id), 10), out.Slug, keyPEM, nil
	case string:
		return id, out.Slug, keyPEM, nil
	}
	return "", "", nil, fmt.Errorf("the conversions response carries no App id")
}

// appPEMFromWire normalizes the PEM the converter sent: base64 first,
// raw PEM second — both wire shapes decode into the bytes written to
// github-app.pem.
func appPEMFromWire(wire string) []byte {
	if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(wire)); err == nil &&
		strings.HasPrefix(strings.TrimSpace(string(decoded)), "-----") {
		return decoded
	}
	return []byte(wire)
}
