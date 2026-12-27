// The #889 GitHub App helper tests: every Run() mode driven against an
// httptest GitHub API stub with a generated RSA fixture key — mode
// dispatch and usage exits, the token-mode flag loop, the config gate
// ladder (env, --app-id, conf-file parsing, key-file fallback), the
// JWT window and signature, token minting (installation id, owner
// resolution, repo verify, ambiguity errors), freshness per call and
// the no-persistence guarantee.
package ghapp

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// testKey is the fixture private key generated once for the package;
// testPEM its PKCS#1 encoding.
var (
	testKey *rsa.PrivateKey
	testPEM []byte
)

func TestMain(m *testing.M) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	testKey = key
	testPEM = pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	os.Exit(m.Run())
}

// verifyJWT parses a helper-signed JWT, checks the exact header bytes
// and the RS256 signature against the fixture key, and returns the
// payload trio.
func verifyJWT(t *testing.T, tok string) (iss string, iat, exp int64) {
	t.Helper()
	segs := strings.Split(tok, ".")
	if len(segs) != 3 {
		t.Errorf("JWT segments: got %d, want 3", len(segs))
		return "", 0, 0
	}
	header, err := base64.RawURLEncoding.DecodeString(segs[0])
	payloadRaw, err2 := base64.RawURLEncoding.DecodeString(segs[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(segs[2])
	if err != nil || err2 != nil || err3 != nil {
		t.Errorf("JWT b64url decode: %v %v %v", err, err2, err3)
		return "", 0, 0
	}
	if string(header) != `{"alg":"RS256","typ":"JWT"}` {
		t.Errorf("JWT header: got %s", header)
	}
	if strings.ContainsAny(tok, "=+/") {
		t.Errorf("JWT not unpadded base64url: %q", tok)
	}
	sum := sha256.Sum256([]byte(segs[0] + "." + segs[1]))
	if err := rsa.VerifyPKCS1v15(&testKey.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		t.Errorf("JWT signature does not verify: %v", err)
	}
	var payload struct {
		Iss string `json:"iss"`
		Iat int64  `json:"iat"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payloadRaw, &payload); err != nil {
		t.Errorf("JWT payload: %v", err)
	}
	return payload.Iss, payload.Iat, payload.Exp
}

// stubAPI stands in for the GitHub API: the installations list serves
// a literal JSON body, each access_tokens POST mints tok-1, tok-2, …,
// and /repos/<repo> answers with a per-path or default status. Every
// Authorization header it sees is format-checked (JWT ones verified
// against the fixture key) and every request recorded for call-site
// asserts.
type stubAPI struct {
	srv        *httptest.Server
	mu         sync.Mutex
	mints      int
	lastIss    string
	calls      []string
	auths      map[string]string // Authorization per "METHOD /path" (last wins)
	bodies     map[string]string // request body per POST path
	insts      string
	instStatus int            // when non-zero, forced status for the installations GET
	repos      map[string]int // status per /repos/X path, default 200
	reposBody  map[string]string
	reposReset map[string]string // x-ratelimit-reset per /repos/X path
}

func newStubAPI(t *testing.T, insts string) *stubAPI {
	s := &stubAPI{
		insts:      insts,
		auths:      map[string]string{},
		bodies:     map[string]string{},
		repos:      map[string]int{},
		reposBody:  map[string]string{},
		reposReset: map[string]string{},
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.handle(t)))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *stubAPI) handle(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("stub read body %s %s: %v", r.Method, r.URL.Path, err)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		call := r.Method + " " + r.URL.Path
		s.calls = append(s.calls, call)
		s.auths[call] = r.Header.Get("Authorization")
		if len(body) > 0 {
			s.bodies[call] = string(body)
		}
		bearer := strings.TrimPrefix(s.auths[call], "Bearer ")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/app/installations":
			if r.URL.RawQuery != "per_page=100" {
				t.Errorf("installations query: got %q, want per_page=100", r.URL.RawQuery)
			}
			iss, _, _ := verifyJWT(t, bearer)
			s.lastIss = iss
			if s.instStatus != 0 {
				w.WriteHeader(s.instStatus)
				return
			}
			fmt.Fprint(w, s.insts)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/app/installations/") && strings.HasSuffix(r.URL.Path, "/access_tokens"):
			if b := s.bodies[call]; b != "{}" {
				t.Errorf("access_tokens body: got %q, want {}", b)
			}
			s.lastIss, _, _ = verifyJWT(t, bearer)
			s.mints++
			fmt.Fprintf(w, `{"token":"tok-%d"}`, s.mints)
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/repos/"):
			if want := "Bearer tok-" + strconv.Itoa(s.mints); s.auths[call] != want {
				t.Errorf("repos Authorization: got %q, want %q", s.auths[call], want)
			}
			code, ok := s.repos[r.URL.Path]
			if !ok {
				code = http.StatusOK
			}
			if reset := s.reposReset[r.URL.Path]; reset != "" {
				w.Header().Set("x-ratelimit-reset", reset)
			}
			w.WriteHeader(code)
			fmt.Fprint(w, s.reposBody[r.URL.Path])
		default:
			t.Errorf("unexpected stub call %s %s", r.Method, r.URL.Path)
			http.Error(w, "stub 404", http.StatusNotFound)
		}
	}
}

func (s *stubAPI) count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// useKey writes the fixture PEM into a fresh temp file and returns its
// path.
func useKey(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.pem")
	if err := os.WriteFile(path, testPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// envWith maps keys for Options.Environ: absent keys are unset (the
// real process environment is never consulted — tests stay hermetic).
func envWith(vals map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vals[k]
		return v, ok
	}
}

// appOpts is the baseline wiring: app id 1234, fixture key, stub API,
// an empty home (no host fallbacks unless a test plants them).
func appOpts(t *testing.T, s *stubAPI, extra map[string]string) Options {
	vals := map[string]string{
		"GITHUB_APP_ID":       "1234",
		"GITHUB_APP_KEY_FILE": useKey(t),
		"GITHUB_API":          s.srv.URL,
	}
	for k, v := range extra {
		vals[k] = v
	}
	return Options{Environ: envWith(vals), Home: t.TempDir()}
}

const usageLine = "usage: factory ghapp <jwt|token|credential|gh> [--repo OWNER/NAME] [--installation-id ID] [--app-id ID]\n" +
	"  credential expects the git credential protocol on stdin (action as $1).\n"

func TestUsageForms(t *testing.T) {
	for _, args := range [][]string{
		nil,
		{"help"}, {"-h"}, {"--help"}, {"usage"},
		// Token-mode -h answers usage without ever touching the gate.
		{"token", "-h"},
		{"token", "--repo", "o/r", "-h"},
	} {
		out, errMsg, code := Run(args, Options{})
		if code != 0 {
			t.Fatalf("exit code for %v: want 0, got %d", args, code)
		}
		if out != usageLine {
			t.Fatalf("usage for %v:\nwant: %q\ngot:  %q", args, usageLine, out)
		}
		if errMsg != "" {
			t.Fatalf("stderr for %v: want empty, got %q", args, errMsg)
		}
	}
	// The label rides on Options.Prog; empty means the default verb.
	out, _, _ := Run([]string{"help"}, Options{Prog: "factory --verbose ghapp"})
	if want := strings.Replace(usageLine, "usage: factory ghapp", "usage: factory --verbose ghapp", 1); out != want {
		t.Fatalf("prog override usage:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestUnknownMode(t *testing.T) {
	for _, args := range [][]string{{"sudo"}, {"tokin"}} {
		out, errMsg, code := Run(args, Options{})
		if code != 1 {
			t.Fatalf("exit code for %v: want 1, got %d", args, code)
		}
		if out != "" {
			t.Fatalf("stdout for %v: want empty, got %q", args, out)
		}
		if want := "ghapp: ERROR: unknown mode: " + args[0] + " (jwt|token|credential|gh)\n"; errMsg != want {
			t.Fatalf("stderr for %v:\nwant: %q\ngot:  %q", args, want, errMsg)
		}
	}
}

// Token-flag errors must fire before the config gate: nothing is set
// here, yet the messages are the flag-loop ones.
func TestTokenFlagErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"token", "--bogus"}, "unknown option: --bogus"},
		{[]string{"token", "--repo"}, "--repo needs a value"},
		{[]string{"token", "--repo", "o/r", "--installation-id"}, "--installation-id needs a value"},
	} {
		out, errMsg, code := Run(tc.args, Options{})
		if code != 1 {
			t.Fatalf("exit code for %v: want 1, got %d", tc.args, code)
		}
		if out != "" {
			t.Fatalf("stdout for %v: want empty, got %q", tc.args, out)
		}
		if want := "ghapp: ERROR: " + tc.want + "\n"; errMsg != want {
			t.Fatalf("stderr for %v:\nwant: %q\ngot:  %q", tc.args, want, errMsg)
		}
	}
}

func TestJWTMode(t *testing.T) {
	s := newStubAPI(t, "[]")
	now := time.Unix(1700000000, 0)
	out, errMsg, code := Run([]string{"jwt"}, Options{
		Environ: envWith(map[string]string{
			"GITHUB_APP_ID":       "1234",
			"GITHUB_APP_KEY_FILE": useKey(t),
			"GITHUB_API":          s.srv.URL,
		}),
		Home:  t.TempDir(),
		Now:   func() time.Time { return now },
		Stdin: strings.NewReader(""),
	})
	if code != 0 || errMsg != "" {
		t.Fatalf("jwt run: code %d, stderr %q", code, errMsg)
	}
	token := strings.TrimSuffix(out, "\n")
	iss, iat, exp := verifyJWT(t, token)
	if iss != "1234" {
		t.Fatalf("JWT iss: want 1234, got %q", iss)
	}
	if iat != 1699999940 || exp != 1700000540 {
		t.Fatalf("JWT window with now=1700000000: want iat 1699999940 exp 1700000540, got %d/%d", iat, exp)
	}
	if out != token+"\n" {
		t.Fatalf("jwt stdout not exactly one newline-terminated token: %q", out)
	}
	// The JWT never touches the API.
	if n := s.count("POST"); n != 0 {
		t.Fatalf("jwt mode made %d POSTs", n)
	}
}

func TestJWTKeyGateOrder(t *testing.T) {
	// Readable but garbage key: the gate passes it, signing fails with
	// the openssl-mapped verdict.
	path := filepath.Join(t.TempDir(), "garbage.pem")
	os.WriteFile(path, []byte("definitely not a key\n"), 0o600)
	opts := Options{Environ: envWith(map[string]string{
		"GITHUB_APP_ID":       "1234",
		"GITHUB_APP_KEY_FILE": path,
	}), Home: t.TempDir()}
	_, errMsg, code := Run([]string{"jwt"}, opts)
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if want := "ghapp: ERROR: failed to sign JWT with " + path + "\n"; errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestPKCS8KeyAccepted(t *testing.T) {
	// The PKCS#8 "PRIVATE KEY" label signs too — openssl sometimes
	// hands that shape over.
	der, err := x509.MarshalPKCS8PrivateKey(testKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app8.pem")
	os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	out, errMsg, code := Run([]string{"jwt"}, Options{
		Environ: envWith(map[string]string{"GITHUB_APP_ID": "1234", "GITHUB_APP_KEY_FILE": path}),
		Home:    t.TempDir(),
	})
	if code != 0 || errMsg != "" {
		t.Fatalf("jwt run: code %d, stderr %q", code, errMsg)
	}
	if iss, _, _ := verifyJWT(t, strings.TrimSuffix(out, "\n")); iss != "1234" {
		t.Fatalf("jwt iss: want 1234, got %q", iss)
	}
}

func TestNonRSAKeyRejected(t *testing.T) {
	// PKCS#8 carries any algorithm; only RSA signs App JWTs.
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(ecKey)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ec.pem")
	os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
	_, errMsg, code := Run([]string{"jwt"}, Options{
		Environ: envWith(map[string]string{"GITHUB_APP_ID": "1234", "GITHUB_APP_KEY_FILE": path}),
		Home:    t.TempDir(),
	})
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if want := "ghapp: ERROR: failed to sign JWT with " + path + "\n"; errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestTokenWithInstallationID(t *testing.T) {
	s := newStubAPI(t, "[]")
	out, errMsg, code := Run([]string{"token", "--installation-id", "42"}, appOpts(t, s, nil))
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if out != "tok-1\n" {
		t.Fatalf("stdout: want \"tok-1\\n\", got %q", out)
	}
	// --installation-id skips resolution entirely: one POST, no GET.
	if len(s.calls) != 1 || s.calls[0] != "POST /app/installations/42/access_tokens" {
		t.Fatalf("calls: %v", s.calls)
	}
	if s.lastIss != "1234" {
		t.Fatalf("mint JWT iss: want 1234, got %q", s.lastIss)
	}
}

func TestTokenFlagsAndBody(t *testing.T) {
	s := newStubAPI(t, `[{"id":42,"account":{"login":"octo"}}]`)
	out, errMsg, code := Run([]string{"token", "--installation-id", "42"}, appOpts(t, s, nil))
	if code != 0 || errMsg != "" || out != "tok-1\n" {
		t.Fatalf("token run: code %d, stderr %q, stdout %q", code, errMsg, out)
	}
	if body := s.bodies["POST /app/installations/42/access_tokens"]; body != "{}" {
		t.Fatalf("access_tokens body: got %q", body)
	}
}

func TestTokenResolvesByRepoOwner(t *testing.T) {
	s := newStubAPI(t, `[{"id":11,"account":{"login":"alice"}},{"id":22,"account":{"login":"octo-org"}}]`)
	out, errMsg, code := Run([]string{"token", "--repo", "Octo-Org/web"}, appOpts(t, s, nil))
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if out != "tok-1\n" {
		t.Fatalf("stdout: got %q", out)
	}
	verifyJWT(t, strings.TrimPrefix(s.auths["GET /app/installations"], "Bearer "))
	if s.lastIss != "1234" {
		t.Fatalf("resolution JWT iss: want 1234, got %q", s.lastIss)
	}
	if len(s.calls) != 3 ||
		s.calls[0] != "GET /app/installations" ||
		s.calls[1] != "POST /app/installations/22/access_tokens" ||
		s.calls[2] != "GET /repos/Octo-Org/web" {
		t.Fatalf("calls: %v", s.calls)
	}
}

func TestTokenPicksSingleInstallation(t *testing.T) {
	s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
	out, errMsg, code := Run([]string{"token"}, appOpts(t, s, nil))
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if out != "tok-1\n" {
		t.Fatalf("stdout: got %q", out)
	}
	if s.count("POST /app/installations/73/access_tokens") != 1 {
		t.Fatalf("calls: %v", s.calls)
	}
}

func TestTokenAmbiguous(t *testing.T) {
	for _, tc := range []struct {
		insts string
		want  string
	}{{
		insts: `[{"id":1,"account":{"login":"alice"}},{"id":2,"account":{"login":"bob"}}]`,
		want:  "ambiguous installation: use --installation-id or --repo (installed for: alice bob )",
	}, {
		insts: `[]`,
		want:  "ambiguous installation: use --installation-id or --repo (installed for: )",
	}, {
		// A null account prints as python's None.
		insts: `[{"id":1,"account":{"login":"alice"}},{"id":2,"account":null}]`,
		want:  "ambiguous installation: use --installation-id or --repo (installed for: alice None )",
	}} {
		s := newStubAPI(t, tc.insts)
		_, errMsg, code := Run([]string{"token"}, appOpts(t, s, nil))
		if code != 1 {
			t.Fatalf("exit code for %s: want 1, got %d", tc.insts, code)
		}
		if want := "ghapp: ERROR: " + tc.want + "\n"; errMsg != want {
			t.Fatalf("stderr for %s:\nwant: %q\ngot:  %q", tc.insts, want, errMsg)
		}
		// No token is minted on an ambiguity.
		if s.count("POST") != 0 {
			t.Fatalf("ambiguous run minted: %v", s.calls)
		}
	}
}

func TestTokenOwnerNotInstalled(t *testing.T) {
	s := newStubAPI(t, `[{"id":1,"account":{"login":"alice"}},{"id":2,"account":{"login":"bob"}}]`)
	_, errMsg, code := Run([]string{"token", "--repo", "zzz/app"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	want := "ghapp: ERROR: App is not installed for 'zzz' (installed for: alice bob )\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestTokenInvalidRepoShortPath(t *testing.T) {
	s := newStubAPI(t, "[]")
	_, errMsg, code := Run([]string{"token", "--repo", "noslash"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	want := "ghapp: ERROR: invalid repo: noslash (expected OWNER/NAME)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
	// The repo shape dies before any API call.
	if len(s.calls) != 0 {
		t.Fatalf("calls: %v", s.calls)
	}
}

func TestTokenRepoNotReachable(t *testing.T) {
	s := newStubAPI(t, `[{"id":1,"account":{"login":"aaa"}}]`)
	s.repos["/repos/aaa/bbb"] = http.StatusNotFound
	out, errMsg, code := Run([]string{"token", "--repo", "aaa/bbb"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	want := "ghapp: ERROR: token cannot reach aaa/bbb (grant repository access to the App, or check OWNER/NAME)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}

func TestTokenRepoRateLimited(t *testing.T) {
	// A rate-limit 403 shares the refusal's status and only the body
	// names the quota: the die must report the rate limit and the
	// reset window, never "token cannot reach" / "not installed".
	s := newStubAPI(t, `[{"id":1,"account":{"login":"aaa"}}]`)
	s.repos["/repos/aaa/bbb"] = http.StatusForbidden
	s.reposBody["/repos/aaa/bbb"] = "API rate limit exceeded for installation ID 186818739"
	s.reposReset["/repos/aaa/bbb"] = "1798338664"
	out, errMsg, code := Run([]string{"token", "--repo", "aaa/bbb"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	for _, want := range []string{"rate limit", "quota resets at"} {
		if !strings.Contains(errMsg, want) {
			t.Fatalf("stderr misses %q:\n%s", want, errMsg)
		}
	}
	for _, banned := range []string{"token cannot reach", "App is not installed for"} {
		if strings.Contains(errMsg, banned) {
			t.Fatalf("stderr misreports %q:\n%s", banned, errMsg)
		}
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}

func TestTokenRepoRateLimitedNoReset(t *testing.T) {
	// A rate-limit 403 with no x-ratelimit-reset header: the die must
	// carry the bare wait-out text — never a zero-epoch 1970 window.
	s := newStubAPI(t, `[{"id":1,"account":{"login":"aaa"}}]`)
	s.repos["/repos/aaa/bbb"] = http.StatusForbidden
	s.reposBody["/repos/aaa/bbb"] = "API rate limit exceeded for installation ID 186818739"
	out, errMsg, code := Run([]string{"token", "--repo", "aaa/bbb"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if !strings.Contains(errMsg, "wait out the reset window") {
		t.Fatalf("stderr misses the bare wait-out die:\n%s", errMsg)
	}
	for _, banned := range []string{"quota resets at", "1970", "token cannot reach", "App is not installed for"} {
		if strings.Contains(errMsg, banned) {
			t.Fatalf("stderr misreports %q:\n%s", banned, errMsg)
		}
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}

func TestTokenRepoForbiddenNotRateLimited(t *testing.T) {
	// A 403 that no longer names a quota keeps the reach die verbatim.
	s := newStubAPI(t, `[{"id":1,"account":{"login":"aaa"}}]`)
	s.repos["/repos/aaa/bbb"] = http.StatusForbidden
	s.reposBody["/repos/aaa/bbb"] = "Resource not accessible by integration"
	out, errMsg, code := Run([]string{"token", "--repo", "aaa/bbb"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	want := "ghapp: ERROR: token cannot reach aaa/bbb (grant repository access to the App, or check OWNER/NAME)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
}

func TestAPIFailureMessage(t *testing.T) {
	// A dead API: the transport-level verdict, the script's curl -f one.
	s := newStubAPI(t, "[]")
	s.srv.Close()
	_, errMsg, code := Run([]string{"token", "--installation-id", "1"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	want := "ghapp: ERROR: API call failed: POST " + s.srv.URL + "/app/installations/1/access_tokens (check network, key validity and clock)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestTokenIsFreshPerCall(t *testing.T) {
	s := newStubAPI(t, `[{"id":1,"account":{"login":"solo"}}]`)
	opts := appOpts(t, s, nil)
	first, _, code1 := Run([]string{"token"}, opts)
	second, _, code2 := Run([]string{"token"}, opts)
	if code1 != 0 || code2 != 0 {
		t.Fatalf("exit codes: %d/%d", code1, code2)
	}
	if first != "tok-1\n" || second != "tok-2\n" {
		t.Fatalf("outputs: %q then %q", first, second)
	}
	if s.mints != 2 {
		t.Fatalf("mints: want 2, got %d", s.mints)
	}
}

func TestAppIDPrecedence(t *testing.T) {
	// --app-id beats the env value in token mode.
	s := newStubAPI(t, "[]")
	out, errMsg, code := Run([]string{"token", "--app-id", "555", "--installation-id", "1"}, appOpts(t, s, map[string]string{"GITHUB_APP_ID": "999"}))
	if code != 0 || errMsg != "" || out != "tok-1\n" {
		t.Fatalf("token run: code %d, stderr %q, stdout %q", code, errMsg, out)
	}
	if s.lastIss != "555" {
		t.Fatalf("mint JWT iss: want 555, got %q", s.lastIss)
	}
}

func TestTokenWritesNothingAndReadsConfFallback(t *testing.T) {
	home := t.TempDir()
	oh := filepath.Join(home, ".config", "openhands")
	os.MkdirAll(oh, 0o755)
	confPath := filepath.Join(oh, "github-app.conf")
	pemPath := filepath.Join(oh, "github-app.pem")
	os.WriteFile(confPath, []byte("GITHUB_APP_ID=5678\nother=keep\n"), 0o644)
	os.WriteFile(pemPath, testPEM, 0o600)
	s := newStubAPI(t, `[{"id":9,"account":{"login":"solo"}}]`)
	// No env at all: config comes from the host conf file, the key from
	// the host pem fallback (the default key path is unreadable).
	out, errMsg, code := Run([]string{"token"}, Options{Environ: envWith(map[string]string{"GITHUB_API": s.srv.URL}), Home: home})
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if out != "tok-1\n" {
		t.Fatalf("stdout: got %q", out)
	}
	if s.lastIss != "5678" {
		t.Fatalf("mint JWT iss: want 5678 (conf), got %q", s.lastIss)
	}
	// Nothing was persisted anywhere: only the two planted files remain.
	var files []string
	filepath.WalkDir(home, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			t.Fatalf("walk %s: %v", p, err)
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(home, p)
			files = append(files, rel)
		}
		return nil
	})
	sort.Strings(files)
	want := []string{
		".config/openhands/github-app.conf",
		".config/openhands/github-app.pem",
	}
	if strings.Join(files, ",") != strings.Join(want, ",") {
		t.Fatalf("persisted files: got %v, want %v", files, want)
	}
}

func TestConfValueStripsAnywhere(t *testing.T) {
	// tr -d "\"'[:space:]": quotes and whitespace vanish wherever they
	// sit, not only at the edges.
	home := t.TempDir()
	oh := filepath.Join(home, ".config", "openhands")
	os.MkdirAll(oh, 0o755)
	os.WriteFile(filepath.Join(oh, "github-app.conf"), []byte("noise=1\nGITHUB_APP_ID='4 5\t6\"78\n"), 0o644)
	os.WriteFile(filepath.Join(oh, "github-app.pem"), testPEM, 0o600)
	s := newStubAPI(t, `[{"id":9,"account":{"login":"solo"}}]`)
	_, errMsg, code := Run([]string{"token"}, Options{Environ: envWith(map[string]string{"GITHUB_API": s.srv.URL}), Home: home})
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if s.lastIss != "45678" {
		t.Fatalf("conf app id: want 45678, got %q", s.lastIss)
	}
}

// TestConfRingPrecedence pins the GITHUB_APP_CONF ring (#970): when the
// ambient GITHUB_APP_ID is unset, the conf the run names feeds the
// token mint ahead of the host conf under Home; a non-empty ambient
// id keeps the conf out of the picture; and the token-mode --app-id
// flag wins even then — mirroring the bash helper's ring.
func TestConfRingPrecedence(t *testing.T) {
	s := newStubAPI(t, `[{"id":9,"account":{"login":"solo"}}]`)
	ringConf := func(id string) string {
		path := filepath.Join(t.TempDir(), "e2e-app.conf")
		os.WriteFile(path, []byte("GITHUB_APP_ID="+id+"\n"), 0o644)
		return path
	}

	t.Run("ring conf beats host conf", func(t *testing.T) {
		home := t.TempDir()
		oh := filepath.Join(home, ".config", "openhands")
		os.MkdirAll(oh, 0o755)
		os.WriteFile(filepath.Join(oh, "github-app.conf"), []byte("GITHUB_APP_ID=5678\n"), 0o644)
		os.WriteFile(filepath.Join(oh, "github-app.pem"), testPEM, 0o600)
		out, errMsg, code := Run([]string{"token"}, Options{Environ: envWith(map[string]string{
			"GITHUB_API":          s.srv.URL,
			"GITHUB_APP_KEY_FILE": useKey(t),
			"GITHUB_APP_CONF":     ringConf("222222"),
		}), Home: home})
		if code != 0 || errMsg != "" || out != "tok-1\n" {
			t.Fatalf("token run: code %d, stderr %q, stdout %q", code, errMsg, out)
		}
		if s.lastIss != "222222" {
			t.Fatalf("mint JWT iss: want 222222 (ring conf), got %q", s.lastIss)
		}
	})

	t.Run("env beats ring conf", func(t *testing.T) {
		_, errMsg, code := Run([]string{"token"}, appOpts(t, s, map[string]string{"GITHUB_APP_CONF": ringConf("222222")}))
		if code != 0 || errMsg != "" {
			t.Fatalf("token run: code %d, stderr %q", code, errMsg)
		}
		if s.lastIss != "1234" {
			t.Fatalf("mint JWT iss: want 1234 (ambient env), got %q", s.lastIss)
		}
	})

	t.Run("flag beats env and ring conf", func(t *testing.T) {
		_, errMsg, code := Run([]string{"token", "--app-id", "777", "--installation-id", "1"}, appOpts(t, s, map[string]string{"GITHUB_APP_CONF": ringConf("222222")}))
		if code != 0 || errMsg != "" {
			t.Fatalf("token run: code %d, stderr %q", code, errMsg)
		}
		if s.lastIss != "777" {
			t.Fatalf("mint JWT iss: want 777 (flag), got %q", s.lastIss)
		}
	})
}

func TestConfigGateErrors(t *testing.T) {
	unreadable := "private key not readable: %s (container: is it mounted read-only? host: is ~/.config/openhands/github-app.pem present with mode 600? see docs/github-app-opencode.md)"
	for _, tc := range []struct {
		name string
		env  map[string]string
		want string
	}{{
		name: "no app id anywhere",
		env:  nil,
		want: "GITHUB_APP_ID is not set (and no --app-id given, and neither GITHUB_APP_CONF nor ~/.config/openhands/github-app.conf supplies it)",
	}, {
		name: "non-numeric app id",
		env:  map[string]string{"GITHUB_APP_ID": "12a4"},
		want: "GITHUB_APP_ID must be numeric",
	}, {
		name: "key not readable, no fallback",
		env:  map[string]string{"GITHUB_APP_ID": "1234", "GITHUB_APP_KEY_FILE": "/nonexistent/app.pem"},
		want: fmt.Sprintf(unreadable, "/nonexistent/app.pem"),
	}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStubAPI(t, "[]")
			// A bare home with no host fallbacks: only the environment
			// (here: the test's map) can satisfy the gate.
			out, errMsg, code := Run([]string{"jwt"}, Options{Environ: envWith(tc.env), Home: t.TempDir()})
			if code != 1 {
				t.Fatalf("exit code: want 1, got %d", code)
			}
			if out != "" {
				t.Fatalf("stdout: want empty, got %q", out)
			}
			if want := "ghapp: ERROR: " + tc.want + "\n"; errMsg != want {
				t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
			}
			// The gate dies before any API call.
			if len(s.calls) != 0 {
				t.Fatalf("gate did not fire first: %v", s.calls)
			}
		})
	}
}

func TestKeyFileFallbackUsed(t *testing.T) {
	// Default key path unreadable, host pem available: minting succeeds.
	s := newStubAPI(t, "[]")
	opts := appOpts(t, s, map[string]string{"GITHUB_APP_KEY_FILE": "/nonexistent/app.pem"})
	home := opts.Home
	oh := filepath.Join(home, ".config", "openhands")
	os.MkdirAll(oh, 0o755)
	os.WriteFile(filepath.Join(oh, "github-app.pem"), testPEM, 0o600)
	out, errMsg, code := Run([]string{"jwt"}, opts)
	if code != 0 || errMsg != "" {
		t.Fatalf("jwt run: code %d, stderr %q", code, errMsg)
	}
	if iss, _, _ := verifyJWT(t, strings.TrimSuffix(out, "\n")); iss != "1234" {
		t.Fatalf("jwt iss: want 1234, got %q", iss)
	}
}

func TestParseInstallationsShapes(t *testing.T) {
	for _, tc := range []struct {
		name  string
		body  string
		want  []installation
		orErr string
	}{{
		name:  "null body is a parse failure",
		body:  `null`,
		orErr: "not an array of objects",
	}, {
		name:  "object body is a parse failure",
		body:  `{"id":1}`,
		orErr: "not an array of objects",
	}, {
		name:  "non-object element is a parse failure",
		body:  `[5]`,
		orErr: "not an array of objects",
	}, {
		name:  "missing id is a parse failure",
		body:  `[{"account":{"login":"x"}}]`,
		orErr: "installation without id",
	}, {
		name: "empty array is fine",
		body: `[]`,
		want: nil,
	}, {
		name: "login and numeric id",
		body: `[{"id":3417,"account":{"login":"octo-org"}}]`,
		want: []installation{{login: "octo-org", id: "3417"}},
	}, {
		name: "string id prints unquoted",
		body: `[{"id":"3417","account":{"login":"octo-org"}}]`,
		want: []installation{{login: "octo-org", id: "3417"}},
	}, {
		name: "null account and null login print None",
		body: `[{"id":1,"account":null},{"id":2,"account":{"login":null}}]`,
		want: []installation{{login: "None", id: "1"}, {login: "None", id: "2"}},
	}, {
		name: "null id prints None",
		body: `[{"id":null}]`,
		want: []installation{{login: "None", id: "None"}},
	}} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseInstallations([]byte(tc.body))
			if tc.orErr != "" {
				if err == nil {
					t.Fatalf("parseInstallations(%s): want error %q, got %+v", tc.body, tc.orErr, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseInstallations(%s): %v", tc.body, err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("parseInstallations(%s): got %+v, want %+v", tc.body, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("parseInstallations(%s)[%d]: got %+v, want %+v", tc.body, i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestGhChecksBinaryBeforeMinting(t *testing.T) {
	// Real lookup in a PATH without gh — the script's `command -v gh`.
	t.Setenv("PATH", "")
	s := newStubAPI(t, "[]")
	_, errMsg, code := Run([]string{"gh", "pr", "list"}, appOpts(t, s, nil))
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if want := "ghapp: ERROR: gh is not installed\n"; errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
	if len(s.calls) != 0 {
		t.Fatalf("gh-not-installed minted anyway: %v", s.calls)
	}
}

func TestGhRunsFreshToken(t *testing.T) {
	s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
	var gotArgs []string
	var gotToken string
	opts := appOpts(t, s, nil)
	// ExecGH replaces the whole run and mints first; LookGH is never
	// consulted on this branch (TestGhChecksBinaryBeforeMinting covers
	// the lookup-first production path).
	opts.ExecGH = func(argv []string, token string) (int, error) {
		gotArgs, gotToken = argv, token
		return 3, nil
	}
	out, errMsg, code := Run([]string{"gh", "pr", "list"}, opts)
	if code != 3 {
		t.Fatalf("exit code: want 3 (gh passthrough), got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: got %q", errMsg)
	}
	if strings.Join(gotArgs, " ") != "pr list" {
		t.Fatalf("gh argv: got %v", gotArgs)
	}
	if gotToken != "tok-1" {
		t.Fatalf("gh token: got %q", gotToken)
	}
	if out != "" {
		t.Fatalf("stdout: want empty (injected runner streams nothing), got %q", out)
	}
}

func TestGhRunnerErrorDies(t *testing.T) {
	s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
	opts := appOpts(t, s, nil)
	opts.ExecGH = func(argv []string, token string) (int, error) { return 0, exec.ErrNotFound }
	_, errMsg, code := Run([]string{"gh", "pr", "list"}, opts)
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if want := "ghapp: ERROR: " + exec.ErrNotFound.Error() + "\n"; errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestGhLookupErrorDies(t *testing.T) {
	s := newStubAPI(t, `[]`)
	opts := appOpts(t, s, nil)
	opts.LookGH = func() (string, error) { return "", exec.ErrNotFound }
	_, errMsg, code := Run([]string{"gh"}, opts)
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if want := "ghapp: ERROR: " + exec.ErrNotFound.Error() + "\n"; errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestTokenEmptyAppIDFlagSkipsEnv(t *testing.T) {
	// `--app-id ""` is seen-but-empty: the script assigns $2
	// unconditionally, so the env value is never consulted and only
	// the conf-file fallback can fill the id in. (An unseen flag, by
	// contrast, loses to env and only falls back when env was empty.)
	home := t.TempDir()
	oh := filepath.Join(home, ".config", "openhands")
	os.MkdirAll(oh, 0o755)
	os.WriteFile(filepath.Join(oh, "github-app.conf"), []byte("GITHUB_APP_ID=5678\n"), 0o644)
	os.WriteFile(filepath.Join(oh, "github-app.pem"), testPEM, 0o600)
	s := newStubAPI(t, `[{"id":9,"account":{"login":"solo"}}]`)
	opts := appOpts(t, s, map[string]string{"GITHUB_APP_ID": "999"})
	opts.Home = home
	out, errMsg, code := Run([]string{"token", "--app-id", ""}, opts)
	if code != 0 || errMsg != "" {
		t.Fatalf("token run: code %d, stderr %q", code, errMsg)
	}
	if out != "tok-1\n" {
		t.Fatalf("stdout: got %q", out)
	}
	if s.lastIss != "5678" {
		t.Fatalf("mint JWT iss: want 5678 from conf (env 999 must be bypassed), got %q", s.lastIss)
	}
}

func TestAPIStatusThreshold(t *testing.T) {
	// curl -f fails on HTTP >= 400 only; a 3xx is handed back as the
	// last response (no redirect following) and its empty body fails
	// the parse downstream instead.
	t.Run("503 dies with the API call message", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		s.instStatus = 503
		_, errMsg, code := Run([]string{"token"}, appOpts(t, s, nil))
		if code != 1 {
			t.Fatalf("exit code: want 1, got %d", code)
		}
		if !strings.HasPrefix(errMsg, "ghapp: ERROR: API call failed: GET ") ||
			!strings.HasSuffix(errMsg, " (check network, key validity and clock)\n") {
			t.Fatalf("stderr:\ngot: %q", errMsg)
		}
	})
	t.Run("302 body flows to the parse", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		s.instStatus = 302
		_, errMsg, code := Run([]string{"token"}, appOpts(t, s, nil))
		if code != 1 {
			t.Fatalf("exit code: want 1, got %d", code)
		}
		if want := "ghapp: ERROR: could not parse /app/installations response\n"; errMsg != want {
			t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
		}
	})
}

func TestGhStartFailureExitCodes(t *testing.T) {
	// bash's `exec gh`: 126 when the command is found but unrunnable,
	// 127 otherwise. /dev/null is EACCES for every user (no exec bits,
	// no executable format), so the check does not depend on the test
	// running as root.
	t.Run("unrunnable is 126", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		opts := appOpts(t, s, nil)
		opts.LookGH = func() (string, error) { return "/dev/null", nil }
		_, errMsg, code := Run([]string{"gh", "pr", "list"}, opts)
		if code != 126 {
			t.Fatalf("exit code: want 126, got %d", code)
		}
		if !strings.HasPrefix(errMsg, "ghapp: ERROR: ") {
			t.Fatalf("stderr:\ngot: %q", errMsg)
		}
	})
	t.Run("missing is 127", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		opts := appOpts(t, s, nil)
		opts.LookGH = func() (string, error) { return filepath.Join(t.TempDir(), "gone", "gh"), nil }
		_, errMsg, code := Run([]string{"gh", "pr", "list"}, opts)
		if code != 127 {
			t.Fatalf("exit code: want 127, got %d", code)
		}
		if !strings.HasPrefix(errMsg, "ghapp: ERROR: ") {
			t.Fatalf("stderr:\ngot: %q", errMsg)
		}
	})
}

func TestGhExitCodeOnSignal(t *testing.T) {
	// A gh killed by a signal is not a normal exit: `exec` reports
	// 128+sig, and nothing dies on stderr — the child's output streams
	// whole.
	script := filepath.Join(t.TempDir(), "gh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nkill -TERM $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
	opts := appOpts(t, s, nil)
	opts.LookGH = func() (string, error) { return script, nil }
	_, errMsg, code := Run([]string{"gh", "pr", "list"}, opts)
	if code != 143 {
		t.Fatalf("exit code: want 143 (128+SIGTERM), got %d", code)
	}
	if errMsg != "" {
		t.Fatalf("stderr: want empty (child streams its own), got %q", errMsg)
	}
}
