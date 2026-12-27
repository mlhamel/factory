package ghapp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// The bash helper curls with --max-time 30; keep the same ceiling. It
// also never follows redirects (curl -f without -L): a 3xx response is
// handed back as the last response and its body flows to the consumers.
var apiClient = &http.Client{
	Timeout: 30 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// do performs one API call and hands back the raw response: status,
// response headers and body. Only request-build and transport errors
// fail here, with the script's die message — every consumer decides
// what a non-2xx status means.
func (a *app) do(method, url, bearer, body string) (int, http.Header, []byte, error) {
	var rd io.Reader
	if body != "" {
		rd = bytes.NewBufferString(body)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("API call failed: %s %s (check network, key validity and clock)", method, url)
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Accept", "application/vnd.github+json")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := apiClient.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("API call failed: %s %s (check network, key validity and clock)", method, url)
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data, readErr
}

// api performs one API call: JSON bearer request, body on success,
// the script's die() message on anything else (curl -f fails on HTTP
// >= 400, transport errors fail the same way).
func (a *app) api(method, url, bearer, body string) ([]byte, error) {
	status, _, data, err := a.do(method, url, bearer, body)
	if err != nil || status >= 400 { // curl -f: HTTP >= 400 only
		return nil, fmt.Errorf("API call failed: %s %s (check network, key validity and clock)", method, url)
	}
	return data, nil
}

// rateLimitError is the die for an exhausted quota on the reach check:
// GitHub answers a rate limit and a repository refusal with the same
// 403, only the body names the exceeded quota. When GitHub carries an
// x-ratelimit-reset epoch the die localizes when the window reopens
// ("quota resets at <time>", the exact lead the setup folds extract);
// the wording never collides with the not-installed die — a rate-limit
// fix is waiting out the window, never (re)installing the App.
func rateLimitError(status int, body string, header http.Header) error {
	msg := fmt.Sprintf("installation rate limit exceeded (HTTP %d): %s",
		status, strings.TrimSpace(body))
	if epoch, err := strconv.ParseInt(header.Get("x-ratelimit-reset"), 10, 64); err == nil && epoch > 0 {
		return fmt.Errorf("%s — quota resets at %s; wait out the window, then retry",
			msg, time.Unix(epoch, 0).Local().Format("2006-01-02 15:04:05 MST"))
	}
	return fmt.Errorf("%s — wait out the reset window, then retry", msg)
}

// installation is one row of the "login<TAB>installation_id" lines the
// bash list_installations printer emits.
type installation struct {
	login string
	id    string
}

// parseInstallations reads the /app/installations array the way the
// script's python consumer prints it: `%s\t%s % (acct.get("login"),
// it["id"])` — a null or missing account, and equally a null login on
// a present account (python's acct.get prints None through), renders
// the string "None"; a null id prints "None", an absent
// id is a KeyError. The python consumer only accepts a top-level JSON
// array of objects — any other shape (object, string, number, null) is
// a parse failure the caller dies on.
func parseInstallations(body []byte) ([]installation, error) {
	var items []struct {
		Account *struct {
			Login *string `json:"login"`
		} `json:"account"`
		ID json.RawMessage `json:"id"`
	}
	// Unmarshal fails for non-array bodies and for array elements that
	// are not objects; a successful unmarshal of the literal `null`
	// leaves items nil — the array-of-objects contract still broken.
	if err := json.Unmarshal(body, &items); err != nil || items == nil {
		return nil, errors.New("not an array of objects")
	}
	out := make([]installation, len(items))
	for idx, it := range items {
		if len(it.ID) == 0 {
			return nil, errors.New("installation without id")
		}
		in := installation{id: jsonID(it.ID)}
		if it.Account != nil && it.Account.Login != nil {
			in.login = *it.Account.Login
		} else {
			in.login = "None"
		}
		out[idx] = in
	}
	return out, nil
}

// jsonID renders an installation id the way python's print does: a
// JSON number verbatim, a JSON string unquoted, null as "None".
func jsonID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "null" {
		return "None"
	}
	if unquoted, err := strconv.Unquote(s); err == nil {
		return unquoted
	}
	return s
}

// installedFor formats the owners list the error messages carry: one
// `%s ` per login (the awk printf), blank logins included.
func installedFor(insts []installation) string {
	var b strings.Builder
	for _, it := range insts {
		b.WriteString(it.login)
		b.WriteString(" ")
	}
	return b.String()
}

// resolveInstallation prefers --installation-id, else the installation
// matching the repo owner (case-insensitive), else the only
// installation around — the exact ladder of resolve_installation().
func (a *app) resolveInstallation(jwt, repo string) (string, error) {
	if a.installationID != "" {
		return a.installationID, nil
	}
	want := ""
	if repo != "" {
		if !strings.Contains(repo, "/") {
			return "", fmt.Errorf("invalid repo: %s (expected OWNER/NAME)", repo)
		}
		want = repo[:strings.Index(repo, "/")]
	}
	body, err := a.api("GET", a.cfg.api+"/app/installations?per_page=100", jwt, "")
	if err != nil {
		return "", err
	}
	insts, err := parseInstallations(body)
	if err != nil {
		return "", errors.New("could not parse /app/installations response")
	}
	if want != "" {
		for _, it := range insts {
			if strings.EqualFold(it.login, want) {
				return it.id, nil
			}
		}
		return "", fmt.Errorf("App is not installed for '%s' (installed for: %s)", want, installedFor(insts))
	}
	if len(insts) == 1 {
		return insts[0].id, nil
	}
	return "", fmt.Errorf("ambiguous installation: use --installation-id or --repo (installed for: %s)", installedFor(insts))
}

// mintToken mints an installation access token; when a repo is set the
// minted token must reach it before the token is deemed usable.
func (a *app) mintToken(repo string) (string, error) {
	jwt, err := a.appJWT()
	if err != nil {
		return "", err
	}
	inst, err := a.resolveInstallation(jwt, repo)
	if err != nil {
		return "", err
	}
	body, err := a.api("POST", a.cfg.api+"/app/installations/"+inst+"/access_tokens", jwt, "{}")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Token string `json:"token"`
	}
	if json.Unmarshal(body, &parsed) != nil || parsed.Token == "" {
		return "", fmt.Errorf("unexpected access_tokens response from %s", a.cfg.api)
	}
	if repo != "" {
		// The repo check is a bare curl with the minted token (not the
		// api() helper): its failure names the repo, not the API. The
		// raw response is read so an exhausted quota is classified
		// first — a rate-limit 403 shares the refusal's status and must
		// never report the repo unreachable.
		status, header, respBody, err := a.do("GET", a.cfg.api+"/repos/"+repo, parsed.Token, "")
		if err != nil || status >= 400 {
			if status == http.StatusForbidden || status == http.StatusTooManyRequests {
				if strings.Contains(strings.ToLower(string(respBody)), "rate limit") {
					return "", rateLimitError(status, string(respBody), header)
				}
			}
			return "", fmt.Errorf("token cannot reach %s (grant repository access to the App, or check OWNER/NAME)", repo)
		}
	}
	return parsed.Token, nil
}

// AppSlug reads the App's slug (the URL part of its settings page and
// the name of the <slug>[bot] login) straight from GET /app with an
// App JWT minted from the id + key pair — no installation and no user
// token needed. Setup uses it to record the actual QUEUE_BOT_USER of
// an App created or owned elsewhere, so the runtime never falls back
// to the proposed-name default when the real name differs.
func AppSlug(appID, keyFile, apiBase string) (string, error) {
	a := &app{cfg: config{appID: appID, keyFile: keyFile, api: strings.TrimSuffix(apiBase, "/")}}
	jwt, err := a.appJWT()
	if err != nil {
		return "", err
	}
	body, err := a.api("GET", strings.TrimSuffix(apiBase, "/")+"/app", jwt, "")
	if err != nil {
		return "", err
	}
	var parsed struct {
		Slug string `json:"slug"`
	}
	if json.Unmarshal(body, &parsed) != nil || strings.TrimSpace(parsed.Slug) == "" {
		return "", errors.New("the /app response carries no slug")
	}
	return strings.TrimSpace(parsed.Slug), nil
}

// lookGH finds the gh binary before anything expensive happens — the
// script checks `command -v gh` before minting.
func lookGH() (string, error) {
	path, err := exec.LookPath("gh")
	if err != nil {
		return "", errors.New("gh is not installed")
	}
	return path, nil
}
