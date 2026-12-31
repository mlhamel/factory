// The #880 GitHub-App-credentials-stage tests: the read-only --check
// shapes, the non-interactive instruction rows, the idempotent verify,
// the install-wait give-up, the manual leg's pre-write pair rejection,
// and the browser manifest flow driven end to end against an httptest
// conversions stand-in — with the interactive surface hung on the same
// package hooks (setupStdin, setupIsTTY, setupPromptOut) the provider
// stage's tests use, the conversions API root on setupAPIBase, the
// browser on setupOpenBrowser and the token helper on a stub binary
// whose behavior keys off the App id the stage passes it.
package setup

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mlhamel/factory/internal/spinner"
)

// appTokenStubScript stands in for the gh-app-token helper: `token`
// mints unless the id is one of the failure ids, `jwt` signs unless the
// id is the wrong-pair id — keying behavior off the id the probe
// supplies, either the --app-id argv (the setup pin) or, absent that,
// the ambient GITHUB_APP_ID (runOut and RunOutEnv both hand the child
// an id to read). No secret is minted or signed for real.
const appTokenStubScript = `#!/bin/sh
case "$1" in
  token)
    # The pin (if any) rides as --app-id <id> in the argv, not at a
    # pinned position; absent the flag, the ambient GITHUB_APP_ID is
    # the lever.
    APP_ID=""
    have_pin=""
    prev=""
    for arg; do
      if [ "$prev" = "--app-id" ]; then
        APP_ID="$arg"
        have_pin=1
      fi
      prev="$arg"
    done
    [ -n "$have_pin" ] || APP_ID="$GITHUB_APP_ID"
    case "$APP_ID" in
      111111)
        echo "gh-app-token: ERROR: App is not installed for 'octo-org'" >&2
        exit 1;;
      222222)
        echo "gh-app-token: ERROR: token cannot reach octo-org/repo" >&2
        exit 1;;
      333333)
        echo "gh-app-token: ERROR: cannot read the key file" >&2
        exit 1;;
      555555)
        echo "gh-app-token: ERROR: stub token failure" >&2
        exit 1;;
    esac
    printf 'v1.stub-installation-token\n'
    exit 0;;
  jwt)
    if [ "$GITHUB_APP_ID" = 999999 ]; then
      echo "gh-app-token: ERROR: the id does not sign with this key" >&2
      exit 1
    fi
    printf 'eyJhbGciOiJSUzI1NiJ9.e30.sig\n'
    exit 0;;
esac
echo "stub: expected first arg token or jwt, got: $*" >&2
exit 9`

var (
	appStubOnce  sync.Once
	appStubPath  string
	appStubError error
)

// appStubBin writes the token-helper stub once per test binary and
// returns its path (0700, executable as the helper would be).
func appStubBin(t *testing.T) string {
	t.Helper()
	appStubOnce.Do(func() {
		path := filepath.Join(os.TempDir(), "factory-app-token-stub")
		if err := os.WriteFile(path, []byte(appTokenStubScript), 0o700); err != nil {
			appStubError = err
			return
		}
		appStubPath = path
	})
	if appStubError != nil {
		t.Skipf("writing the token stub failed: %v", appStubError)
	}
	return appStubPath
}

var (
	appPEMOnce  sync.Once
	appPEMBytes []byte
	appPEMError error
)

// appTestPEM generates one real RSA private key PEM for the whole test
// binary — generating is the slow step in these tests, so a 2048-bit
// key is minted once and shared (public data, no secrecy needed).
func appTestPEM(t *testing.T) []byte {
	t.Helper()
	appPEMOnce.Do(func() {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			appPEMError = err
			return
		}
		appPEMBytes = pem.EncodeToMemory(&pem.Block{
			Type:  "RSA PRIVATE KEY",
			Bytes: x509.MarshalPKCS1PrivateKey(key),
		})
	})
	if appPEMError != nil {
		t.Fatalf("generating the test key failed: %v", appPEMError)
	}
	return appPEMBytes
}

// appStageSetup pins the credential paths (conf, key) into a temp dir,
// clears the ambient pair and returns an Env whose token helper is the
// stub. Each call mints its own paths, so tests never share files.
func appStageSetup(t *testing.T) (e *Env, conf, key string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "")
	dir := t.TempDir()
	conf = filepath.Join(dir, "conf", "github-app.conf")
	key = filepath.Join(dir, "keys", "github-app.pem")
	t.Setenv("GITHUB_APP_CONF", conf)
	t.Setenv("GITHUB_APP_KEY_FILE", key)
	return &Env{TokenBin: appStubBin(t)}, conf, key
}

// pinAppAPI swaps the conversions API root for the duration of the
// test — the flow's only direct HTTP call.
func pinAppAPI(t *testing.T, base string) {
	t.Helper()
	orig := setupAPIBase
	setupAPIBase = base
	t.Cleanup(func() { setupAPIBase = orig })
}

// pinAppBrowser swaps the opener and reports whether the stage ever
// opened the manifest page: the hook records each call on flag.
func pinAppBrowser(t *testing.T) *bool {
	t.Helper()
	opened := new(bool)
	orig := setupOpenBrowser
	setupOpenBrowser = func(string) error {
		*opened = true
		return nil
	}
	t.Cleanup(func() { setupOpenBrowser = orig })
	return opened
}

// appWriteFile writes a fixture file, creating the parent dir first —
// the temp homes start empty.
func appWriteFile(t *testing.T, path string, body []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, mode); err != nil {
		t.Fatal(err)
	}
}

// appStageRun drives the stage the way Setup does, with a spinner that
// prints nothing under go test's non-terminal stderr.
func appStageRun(e *Env, repo string, opts SetupOptions) (string, setupStep, bool, error) {
	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	return githubAppSetupStage(e, repo, opts, sp)
}

// mustContain fails when the haystack lacks the needle.
func mustContain(t *testing.T, haystack, needle string) {
	t.Helper()
	if !strings.Contains(haystack, needle) {
		t.Fatalf("output is missing %q:\n%s", needle, haystack)
	}
}

// mustNotExist fails when a file exists — the read-only shapes must
// never leave one behind.
func mustNotExist(t *testing.T, path string, label string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("%s must not exist after a read-only pass, stat says: %v", label, err)
	}
}

// TestGitHubAppCheckVerifiedReadOnly pins a resolving pair and runs
// --check: verified by minting, no step row fix, no prompt, no browser,
// and — the read-only contract — no conf or key file left behind.
func TestGitHubAppCheckVerifiedReadOnly(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	t.Setenv("GITHUB_APP_ID", "888888")
	// The verify leg mints in process: stand in the API the mint
	// walks — an installation owned by the repo's owner — and the
	// probe resolves, grants and mints green.
	appMintStub(t, `[{"id":301,"account":{"login":"octo-org"}}]`)
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)
	opened := pinAppBrowser(t)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{Check: true})
	if err != nil {
		t.Fatalf("check with a resolving pair failed: %v", err)
	}
	if stop {
		t.Fatalf("a verified read-only pass must not stop the setup")
	}
	mustContain(t, line, "credentials verified")
	mustContain(t, line, "octo-org/repo")
	if step != (setupStep{"github-app", setupVerified, ""}) {
		t.Fatalf("unexpected step row: %+v", step)
	}
	if *opened {
		t.Fatal("a check pass must never open a browser")
	}
	mustNotExist(t, conf, "the conf file")
	mustNotExist(t, key+".factory-setup-copy", "the key file")
	if strings.Contains(buf.String(), "github-app: open") {
		t.Fatalf("a check pass must not prompt:\n%s", buf.String())
	}
}

// TestGitHubAppCheckUnresolvedDropsThrough pins a resolving pair whose
// mint probe fails with an unclassified error: --check keeps today's
// drop-through — the row renders as unresolved and the pass flows on
// into the reach fail-fast (stop false here, the stage's verdict only).
func TestGitHubAppCheckUnresolvedDropsThrough(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	t.Setenv("GITHUB_APP_ID", "555555")
	// The built-in leg mints in process: the stub API reports the App
	// installed for another owner only, so the probe dies — and under
	// --check any die keeps today's drop-through, the row renders as
	// unresolved and the pass flows on.
	appMintStub(t, `[{"id":201,"account":{"login":"acme"}}]`)
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	line, _, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{Check: true})
	if err != nil {
		t.Fatalf("unresolved check failed: %v", err)
	}
	if stop {
		t.Fatalf("a broken pair under --check preserves the drop-through and must not stop")
	}
	mustContain(t, line, "unresolved — mint probe failed")
	mustNotExist(t, conf, "the conf file")
}

// TestGitHubAppCheckMissingIsInstructions runs --check with no
// credentials anywhere: the manual instructions are the whole shape —
// the manifest URL, the install URL, the conf line and the re-run
// advice — and nothing is written or prompting anywhere.
func TestGitHubAppCheckMissingIsInstructions(t *testing.T) {
	e, conf, key := appStageSetup(t)
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)
	opened := pinAppBrowser(t)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{Check: true})
	if err != nil {
		t.Fatalf("missing-credential check failed: %v", err)
	}
	if !stop {
		t.Fatalf("a missing pair must stop the pass with the instructions")
	}
	for _, want := range []string{
		"no credentials yet — create the App manually",
		appManifestURL,
		appInstallURL(e),
		"GITHUB_APP_ID=<app id>",
		"re-run factory setup, which verifies the pair by minting",
	} {
		mustContain(t, line, want)
	}
	if step != appMissingStep {
		t.Fatalf("unexpected step row: %+v", step)
	}
	if *opened {
		t.Fatal("a check pass must never open a browser")
	}
	mustNotExist(t, conf, "the conf file")
	mustNotExist(t, key, "the key file")
}

// TestGitHubAppNonInteractiveInstructions runs the write shape with the
// scripted-run escape: the missing pair prints the same instructions
// and stops — a non-interactive pass must never prompt or listen; a
// half pair (id without key) dies mint-first: the built-in helper signs
// the mint itself, so without a readable key the pair cannot mint and
// the failure classifies as the pair-fix row that stops the pass.
func TestGitHubAppNonInteractiveInstructions(t *testing.T) {
	e, conf, key := appStageSetup(t)
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "1")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	line, _, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("the non-interactive missing shape must stop")
	}
	mustContain(t, line, "no credentials yet — create the App manually")
	mustContain(t, line, "3. install the App for this repo")

	// Half pair: the id is on record but the built-in leg signs the
	// mint itself — with no key file to read the pair cannot mint,
	// the mint dies with the key-focused message before any API
	// call, and the classification stops the pass on the pair-fix
	// row.
	t.Setenv("GITHUB_APP_ID", "888888")
	line, _, stop, err = appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("a half pair cannot mint without a readable key — it must stop the pass")
	}
	// the mint die rides through the flattening verbatim: "ghapp: " +
	// "ERROR: " prefix and container/host halves intact.
	mustContain(t, line, "the recorded pair does not mint — ghapp: ERROR: private key not readable: "+key)
	mustContain(t, line, "host: is ~/.config/openhands/github-app.pem present with mode 600?")
	mustNotExist(t, conf, "the conf file")
}

// TestGitHubAppNonInteractiveUninstalledLiteral pins a resolving pair
// whose mint probe dies with the reach classification, under the
// scripted-run escape: the action row must preserve the triage literal
// and stop the pass — a scripted run never waits for an install.
func TestGitHubAppNonInteractiveUninstalledLiteral(t *testing.T) {
	e, _, key := appStageSetup(t)
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "1")
	appWriteFile(t, key, appTestPEM(t), 0o600)
	t.Setenv("GITHUB_APP_ID", "222222")
	// The probe mints in process: the pair is fine but the stub API
	// only knows an installation for another owner — the reach
	// classification fires, and the scripted run takes the action row
	// without ever waiting for an install.
	appMintStub(t, `[{"id":201,"account":{"login":"acme"}}]`)
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("the not-installed non-interactive shape must stop")
	}
	mustContain(t, line, "the App is not installed on octo-org/repo")
	mustContain(t, line, appInstallURL(e))
	mustContain(t, step.fix, "check the installation for this repo, then re-run factory setup")
}

// TestGitHubAppNonInteractiveRateLimitedLiteral pins a resolving pair
// whose mint probe dies with the rate-limit classification, under the
// scripted-run escape: an exhausted quota is reported as a wait-only
// row — waiting state, the reset window with its relative delta, no
// manual action — and must never fold into the not-installed literal,
// its installation URL or the install-wait loop (a quota waits, an
// installation neither fixes nor detects it).
func TestGitHubAppNonInteractiveRateLimitedLiteral(t *testing.T) {
	e, _, key := appStageSetup(t)
	t.Setenv("FACTORY_SETUP_NO_PROMPTS", "1")
	appWriteFile(t, key, appTestPEM(t), 0o600)
	t.Setenv("GITHUB_APP_ID", "222222")
	// The pair mints in process: the installation matches the repo
	// owner, then the reach check hits a 403 whose body names the
	// exceeded installation quota — the rate-limit classification
	// fires before the refusal's. The reset rides the test clock: a
	// fixed epoch rots into "window passed" (#1259).
	reset := time.Now().Add(2 * time.Hour).Unix()
	appMintStubRepos(t, `[{"id":201,"account":{"login":"octo-org"}}]`, "403",
		"API rate limit exceeded for installation ID 186818739", fmt.Sprintf("%d", reset))
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("the rate-limited non-interactive shape must stop")
	}
	stamp := time.Unix(reset, 0).Local().Format("2006-01-02 15:04:05 MST")
	mustContain(t, line, "the octo-org/repo mint is rate limited (installation quota exhausted) — quota resets at "+stamp+" (in ~2 h)")
	mustContain(t, step.fix, "quota resets at "+stamp+" (in ~2 h)")
	if step.state != setupWaiting {
		t.Fatalf("the rate-limited non-interactive step must render waiting, got %q", step.state)
	}
	for _, banned := range []string{"not installed", appInstallURL(e), "install the App"} {
		if strings.Contains(line, banned) {
			t.Fatalf("rate-limit row folds %q:\n%s", banned, line)
		}
	}
	if strings.Contains(step.fix, "install") {
		t.Fatalf("rate-limit action routes into an install fix: %q", step.fix)
	}
}

// TestGitHubAppInteractiveNotInstalledWaitsThenGivesUp pins a
// resolving pair under the reach classification, interactive: the
// bounded install-wait loop reads Enters, re-mints, and gives up with
// the tries count and the install URL — the "Fit it, then press
// Enter to re-pressurize" shape, never a second app.
func TestGitHubAppInteractiveNotInstalledWaitsThenGivesUp(t *testing.T) {
	e, _, key := appStageSetup(t)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	t.Setenv("GITHUB_APP_ID", "111111")
	// Every re-mint hits the stub API, which only knows an
	// installation for another owner: the pair resolves, the
	// installation never appears, and the wait loop burns its tries.
	appMintStub(t, `[{"id":201,"account":{"login":"acme"}}]`)
	answers := promptAnswersFile(t, "\n\n\n\n\n\n\n")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)
	opened := pinAppBrowser(t)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("giving up on the installation must stop the pass")
	}
	mustContain(t, line, fmt.Sprintf("still not installed after %d tries", appVerifyAttempts))
	mustContain(t, line, appInstallURL(e))
	if step.fix != "install the App for this repo, then re-run factory setup" {
		t.Fatalf("unexpected fix: %q", step.fix)
	}
	mustContain(t, buf.String(), "1. open "+appInstallURL(e))
	mustContain(t, buf.String(), "choose octo-org")
	mustContain(t, buf.String(), "only select repositories (never All repositories)")
	mustContain(t, buf.String(), "5. return to the forge and press Enter")
	if *opened {
		t.Fatal("the wait loop must never open a browser — only the manifest flow does")
	}
	if strings.Contains(buf.String(), "manifest") {
		t.Fatalf("the manifest flow must not run when the pair already resolves:\n%s", buf.String())
	}
}

// TestGitHubAppManualLegRejectsWrongPairBeforeWrite runs the half-pair
// dispatcher (key on record, id missing) through the manual leg with a
// garbage key first: the pair is rejected before any write, the loop
// continues, the real pair lands and the recorded files carry it —
// 0600 files in 0700 dirs, tightened even over incumbent loose files,
// and no key material echoed anywhere in the captured prompts.
func TestGitHubAppManualLegRejectsWrongPairBeforeWrite(t *testing.T) {
	e, conf, key := appStageSetup(t)
	if err := os.MkdirAll(filepath.Dir(conf), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conf, []byte("loose incumbent\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, appTestPEM(t), 0o644); err != nil {
		t.Fatal(err)
	}
	// The accepted pair must mint green: the stub API knows an
	// installation for the repo's owner.
	appMintStub(t, `[{"id":301,"account":{"login":"octo-org"}}]`)
	// A garbage .pem signs nothing: validation (PEM sanity, then the
	// offline jwt sign) rejects the first attempt before any write,
	// the loop re-prompts both id and path, then the pair that signs
	// and mints lands.
	bad := filepath.Join(filepath.Dir(key), "garbage.pem")
	if err := os.WriteFile(bad, []byte("definitely not a PEM body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	answers := promptAnswersFile(t, "999999\n"+bad+"\n888888\n"+key+"\n")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stop {
		t.Fatalf("the accepted pair must not stop the pass: %s", line)
	}
	mustContain(t, buf.String(), "rejected before any write")
	mustContain(t, line, "pair recorded")
	mustContain(t, line, "verified (repo-scoped token minted for octo-org/repo)")
	if step.state != setupCreated {
		t.Fatalf("unexpected step state: %+v", step)
	}

	body, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "GITHUB_APP_ID=888888\n" {
		t.Fatalf("conf content: %q", body)
	}
	keyBody, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(keyBody, appTestPEM(t)) {
		t.Fatal("the key file no longer carries the recorded key")
	}
	for _, path := range []string{conf, key, filepath.Dir(conf), filepath.Dir(key)} {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		want := os.FileMode(0o600)
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			want = 0o700
		}
		if got := st.Mode().Perm(); got != want {
			t.Fatalf("%s mode is %o, want %o", path, got, want)
		}
	}
	if strings.Contains(buf.String(), "PRIVATE KEY") {
		t.Fatalf("the key material leaked into the prompts:\n%s", buf.String())
	}
}

// TestGitHubAppManualLegAbortsOnEmpties runs the half-pair dispatcher
// with only empty answers (EOF stdin): three empties abort the leg, the
// pass reports the action row and stops, nothing is written.
func TestGitHubAppManualLegAbortsOnEmpties(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	answers := promptAnswersFile(t, "")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("an aborted leg must stop the pass")
	}
	mustContain(t, line, "no App id given after three empty prompts")
	if step.state != setupActionRequired {
		t.Fatalf("unexpected step state: %+v", step)
	}
	mustNotExist(t, conf, "the conf file")
}

// appConversionCase is the conversions stand-in's scripted response.
type appConversionCase struct {
	status int
	body   string
}

// startConversions serves the conversions endpoint from base and hands
// each received request to the test on a channel.
func startConversions(t *testing.T, resp appConversionCase) (base string, got chan *http.Request) {
	t.Helper()
	got = make(chan *http.Request, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case got <- r:
		default: // never block the flow on a slow test reader
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.status)
		_, _ = w.Write([]byte(resp.body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, got
}

// waitRequest drains a request channel with a short timeout.
func waitRequest(t *testing.T, got chan *http.Request) *http.Request {
	t.Helper()
	select {
	case r := <-got:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("the conversions call never arrived")
		return nil
	}
}

// TestGitHubAppManifestFlowPasteCode runs the fresh-credentials
// dispatcher interactively with the code pre-pasted on stdin: the flow
// converts it in exactly one unauthenticated POST (raw PEM, numeric id
// on the wire), sanity-parses the key, records conf + PEM 0600 and
// verifies by minting — the whole browser-free happy path the paste
// fallback exists for.
func TestGitHubAppManifestFlowPasteCode(t *testing.T) {
	e, conf, key := appStageSetup(t)
	opened := pinAppBrowser(t)
	body, err := json.Marshal(map[string]any{"id": 123456, "pem": string(appTestPEM(t))})
	if err != nil {
		t.Fatal(err)
	}
	base, got := startConversions(t, appConversionCase{status: http.StatusCreated, body: string(body)})
	pinAppAPI(t, base)
	// The recorded pair must mint green: the stub API knows an
	// installation for the repo's owner.
	appMintStub(t, `[{"id":401,"account":{"login":"octo-org"}}]`)
	answers := promptAnswersFile(t, "reg-code-123\n")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if stop || err != nil {
		t.Fatalf("the paste fallback must complete the pair: %v / %s", err, line)
	}
	r := waitRequest(t, got)
	if r.Method != http.MethodPost {
		t.Fatalf("conversions method: %s", r.Method)
	}
	if r.URL.Path != "/app-manifests/reg-code-123/conversions" {
		t.Fatalf("conversions path: %s", r.URL.Path)
	}
	if r.Header.Get("Authorization") != "" {
		t.Fatal("the conversions POST must be unauthenticated")
	}
	if len(got) != 0 {
		t.Fatalf("exactly one conversion is allowed, %d more arrived", len(got)+1)
	}
	mustContain(t, line, "pair recorded")
	mustContain(t, line, "verified (repo-scoped token minted for octo-org/repo)")
	if step.state != setupCreated {
		t.Fatalf("unexpected step state: %+v", step)
	}
	confBody, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(confBody) != "GITHUB_APP_ID=123456\n" {
		t.Fatalf("conf content: %q", confBody)
	}
	if st, err := os.Stat(key); err == nil && st.Mode().Perm() != 0o600 {
		t.Fatalf("key mode is %o", st.Mode().Perm())
	} else if err != nil {
		t.Fatal(err)
	}
	if !*opened {
		t.Fatal("the manifest flow opens the page even when a paste wins")
	}
}

// TestGitHubAppManifestFlowListenerCallback runs the full listener leg:
// the test plays the browser — it fetches the auto-submit page, checks
// the form (target carries ?state=, the manifest is the hidden field
// with the inert webhook on the repo homepage and the four permissions), then hits the
// callback with a matching nonce — and the flow converts the callback
// code (base64 PEM, string id on the wire) into a verified pair.
func TestGitHubAppManifestFlowListenerCallback(t *testing.T) {
	e, conf, _ := appStageSetup(t)

	type stageResult struct {
		line string
		step setupStep
		stop bool
		err  error
	}
	resCh := make(chan stageResult, 1)
	browserCh := make(chan string, 1)
	origBrowser := setupOpenBrowser
	setupOpenBrowser = func(page string) error {
		select {
		case browserCh <- page:
		default:
		}
		return nil
	}
	t.Cleanup(func() { setupOpenBrowser = origBrowser })

	pem64 := base64.StdEncoding.EncodeToString(appTestPEM(t))
	respBody, err := json.Marshal(map[string]any{"id": "123456", "pem": pem64})
	if err != nil {
		t.Fatal(err)
	}
	base, got := startConversions(t, appConversionCase{status: http.StatusCreated, body: string(respBody)})
	pinAppAPI(t, base)
	// The recorded pair must mint green: the stub API knows an
	// installation for the repo's owner.
	appMintStub(t, `[{"id":401,"account":{"login":"octo-org"}}]`)
	// Empty stdin: the paste goroutine reads EOF, the browser leg wins.
	answers := promptAnswersFile(t, "")
	pinSetupHooks(t, answers, new(bytes.Buffer), true)

	go func() {
		line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
		resCh <- stageResult{line, step, stop, err}
	}()

	var root string
	select {
	case root = <-browserCh:
	case <-time.After(5 * time.Second):
		t.Fatal("the stage never opened the manifest page")
	}

	get := func(u string) string {
		resp, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		defer resp.Body.Close()
		b := new(bytes.Buffer)
		if _, err := b.ReadFrom(resp.Body); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	page := get(root)
	forms := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(page)
	if forms == nil {
		t.Fatalf("the root page carries no auto-submit form:\n%s", page)
	}
	target := html.UnescapeString(forms[1])
	u, err := url.Parse(target)
	if err != nil {
		t.Fatalf("the form target does not parse: %v", err)
	}
	if u.Scheme+"://"+u.Host+u.Path != appManifestURL {
		t.Fatalf("form target %q is not the manifest URL with a state", target)
	}
	state := u.Query().Get("state")
	if state == "" {
		t.Fatal("the form target carries no state")
	}
	fields := regexp.MustCompile(`name="manifest" value="([^"]+)"`).FindStringSubmatch(page)
	if fields == nil {
		t.Fatalf("the form carries no manifest field:\n%s", page)
	}
	var manifest struct {
		Name        string            `json:"name"`
		URL         string            `json:"url"`
		Public      bool              `json:"public"`
		RedirectURL string            `json:"redirect_url"`
		Hook        map[string]any    `json:"hook_attributes"`
		Perms       map[string]string `json:"default_permissions"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(fields[1])), &manifest); err != nil {
		t.Fatalf("the manifest does not decode: %v", err)
	}
	if manifest.Name != appDeriveName("octo-org/repo") {
		t.Fatalf("manifest name: %q", manifest.Name)
	}
	if manifest.URL != "https://github.com/octo-org/repo" {
		t.Fatalf("manifest url: %q", manifest.URL)
	}
	if manifest.Public {
		t.Fatal("the manifest must register a private app")
	}
	// Pin the exact accepted manifest shape: the seven top-level keys
	// and nothing else, hook_attributes the inert webhook on the same
	// repository URL as the top-level url (GitHub's live manifest
	// validation demands a webhook url even for a polling-only App;
	// both the keyless variant and a keyless hook_attributes were
	// rejected with `Error "url" wasn't supplied.`) — never the
	// localhost redirect.
	shape := map[string]any{}
	if err := json.Unmarshal([]byte(html.UnescapeString(fields[1])), &shape); err != nil {
		t.Fatalf("the manifest does not decode as a flat map: %v", err)
	}
	if len(shape) != 7 {
		t.Fatalf("the manifest carries %d top-level keys, want exactly name, url, description, public, redirect_url, hook_attributes, default_permissions: %v", len(shape), shape)
	}
	for _, key := range []string{"name", "url", "description", "public", "redirect_url", "hook_attributes", "default_permissions"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("the manifest is missing top-level key %s: %v", key, shape)
		}
	}
	if !reflect.DeepEqual(manifest.Hook, map[string]any{"url": "https://github.com/octo-org/repo", "active": false}) {
		t.Fatalf("hook_attributes must pin the inert webhook on the repo homepage {url, active:false} — got %v", manifest.Hook)
	}
	if !strings.HasSuffix(manifest.RedirectURL, "/app-manifest") {
		t.Fatalf("redirect_url: %q", manifest.RedirectURL)
	}
	for perm, mode := range map[string]string{
		"contents": "write", "pull_requests": "write", "checks": "read", "statuses": "read",
	} {
		if manifest.Perms[perm] != mode {
			t.Fatalf("permission %s: %q, want %q", perm, manifest.Perms[perm], mode)
		}
	}
	if len(manifest.Perms) != 4 {
		t.Fatalf("the manifest carries %d default_permissions entries, want exactly the four names above — a dead key like commit_statuses is rejected pre-creation with Default permission records resource is not included in the list: %v", len(manifest.Perms), manifest.Perms)
	}

	get(manifest.RedirectURL + "?code=cb-code-9&state=" + url.QueryEscape(state))

	r := waitRequest(t, got)
	if r.URL.Path != "/app-manifests/cb-code-9/conversions" {
		t.Fatalf("conversions path: %s", r.URL.Path)
	}
	res := <-resCh
	if res.err != nil {
		t.Fatalf("the callback flow failed: %v", res.err)
	}
	if res.stop {
		t.Fatalf("the callback flow must complete the pair: %s", res.line)
	}
	mustContain(t, res.line, "verified (repo-scoped token minted for octo-org/repo)")
	confBody, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(confBody) != "GITHUB_APP_ID=123456\n" {
		t.Fatalf("conf content: %q", confBody)
	}
}

// TestGitHubAppManifestFlowListenerSlugCarried pins the slug shape: a
// 201 conversion response that carries the App's slug writes the
// two-line conf (id + QUEUE_BOT_USER) and re-addresses the run's Env
// in-run — the recorded bot user is the one the rest of the pass uses
// before any restart.
func TestGitHubAppManifestFlowListenerSlugCarried(t *testing.T) {
	e, conf, _ := appStageSetup(t)

	type stageResult struct {
		line string
		step setupStep
		stop bool
		err  error
	}
	resCh := make(chan stageResult, 1)
	browserCh := make(chan string, 1)
	origBrowser := setupOpenBrowser
	setupOpenBrowser = func(page string) error {
		select {
		case browserCh <- page:
		default:
		}
		return nil
	}
	t.Cleanup(func() { setupOpenBrowser = origBrowser })

	pem64 := base64.StdEncoding.EncodeToString(appTestPEM(t))
	respBody, err := json.Marshal(map[string]any{"id": "123456", "pem": pem64, "slug": "acme-widgets-factory"})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := startConversions(t, appConversionCase{status: http.StatusCreated, body: string(respBody)})
	pinAppAPI(t, base)
	appMintStub(t, `[{"id":401,"account":{"login":"octo-org"}}]`)
	answers := promptAnswersFile(t, "")
	pinSetupHooks(t, answers, new(bytes.Buffer), true)

	go func() {
		line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
		resCh <- stageResult{line, step, stop, err}
	}()

	select {
	case root := <-browserCh:
		resp, err := http.Get(root)
		if err != nil {
			t.Fatalf("root GET: %v", err)
		}
		page := new(bytes.Buffer)
		_, err = page.ReadFrom(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		fields := regexp.MustCompile(`action="([^"]+)"`).FindStringSubmatch(page.String())
		if fields == nil {
			t.Fatalf("the root page carries no auto-submit form:\n%s", page.String())
		}
		u, err := url.Parse(html.UnescapeString(fields[1]))
		if err != nil {
			t.Fatalf("the form target does not parse: %v", err)
		}
		state := u.Query().Get("state")
		if state == "" {
			t.Fatal("the form target carries no state")
		}
		callback := strings.TrimSuffix(root, "/") + "/app-manifest?code=cb-code-10&state=" + url.QueryEscape(state)
		resp, err = http.Get(callback)
		if err != nil {
			t.Fatalf("callback GET: %v", err)
		}
		resp.Body.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("the stage never opened the manifest page")
	}

	res := <-resCh
	if res.err != nil {
		t.Fatalf("the callback flow failed: %v", res.err)
	}
	if res.stop {
		t.Fatalf("the callback flow must complete the pair: %s", res.line)
	}
	mustContain(t, res.line, "verified (repo-scoped token minted for octo-org/repo)")
	confBody, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(confBody) != "GITHUB_APP_ID=123456\nQUEUE_BOT_USER=acme-widgets-factory[bot]\n" {
		t.Fatalf("conf content: %q", confBody)
	}
	if e.BotUser != "acme-widgets-factory[bot]" {
		t.Fatalf("BotUser after the run = %q, want the recorded slug", e.BotUser)
	}
}

// appRecoveryAPI serves GET /app with the given slug plus the mint
// routes: the stand-in for the /app-reading legs (slug backfill, fresh
// pair recovery — both sign an App JWT) and for the verification mint
// that follows them.
func appRecoveryAPI(t *testing.T, slug string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/app":
			fmt.Fprintf(w, `{"id":123456,"slug":%q}`, slug)
		case r.Method == "GET" && r.URL.Path == "/app/installations":
			fmt.Fprint(w, `[{"id":401,"account":{"login":"octo-org"}}]`)
		case r.Method == "POST" && strings.HasPrefix(r.URL.Path, "/app/installations/") &&
			strings.HasSuffix(r.URL.Path, "/access_tokens"):
			fmt.Fprint(w, `{"token":"tok-401"}`)
		default:
			fmt.Fprint(w, `{"name":"stub"}`)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("GITHUB_API", srv.URL)
}

// TestGitHubAppVerifyBackfillsBotUser pins the verify-stage backfill:
// a pair recorded by hand (the conf names no bot user) gains the
// QUEUE_BOT_USER line from the App's real slug before the mint probe,
// the run's Env is re-addressed in-run, and the line stays in the conf
// after the pass.
func TestGitHubAppVerifyBackfillsBotUser(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appWriteFile(t, conf, []byte("GITHUB_APP_ID=123456\n"), 0o600)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	appRecoveryAPI(t, "acme-factory-agent")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	line, _, stop, err := githubAppSetupStage(e, "octo-org/repo", SetupOptions{}, sp)
	if err != nil {
		t.Fatal(err)
	}
	if stop {
		t.Fatalf("the verified pass must not stop:\n%s", line)
	}
	mustContain(t, line, "credentials verified")
	if e.BotUser != "acme-factory-agent[bot]" {
		t.Fatalf("bot user after the run = %q, want the recovered slug's", e.BotUser)
	}
	body, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "GITHUB_APP_ID=123456\nQUEUE_BOT_USER=acme-factory-agent[bot]\n" {
		t.Fatalf("conf content: %q", body)
	}
}

// TestGitHubAppVerifyBackfillCheckReadOnly pins the --check gate: a
// check run never recovers a slug and never writes a conf line, even
// with a perfectly recoverable one on offer — read-only stays
// read-only.
func TestGitHubAppVerifyBackfillCheckReadOnly(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appWriteFile(t, conf, []byte("GITHUB_APP_ID=123456\n"), 0o600)
	appWriteFile(t, key, appTestPEM(t), 0o600)
	appRecoveryAPI(t, "acme-factory-agent")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	line, _, _, err := appStageRun(e, "octo-org/repo", SetupOptions{Check: true})
	if err != nil {
		t.Fatal(err)
	}
	mustContain(t, line, "credentials verified")
	if strings.Contains(buf.String(), "QUEUE_BOT_USER") {
		t.Fatalf("a check run must not record the bot line:\n%s", buf.String())
	}
	body, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "GITHUB_APP_ID=123456\n" {
		t.Fatalf("check run mutated the conf: %q", body)
	}
}

// TestGitHubAppFreshPairRecoversSlug pins the fresh-pair recovery: a
// conversion response without a slug writes the key first, reads the
// slug off GET /app with the just-written key, records the two-line
// conf and re-addresses the run's bot user in-run.
func TestGitHubAppFreshPairRecoversSlug(t *testing.T) {
	e, conf, key := appStageSetup(t)
	appRecoveryAPI(t, "acme-factory-agent")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	line, _, stop, err := appFinishFresh(e, "octo-org/repo", "123456", "", appTestPEM(t), sp)
	if err != nil {
		t.Fatal(err)
	}
	if stop {
		t.Fatalf("the recorded pair must verify:\n%s", line)
	}
	mustContain(t, line, "pair recorded")
	mustContain(t, line, "verified (repo-scoped token minted for octo-org/repo)")
	if e.BotUser != "acme-factory-agent[bot]" {
		t.Fatalf("bot user after the run = %q, want the recovered slug's", e.BotUser)
	}
	body, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "GITHUB_APP_ID=123456\nQUEUE_BOT_USER=acme-factory-agent[bot]\n" {
		t.Fatalf("conf content: %q", body)
	}
	keyBody, err := os.ReadFile(key)
	if err != nil || !bytes.Equal(keyBody, appTestPEM(t)) {
		t.Fatalf("the key file must carry the recorded key: %v", err)
	}
}

// TestGitHubAppFreshPairSlugRefusalHints pins the refusal: the API
// carries no slug — the pair still records resumably (conf one-line),
// the bot user stays the documented fallback, and the hint names the
// hand fix; the pass never fails over a missing slug.
func TestGitHubAppFreshPairSlugRefusalHints(t *testing.T) {
	e, conf, _ := appStageSetup(t)
	appMintStub(t, `[{"id":401,"account":{"login":"octo-org"}}]`)
	buf := new(bytes.Buffer)
	pinSetupHooks(t, nil, buf, false)

	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	line, _, stop, err := appFinishFresh(e, "octo-org/repo", "123456", "", appTestPEM(t), sp)
	if err != nil {
		t.Fatal(err)
	}
	if stop {
		t.Fatalf("a slug refusal is a hint, never a stop:\n%s", line)
	}
	mustContain(t, line, "pair recorded")
	mustContain(t, buf.String(), "could not recover the App slug")
	mustContain(t, buf.String(), "set QUEUE_BOT_USER=<app slug>[bot] by hand")
	body, err := os.ReadFile(conf)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "GITHUB_APP_ID=123456\n" {
		t.Fatalf("conf content: %q", body)
	}
}

// TestGitHubAppManifestFlowConversionsNon201IsLoud replaces the
// conversions stand-in's 201 with a 422: the failure is loud (status
// and body snippet in the prompts), nothing is recorded, the manual
// leg takes over and aborts on the empty stdin, and the pass stops
// with the action row.
func TestGitHubAppManifestFlowConversionsNon201IsLoud(t *testing.T) {
	e, conf, _ := appStageSetup(t)
	base, got := startConversions(t, appConversionCase{
		status: http.StatusUnprocessableEntity,
		body:   `{"message":"Invalid code"}`,
	})
	pinAppAPI(t, base)
	answers := promptAnswersFile(t, "bad-code\n\n\n")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)

	line, step, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r := waitRequest(t, got)
	if r.URL.Path != "/app-manifests/bad-code/conversions" {
		t.Fatalf("conversions path: %s", r.URL.Path)
	}
	if len(got) != 0 {
		t.Fatalf("exactly one conversion is allowed, %d more arrived", len(got)+1)
	}
	if !stop {
		t.Fatal("a refused conversion must stop the pass")
	}
	mustContain(t, buf.String(), "conversions returned 422")
	mustContain(t, buf.String(), "Invalid code")
	mustContain(t, line, "no pair recorded")
	if step.fix != "create the App and record the pair by hand, then re-run factory setup" {
		t.Fatalf("unexpected fix: %q", step.fix)
	}
	mustNotExist(t, conf, "the conf file")
}

// TestGitHubAppManifestFlowStateMismatchPaste pastes a full callback
// URL whose state cannot be this run's nonce: the flow refuses it
// before any conversion — no POST happens, the manual leg aborts, the
// pass stops.
func TestGitHubAppManifestFlowStateMismatchPaste(t *testing.T) {
	e, conf, _ := appStageSetup(t)
	base, got := startConversions(t, appConversionCase{status: http.StatusCreated, body: "{}"})
	pinAppAPI(t, base)
	answers := promptAnswersFile(t,
		"http://127.0.0.1:1/app-manifest?code=stolen-code&state=deadbeef\n\n\n")
	buf := new(bytes.Buffer)
	pinSetupHooks(t, answers, buf, true)

	_, _, stop, err := appStageRun(e, "octo-org/repo", SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !stop {
		t.Fatal("a state mismatch must stop the pass")
	}
	mustContain(t, buf.String(), "the pasted callback's state does not match this run's registration")
	if len(got) != 0 {
		t.Fatal("a refused callback must never reach the conversions endpoint")
	}
	mustNotExist(t, conf, "the conf file")
}

// TestAppCallbackParts covers the paste parser: a callback URL yields
// code and state, a bare code yields itself with no state, an empty
// line is not ok.
func TestAppCallbackParts(t *testing.T) {
	code, state, ok := appCallbackParts(" http://127.0.0.1:1/app-manifest?code=c1&state=s1 ")
	if !ok || code != "c1" || state != "s1" {
		t.Fatalf("URL paste: %q %q %v", code, state, ok)
	}
	code, state, ok = appCallbackParts("c2")
	if !ok || code != "c2" || state != "" {
		t.Fatalf("bare code: %q %q %v", code, state, ok)
	}
	if _, _, ok = appCallbackParts(""); ok {
		t.Fatal("an empty paste must not count")
	}
}

// TestAppPEMFromWire covers the two wire shapes: base64 wrapping
// decodes to the PEM, a raw body stays as is — both land as the same
// bytes.
func TestAppPEMFromWire(t *testing.T) {
	raw := "-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n"
	if got := appPEMFromWire(base64.StdEncoding.EncodeToString([]byte(raw))); string(got) != raw {
		t.Fatalf("base64 wire: %q", got)
	}
	if got := appPEMFromWire(raw); string(got) != raw {
		t.Fatalf("raw wire: %q", got)
	}
}

// TestGitHubAppPairValidationShapes checks the offline pair gate
// directly: a garbage PEM is refused before any child process, a sound
// one passes sanity, and the built-in jwt leg dies on a non-numeric id
// while signing any numeric one with a sound key — a wrong pairing
// (an id this key does not belong to) only shows at the token mint,
// where the installation resolution runs, never offline.
func TestGitHubAppPairValidationShapes(t *testing.T) {
	if err := appKeySanity([]byte("not a pem")); err == nil {
		t.Fatal("garbage must not parse")
	}
	if err := appKeySanity(appTestPEM(t)); err != nil {
		t.Fatalf("a sound key must pass sanity: %v", err)
	}
	if err := appValidatePair("not-a-number", appTestPEM(t)); err == nil {
		t.Fatal("a non-numeric id must not validate")
	}
	if err := appValidatePair("999999", []byte("-----BEGIN RSA PRIVATE KEY-----\nabc\n-----END RSA PRIVATE KEY-----\n")); err == nil {
		t.Fatal("an un-signable key must not validate")
	}
	if err := appValidatePair("999999", appTestPEM(t)); err != nil {
		t.Fatalf("a numeric id with a sound key must pass the offline gate: %v", err)
	}
}

// TestAppNonceShapes checks the state nonce: hex, 32 chars, unique
// across draws — the shape the callback comparison relies on.
func TestAppNonceShapes(t *testing.T) {
	a, err := appNonce()
	if err != nil {
		t.Fatal(err)
	}
	b, err := appNonce()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || len(b) != 32 {
		t.Fatalf("nonce length: %d %d", len(a), len(b))
	}
	for _, n := range []byte(a + b) {
		if !strings.ContainsRune("0123456789abcdef", rune(n)) {
			t.Fatalf("nonce is not hex: %s", a+b)
		}
	}
	if subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 {
		t.Fatal("two draws must differ")
	}
}

// TestGitHubAppDeriveName pins the name derivation: the owner-generic
// shape (<owner>-factory-agent — the repo part never leaks in, an App
// outlives the repo it happened to be created from), the documented
// 34-character cap with a trailing-hyphen strip, collapsing repeats,
// and the fallback when nothing legible survives.
func TestGitHubAppDeriveName(t *testing.T) {
	for _, tc := range []struct {
		repo, want string
	}{
		{"octo-org/repo", "octo-org-factory-agent"},
		{"acme/industrial-widget-systems", "acme-factory-agent"},
		{"aaaaaaaaaaaaaaaaaaaaaaaa-cccccccc/whatever", "aaaaaaaaaaaaaaaaaaaaaaaa-cccccccc"},
		{"acme//my--repo  name", "acme-factory-agent"},
		{"", "factory-agent"},
		{"///", "factory-agent"},
	} {
		if got := appDeriveName(tc.repo); got != tc.want {
			t.Fatalf("appDeriveName(%q) = %q, want %q", tc.repo, got, tc.want)
		}
		if got := appDeriveName(tc.repo); len(got) > appMaxAppName || strings.HasSuffix(got, "-") {
			t.Fatalf("appDeriveName(%q) = %q exceeds the shape guarantees", tc.repo, got)
		}
	}
}

// TestAppInstallationLinePinsConfID pins the setup probe's conf pin
// (#970): with the ambient GITHUB_APP_ID unset, the mint argv carries
// --app-id read back from the recorded conf, so a helper predating the
// GITHUB_APP_CONF ring still signs with the recorded pair. The stub
// keys on the argv id and reports the not-installed die — without the
// pin the stub would only see an empty env and mint successfully.
func TestAppInstallationLinePinsConfID(t *testing.T) {
	e, conf, _ := appStageSetup(t)
	appWriteFile(t, conf, []byte("GITHUB_APP_ID=222222\n"), 0o644)
	line := appInstallationLine(e, "octo-org/repo")
	if !strings.Contains(line, "app: not installed on octo-org/repo") {
		t.Fatalf("the conf id never reached the stub (env-only argv would mint):\n%s", line)
	}
}

// TestAppInstallationLineEnvIDShunsConfPin mirrors the helper's own
// precedence: an ambient GITHUB_APP_ID keeps the pin out of the argv
// (the conf id is only a fallback), so the stub mints from the env and
// never hears about the conf.
func TestAppInstallationLineEnvIDShunsConfPin(t *testing.T) {
	e, conf, _ := appStageSetup(t)
	t.Setenv("GITHUB_APP_ID", "987654")
	appWriteFile(t, conf, []byte("GITHUB_APP_ID=222222\n"), 0o644)
	line := appInstallationLine(e, "octo-org/repo")
	want := "app: installed on octo-org/repo (installation token minted)"
	if line != want {
		t.Fatalf("the env id must suppress the conf pin:\nwant: %s\ngot:  %s", want, line)
	}
}
