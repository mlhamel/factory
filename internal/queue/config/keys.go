package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ProviderEnvKeys maps each supported provider to the standard env
// var its API key is read from. One entry per ProviderNames element:
// the key store and the resolution helper stay in lockstep with the
// config layer's provider vocabulary (#857).
var ProviderEnvKeys = map[string]string{
	"anthropic": "ANTHROPIC_API_KEY",
	"ollama":    "OLLAMA_API_KEY",
	"openai":    "OPENAI_API_KEY",
}

// providerEnvKeyNames renders the env vars behind ProviderEnvKeys in
// a stable order for error text.
func providerEnvKeyNames() string {
	names := make([]string, 0, len(ProviderNames))
	for _, p := range ProviderNames {
		names = append(names, ProviderEnvKeys[p])
	}
	return strings.Join(names, ", ")
}

// egressAllowHostsDefaultsPath is the fence data file beside
// docker/session-run.sh: the provider hosts the fence opens must come
// from the selected provider, never pre-baked into the defaults, so
// the lockstep test can pin that separation.
const egressAllowHostsDefaultsPath = "docker/egress-allow-hosts.txt"

// ProviderEgressHosts maps each supported provider to the API host its
// sessions must reach through the egress fence (#860): the fence opens
// exactly the selected provider's host, never another provider's.
// Ollama is deliberately absent — its API is the local model gateway
// (host.docker.internal), which is exempt from the proxy (NO_PROXY),
// so its traffic never consults the allow-list and no host entry
// exists for it.
var ProviderEgressHosts = map[string]string{
	"anthropic": "api.anthropic.com",
	"openai":    "api.openai.com",
}

// ProviderEgressHost returns the API host provider's sessions need
// through the fence, or "" when the provider adds no host (unset,
// ollama). An unknown value renders empty here — the config layer only
// ever reports, never blocks — while the fence-side shell script fail-
// closes on it and ResolveProviderKey names it as an error.
func ProviderEgressHost(provider string) string {
	provider = strings.ToLower(strings.TrimSpace(provider))
	return ProviderEgressHosts[provider]
}

// ProviderKeysDir is the key store root: <home>/.config/factory/keys.
// It always resolves under Home() — never inside a repo or a
// worktree — so tests control it by pinning HOME to a scratch dir.
func ProviderKeysDir() (string, error) {
	home := Home()
	if home == "" {
		return "", fmt.Errorf("cannot locate the home directory — the provider key store lives at ~/.config/factory/keys")
	}
	return filepath.Join(home, ".config", "factory", "keys"), nil
}

// ProviderKeyPath is the key file of one provider: keys/<provider>.
func ProviderKeyPath(provider string) (string, error) {
	dir, err := ProviderKeysDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, provider), nil
}

// ValidateProviderKeyShape accepts a key of any provider-specific
// format but refuses an empty or whitespace-carrying one: the store
// holds exactly the secret, so a mis-pasted block with a trailing
// newline never passes silently. Error text names the provider, never
// the key material; the remedy rides with the callers, who know which
// layer (env var or stored file) produced the bad shape.
func ValidateProviderKeyShape(provider, key string) error {
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%s key is empty", provider)
	}
	if strings.ContainsAny(key, " \t\r\n\f\v") {
		return fmt.Errorf("%s key carries whitespace — the value must hold exactly the secret", provider)
	}
	return nil
}

// StoreProviderKey writes one provider's key into the key store:
// <keys-dir>/<provider>, directory 0700, file 0600. The chmod calls
// back up the inherited modes on every run, so a store that pre-dates
// the pin or was created loose is tightened at the next write (an
// os.WriteFile only applies its mode at create time). factory.toml is
// never touched — keys ride in the store alone.
func StoreProviderKey(provider, key string) (string, error) {
	if !SlicesContains(ProviderNames, provider) {
		// The value is never echoed: a key mis-pasted as the provider
		// must not surface anywhere, including here.
		return "", fmt.Errorf("unknown provider — provider takes %s", strings.Join(ProviderNames, ", "))
	}
	key = strings.TrimSpace(key)
	if err := ValidateProviderKeyShape(provider, key); err != nil {
		return "", err
	}
	dir, err := ProviderKeysDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("cannot create the key store at %s: %v", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", fmt.Errorf("cannot tighten the key store at %s to 0700: %v", dir, err)
	}
	path := filepath.Join(dir, provider)
	if err := os.WriteFile(path, []byte(key), 0o600); err != nil {
		return "", fmt.Errorf("cannot write the %s key to %s: %v", provider, path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return "", fmt.Errorf("cannot tighten the %s key at %s to 0600: %v", provider, path, err)
	}
	return path, nil
}

// ProviderKeyResolution is what ResolveProviderKey hands back: the
// provider the sessions run on, the model that rides along ("" means
// the opencode default), the effective API key and where it came from
// — file for the stored key, env for the standard env var. Key is the
// effective secret; Source lets a caller say which layer won without
// printing anything else.
type ProviderKeyResolution struct {
	Provider string
	Model    string
	Key      string
	Source   string
	EnvVar   string
	KeyPath  string
}

// ResolveProviderKey is the one resolution helper every later
// consumer (setup, session launch, sandbox) builds on: the stored
// key is the default, the provider's standard env var overrides it,
// and a missing or malformed key is an explicit error naming the
// provider — never a silent fallback to nothing.
//
// An unset provider resolves to the zero value with no error: that is
// today's exact behavior (opencode's own provider handling), the
// first acceptance criterion. A set-but-blank env var is an error,
// not a fallback to the store — an override that lost its value must
// stop the run, not hide behind the stored key.
//
// Ollama is the one key-optional provider (#859): with no store
// entry and no env var a non-`:cloud` model resolves clean — that is
// the local-server setup; a `:cloud` model still gets the
// missing-key error.
func ResolveProviderKey(provider, model string) (ProviderKeyResolution, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return ProviderKeyResolution{}, nil
	}
	envVar, ok := ProviderEnvKeys[provider]
	if !ok {
		return ProviderKeyResolution{}, fmt.Errorf("unknown provider — provider takes %s (keys resolve from %s)", strings.Join(ProviderNames, ", "), providerEnvKeyNames())
	}
	res := ProviderKeyResolution{
		Provider: provider,
		Model:    strings.TrimSpace(model),
		EnvVar:   envVar,
	}
	// Trim first, then validate the trimmed value — the same contract
	// the stored file gets: outer whitespace is formatting noise the
	// env layer and file layer both strip, inner whitespace is a
	// mis-pasted key and errors.
	if val, present := os.LookupEnv(envVar); present {
		val = strings.TrimSpace(val)
		if err := ValidateProviderKeyShape(provider, val); err != nil {
			return ProviderKeyResolution{}, fmt.Errorf("%s is set but not a usable %s key: %v — unset it or supply the correct key", envVar, provider, err)
		}
		res.Key = val
		res.Source = "env"
		// The stored file keeps its path on the resolution even when
		// it loses the precedence fight — a consumer that wants to
		// explain which layer won has both names at hand.
		if path, pathErr := ProviderKeyPath(provider); pathErr == nil {
			res.KeyPath = path
		}
		return res, nil
	}
	path, err := ProviderKeyPath(provider)
	if err != nil {
		return ProviderKeyResolution{}, err
	}
	res.KeyPath = path
	stored, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		// Ollama's key is optional: no store entry and no env var is
		// the local-server setup — only a `:cloud` model needs a key.
		if provider == "ollama" && !strings.HasSuffix(res.Model, ":cloud") {
			return res, nil
		}
		return ProviderKeyResolution{}, fmt.Errorf("no %s key found — set %s or store one in the key store at %s (factory setup)", provider, envVar, path)
	}
	if err != nil {
		return ProviderKeyResolution{}, fmt.Errorf("cannot read the %s key store at %s: %v", provider, path, err)
	}
	key := strings.TrimSpace(string(stored))
	if info, statErr := os.Stat(path); statErr == nil && info.Mode().Perm()&0o077 != 0 {
		return ProviderKeyResolution{}, fmt.Errorf("the %s key at %s is group- or world-readable (mode %04o) — chmod 0600 it", provider, path, info.Mode().Perm())
	}
	if err := ValidateProviderKeyShape(provider, key); err != nil {
		return ProviderKeyResolution{}, fmt.Errorf("the stored %s key at %s is not usable: %v", provider, path, err)
	}
	res.Key = key
	res.Source = "file"
	return res, nil
}
