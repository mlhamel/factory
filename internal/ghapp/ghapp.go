// Package ghapp is the GitHub App token helper (issue #889): the four
// modes of openhands/bin/gh-app-token — jwt, token, credential, gh —
// ported into the factory binary so the drainer needs no wrapper
// script and no python3/openssl on PATH. Behavioral parity with the
// bash script is the contract: same configuration precedence, same
// 60s-skew JWT window, same installation resolution, same credential
// dialects, same error messages.
//
// Tokens are minted fresh on every call and only ever printed to
// stdout; nothing is written to disk.
package ghapp

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

const (
	defaultAPI     = "https://api.github.com"
	defaultKeyFile = "/run/openhands-github-app.pem"
	// The JWT carries iat = now-60 and exp = now+540 (60s under
	// GitHub's 10-minute exp ceiling: a local clock even a few seconds
	// ahead pushes exp=+600 past it).
	jwtBackdate = 60 * time.Second
	jwtLifetime = 540 * time.Second
)

// Options carries the injection points that let tests run the helper
// without a real mount, network, gh binary or clock. The zero value
// wires the real process environment.
type Options struct {
	// Prog is the invoked name shown in usage lines, e.g. "factory
	// ghapp"; empty means "factory ghapp".
	Prog string
	// Stdin feeds `credential get`; nil means the process stdin.
	Stdin io.Reader
	// Environ is the environment lookup; nil defers to os.LookupEnv.
	Environ func(string) (string, bool)
	// Home is the directory the host fallbacks read
	// (~/.config/openhands/...); empty means os.UserHomeDir.
	Home string
	// Now is the clock for the JWT window; nil means time.Now.
	Now func() time.Time
	// LookGH finds the gh binary; nil means exec.LookPath (which the
	// zero value uses, mirroring `command -v gh`).
	LookGH func() (string, error)
	// ExecGH runs the gh mode; nil shells out to the real gh.
	ExecGH func(argv []string, token string) (int, error)
}

const (
	errorPrefix = "ghapp: ERROR: "
	defaultProg = "factory ghapp"
)

// prog is the invocation label usage lines carry.
func (o Options) prog() string {
	if o.Prog != "" {
		return o.Prog
	}
	return defaultProg
}

// usage is the mode-level help: the four modes, the token flags and a
// hint for the credential protocol (mirrors the bash script's two
// lines, with the factory verb in place of gh-app-token).
func (o Options) usage() string {
	return fmt.Sprintf(
		"usage: %s <jwt|token|credential|gh> [--repo OWNER/NAME] [--installation-id ID] [--app-id ID]\n"+
			"  credential expects the git credential protocol on stdin (action as $1).\n",
		o.prog())
}

// credUsage is the `credential help` line.
func (o Options) credUsage() string {
	return fmt.Sprintf("usage: %s credential <get|store|erase> (credential protocol on stdin)\n", o.prog())
}

// Run executes one ghapp mode. It returns (stdout, stderr, exit code).
// Fatal errors are one stderr line formatted like the bash script's
// die(): the message content (not the binary prefix) matches
// openhands/bin/gh-app-token so scripts grepping for it keep working.
func Run(args []string, o Options) (string, string, int) {
	mode := ""
	rest := args
	if len(args) > 0 {
		mode, rest = args[0], args[1:]
	}
	switch mode {
	case "", "help", "-h", "--help", "usage":
		return o.usage(), "", 0
	case "jwt", "token", "credential", "gh":
	default:
		return "", errorPrefix + "unknown mode: " + mode + " (jwt|token|credential|gh)\n", 1
	}

	a := app{o: o}
	repo, installationID, flagAppID, flagAppIDSeen, usage := "", "", "", false, false
	if mode == "token" {
		var err error
		repo, installationID, flagAppID, flagAppIDSeen, usage, err = parseTokenFlags(rest)
		if err != nil {
			return "", a.die(err), 1
		}
		if usage {
			return o.usage(), "", 0
		}
	}

	// Configuration matters for every non-help mode: all four mint
	// something (credential and gh mint inside their flow). The
	// --app-id override rides in from token-mode flag parsing only —
	// the bash helper parses flags in no other mode.
	cfg, err := o.resolveConfig(flagAppID, flagAppIDSeen)
	if err != nil {
		return "", a.die(err), 1
	}
	a.cfg = cfg

	switch mode {
	case "jwt":
		token, err := a.appJWT()
		if err != nil {
			return "", a.die(err), 1
		}
		return token + "\n", "", 0
	case "token":
		a.installationID = installationID
		token, err := a.mintToken(repo)
		if err != nil {
			return "", a.die(err), 1
		}
		return token + "\n", "", 0
	case "credential":
		return a.credential(rest)
	case "gh":
		return a.gh(rest)
	}
	panic("unreachable")
}

// app holds one command run: resolved config plus the options it was
// born with.
type app struct {
	o   Options
	cfg config

	installationID string
}

func (a *app) die(err error) string {
	return errorPrefix + err.Error() + "\n"
}

// environ resolves a variable with an empty-string default, matching
// the script's ${VAR:-fallback} reads.
type environ struct {
	lookup func(string) (string, bool)
}

func (o Options) environ() environ {
	if o.Environ != nil {
		return environ{o.Environ}
	}
	return environ{os.LookupEnv}
}

func (e environ) get(key, fallback string) string {
	if v, ok := e.lookup(key); ok && v != "" {
		return v
	}
	return fallback
}

// config is what minting needs: the numeric app id, the private key
// path and the API base.
type config struct {
	appID   string
	keyFile string
	api     string
}

// resolveConfig mirrors the bash preamble: env GITHUB_API (default
// https://api.github.com), the app id from GITHUB_APP_ID (a token-mode
// --app-id overriding it), then the conf file GITHUB_APP_CONF names,
// then ~/.config/openhands/github-app.conf, and
// the key file from GITHUB_APP_KEY_FILE (default
// /run/openhands-github-app.pem) falling back to
// ~/.config/openhands/github-app.pem when the default is not readable.
// The conf file is parsed, never sourced.
func (o Options) resolveConfig(flagAppID string, flagAppIDSeen bool) (config, error) {
	cfg := config{
		api:     o.environ().get("GITHUB_API", defaultAPI),
		appID:   o.environ().get("GITHUB_APP_ID", ""),
		keyFile: o.environ().get("GITHUB_APP_KEY_FILE", defaultKeyFile),
	}
	// The token-mode flag loop rewrote APP_ID after the env read:
	// --app-id wins even over an env value — including an explicitly
	// empty `--app-id ""` (the script assigns $2 unconditionally), so
	// the env is only consulted when the flag was never seen. The conf
	// file fallback below still fires whenever the id ends up empty.
	if flagAppIDSeen || flagAppID != "" {
		cfg.appID = flagAppID
	}
	// GITHUB_APP_CONF ring: the conf file the manifest-flow setup pass
	// records (its GITHUB_APP_ID line). It beats the host-conf fallback
	// below but loses to the env and the flag above; the e2e leg masks
	// the prod pair by pointing this var at a disposable App's conf
	// with GITHUB_APP_ID unset (the id/key mismatch behind JWT 401).
	if cfg.appID == "" {
		if conf := o.environ().get("GITHUB_APP_CONF", ""); conf != "" {
			if id, ok := readConfAppID(conf); ok {
				cfg.appID = id
			}
		}
	}
	home := o.homeDir()
	if cfg.appID == "" && home != "" {
		conf := home + "/.config/openhands/github-app.conf"
		if id, ok := readConfAppID(conf); ok {
			cfg.appID = id
		}
	}
	homePEM := home + "/.config/openhands/github-app.pem"
	if !readable(cfg.keyFile) && readable(homePEM) {
		cfg.keyFile = homePEM
	}
	if cfg.appID == "" {
		return cfg, errors.New("GITHUB_APP_ID is not set (and no --app-id given, and neither GITHUB_APP_CONF nor ~/.config/openhands/github-app.conf supplies it)")
	}
	if strings.Trim(cfg.appID, "0123456789") != "" {
		return cfg, errors.New("GITHUB_APP_ID must be numeric")
	}
	if cfg.keyFile == "" {
		return cfg, errors.New("GITHUB_APP_KEY_FILE is empty")
	}
	if !readable(cfg.keyFile) {
		return cfg, fmt.Errorf("private key not readable: %s (container: is it mounted read-only? host: is ~/.config/openhands/github-app.pem present with mode 600? see docs/github-app-opencode.md)", cfg.keyFile)
	}
	return cfg, nil
}

// homeDir resolves the fallback root: the injected Options.Home, else
// the process home; no home disables the fallbacks.
func (o Options) homeDir() string {
	if o.Home != "" {
		return o.Home
	}
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return dir
}

// readable reports whether a file opens for reading — the bash
// `[ -r ]` check the key-file fallback and the final readability die
// both turn on.
func readable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	f.Close()
	return true
}

// readConfAppID scans the openhands config for the first
// `GITHUB_APP_ID=...` line, stripping quotes and whitespace from the
// value the way the script's sed|head|tr pipeline does.
func readConfAppID(path string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "GITHUB_APP_ID=") {
			continue
		}
		// tr -d "\"'[:space:]": quotes and whitespace vanish wherever
		// they sit in the value, not only at the edges.
		value := strings.Map(func(r rune) rune {
			switch r {
			case '"', '\'', ' ', '\t', '\v', '\f', '\r':
				return -1
			}
			return r
		}, line[len("GITHUB_APP_ID="):])
		return value, true
	}
	return "", false
}

// parseTokenFlags handles the token mode's option block — the only
// mode of the bash helper that parses flags: --repo,
// --installation-id, --app-id (which overrides the env-derived app
// id), and -h/--help answered with the usage text (exit 0).
func parseTokenFlags(args []string) (repo, installationID, appID string, appIDSeen bool, usage bool, err error) {
	i := 0
	for i < len(args) {
		switch args[i] {
		case "--repo", "--installation-id", "--app-id":
			if i+1 >= len(args) {
				return "", "", "", false, false, fmt.Errorf("%s needs a value", args[i])
			}
			switch args[i] {
			case "--repo":
				repo = args[i+1]
			case "--installation-id":
				installationID = args[i+1]
			case "--app-id":
				appID = args[i+1]
				appIDSeen = true
			}
			i += 2
		case "-h", "--help":
			return repo, installationID, appID, appIDSeen, true, nil
		default:
			return "", "", "", false, false, fmt.Errorf("unknown option: %s", args[i])
		}
	}
	return repo, installationID, appID, appIDSeen, false, nil
}

// loadKey reads the PEM private key where it lies (never copied,
// never written): PKCS#1 or PKCS#8, RSA only.
func (a *app) loadKey() (*rsa.PrivateKey, error) {
	data, err := os.ReadFile(a.cfg.keyFile)
	if err != nil {
		return nil, fmt.Errorf("private key not readable: %s (container: is it mounted read-only? host: is ~/.config/openhands/github-app.pem present with mode 600? see docs/github-app-opencode.md)", a.cfg.keyFile)
	}
	return parseKey(data)
}

func parseKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("no PEM block")
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		return x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("not an RSA private key")
		}
		return rsaKey, nil
	}
	return nil, fmt.Errorf("unsupported PEM type %q", block.Type)
}

// gh runs `gh <args...>` with a freshly minted GH_TOKEN. Output is a
// direct passthrough, `exec gh "$@"` in the script: the child's
// stdin/stdout/stderr are the process's own, its output streams live,
// and the returned strings stay empty (no-ops at the Run boundary).
func (a *app) gh(args []string) (string, string, int) {
	var token string
	var err error
	if a.o.ExecGH != nil {
		// Injected runner: the mint-vs-exec order still matches the
		// script (callers get a minted token only).
		token, err = a.mintToken("")
		if err != nil {
			return "", a.die(err), 1
		}
		code, exeErr := a.o.ExecGH(args, token)
		if exeErr != nil {
			return "", a.die(exeErr), 1
		}
		return "", "", code
	}
	var lookup func() (string, error)
	if a.o.LookGH != nil {
		lookup = a.o.LookGH
	} else {
		lookup = lookGH
	}
	path, err := lookup()
	if err != nil {
		return "", a.die(err), 1
	}
	token, err = a.mintToken("")
	if err != nil {
		return "", a.die(err), 1
	}
	// Direct passthrough, `exec gh "$@"` in the script.
	code, exeErr := runGH(path, args, token, os.Stdout, os.Stderr)
	if exeErr != nil {
		// Only reachable when the child could not start (found via
		// LookPath but no longer executable); a started child streams
		// its own stdout/stderr above. runGH's code is bash's exec
		// status (126 unrunnable, 127 otherwise).
		return "", a.die(exeErr), code
	}
	return "", "", code
}
