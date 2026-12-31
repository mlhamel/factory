package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// pinKeyEnv is the key-store test pin: HOME at a scratch dir (the
// key store resolves under it, never at the real home), the factory
// QUEUE_* surface scrubbed where the config read touches it, the
// ambient XDG_* surface scrubbed so a session's launch stage resolves
// its startup dirs under the pin home — with a hostile ambient
// override (a read-only config home) EnsureOpenCodeDirs dies before
// the stub does anything (#939: same pin the passing SessionRun
// fixtures take) — and the provider key env vars truly absent —
// t.Setenv(k, "") is set-but-blank, which ResolveProviderKey errors
// on, not absence.
func pinKeyEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	pinXdgEmpty(t)
	for _, k := range []string{"QUEUE_PROVIDER", "QUEUE_MODEL"} {
		t.Setenv(k, "")
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OLLAMA_API_KEY"} {
		old, wasSet := os.LookupEnv(k)
		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if wasSet {
				os.Setenv(k, old)
			} else {
				os.Unsetenv(k)
			}
		})
	}
	return dir
}

func keysDir(t *testing.T) string {
	t.Helper()
	dir, err := ProviderKeysDir()
	if err != nil {
		t.Fatalf("ProviderKeysDir: %v", err)
	}
	return dir
}

func mustStoreKey(t *testing.T, provider, key string) string {
	t.Helper()
	path, err := StoreProviderKey(provider, key)
	if err != nil {
		t.Fatalf("StoreProviderKey(%s): %v", provider, err)
	}
	return path
}

// TestResolveProviderKeyUnsetProvider is AC1: an unset provider keeps
// today's behavior exactly — no key lookup, no error, no env var
// touched, the zero resolution.
func TestResolveProviderKeyUnsetProvider(t *testing.T) {
	pinKeyEnv(t)
	res, err := ResolveProviderKey("", "any/model")
	if err != nil {
		t.Fatalf("unset provider must resolve clean, got: %v", err)
	}
	if res != (ProviderKeyResolution{}) {
		t.Errorf("unset provider must be the zero resolution, got %+v", res)
	}
	res, err = ResolveProviderKey("  ", "any/model")
	if err != nil || res != (ProviderKeyResolution{}) {
		t.Errorf("blank provider must also be the zero resolution: (%+v, %v)", res, err)
	}
}

// TestResolveProviderKeyOllamaOptionalKey is ollama's optional-key
// rule (#859): with no store entry and no env var a non-`:cloud`
// model resolves clean (the local-server setup), a `:cloud` model
// still requires a key — env or store — and a present-but-blank env
// var errors as for every provider.
func TestResolveProviderKeyOllamaOptionalKey(t *testing.T) {
	pinKeyEnv(t)
	res, err := ResolveProviderKey("ollama", "llama3")
	if err != nil {
		t.Fatalf("ollama local zero-key must resolve clean, got: %v", err)
	}
	if res.Provider != "ollama" || res.Model != "llama3" || res.Key != "" || res.Source != "" {
		t.Errorf("zero-key local resolution carries no key: %+v", res)
	}
	if res.EnvVar != "OLLAMA_API_KEY" || res.KeyPath == "" {
		t.Errorf("zero-key local resolution still names env and store: %+v", res)
	}
	if _, err = ResolveProviderKey("ollama", ""); err != nil {
		t.Errorf("empty model is the local default, got: %v", err)
	}
	if _, err = ResolveProviderKey("ollama", "glm-5.3-flash:cloud"); err == nil {
		t.Fatal("`:cloud` without any key must error")
	} else if !strings.Contains(err.Error(), "no ollama key found") {
		t.Errorf("`:cloud` error must name the fix, got %v", err)
	}
	t.Setenv("OLLAMA_API_KEY", "ollama-test-key-0001")
	res, err = ResolveProviderKey("ollama", "glm-5.3-flash:cloud")
	if err != nil {
		t.Fatalf("`:cloud` with an env key: %v", err)
	}
	if res.Key != "ollama-test-key-0001" || res.Source != "env" {
		t.Errorf("`:cloud` env key resolution: %+v", res)
	}
	t.Setenv("OLLAMA_API_KEY", "")
	if _, err = ResolveProviderKey("ollama", "llama3"); err == nil {
		t.Error("a set-but-blank OLLAMA_API_KEY must error, local model or not")
	}
}

// TestStoreAndResolveStoredKey is AC3's store half: one file per
// provider under the keys dir, dir 0700 and file 0600, file content
// exactly the key, key path always under HOME (outside any repo).
func TestStoreAndResolveStoredKey(t *testing.T) {
	dir := pinKeyEnv(t)
	secret := "sk-test-anthropic-000000"
	path := mustStoreKey(t, "anthropic", secret)

	keys := keysDir(t)
	if !strings.HasPrefix(path, keys+string(os.PathSeparator)) {
		t.Errorf("key must live under the keys dir %s, got %s", keys, path)
	}
	if !strings.HasPrefix(keys, dir+string(os.PathSeparator)) {
		t.Errorf("keys dir must live under the pinned HOME %s, got %s", dir, keys)
	}
	if info, err := os.Stat(keys); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("keys dir mode = %o, want 700 (stat err %v)", statPerm(t, keys), err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read stored key: %v", err)
	}
	if string(body) != secret {
		t.Errorf("key file content = %q, want exactly the key", string(body))
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %o, want 600", statPerm(t, path))
	}

	res, err := ResolveProviderKey("anthropic", "claude-model")
	if err != nil {
		t.Fatalf("ResolveProviderKey: %v", err)
	}
	if res.Provider != "anthropic" || res.Model != "claude-model" || res.Key != secret || res.Source != "file" || res.EnvVar != "ANTHROPIC_API_KEY" || res.KeyPath != path {
		t.Errorf("resolution = %+v, want the stored key with file source", res)
	}
}

// statPerm stats a path for its permission bits, erroring through the
// test when the stat fails.
func statPerm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// TestKeyStorePerProviderFiles: one file per provider, never a shared
// blob — the openai key resolves while the anthropic file stays put.
func TestKeyStorePerProviderFiles(t *testing.T) {
	pinKeyEnv(t)
	anth := mustStoreKey(t, "anthropic", "anthropic-secret")
	openai := mustStoreKey(t, "openai", "openai-secret")
	if filepath.Base(anth) != "anthropic" || filepath.Base(openai) != "openai" {
		t.Errorf("key paths %s and %s — want one file per provider", anth, openai)
	}
	res, err := ResolveProviderKey("openai", "")
	if err != nil || res.Key != "openai-secret" || res.Source != "file" || res.EnvVar != "OPENAI_API_KEY" {
		t.Errorf("openai resolution (%+v, %v) — want its own stored key", res, err)
	}
	if string(mustReadFile(t, anth)) != "anthropic-secret" {
		t.Errorf("the anthropic file must not be touched by openai's write")
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(body)
}

// TestKeyStoreTightensInheritedModes is AC3's tightening half: a
// pre-existing loose store (mode left by an older tool or a careless
// mkdir) is pulled back to 0700/0600 by the next store, the chmod
// that rides along every write.
func TestKeyStoreTightensInheritedModes(t *testing.T) {
	pinKeyEnv(t)
	keys := keysDir(t)
	if err := os.MkdirAll(keys, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(keys, "anthropic")
	if err := os.WriteFile(path, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustStoreKey(t, "anthropic", "tight-secret")
	if mode := statPerm(t, keys); mode != 0o700 {
		t.Errorf("keys dir mode stayed %o, store must tighten to 700", mode)
	}
	if mode := statPerm(t, path); mode != 0o600 {
		t.Errorf("key file mode stayed %o, store must tighten to 600", mode)
	}
	res, err := ResolveProviderKey("anthropic", "")
	if err != nil || res.Key != "tight-secret" {
		t.Errorf("resolution (%+v, %v) — want the rewritten key", res, err)
	}
}

// TestKeyNeverEntersFactoryToml is AC3's content half: the key store
// never touches the checkout — factory.toml in the repo stays
// exactly as the owner wrote it, no key material anywhere in it.
func TestKeyNeverEntersFactoryToml(t *testing.T) {
	dir := pinKeyEnv(t)
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := "sk-test-never-in-config"
	toml := filepath.Join(repo, configTestToml)
	if err := os.WriteFile(toml, []byte("model = \"provider/model\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The resolution helper is the only key-aware call; it must not
	// touch the checkout even when it succeeds from the store.
	t.Chdir(repo)
	mustStoreKey(t, "anthropic", secret)
	if _, err := ResolveProviderKey("anthropic", ""); err != nil {
		t.Fatalf("ResolveProviderKey: %v", err)
	}
	body := mustReadFile(t, toml)
	if body != "model = \"provider/model\"\n" {
		t.Errorf("factory.toml must stay as written, got:\n%s", body)
	}
	if strings.Contains(body, secret) {
		t.Errorf("the key must never enter factory.toml")
	}
	cfg, err := ParseRepoConfig(toml)
	if err != nil {
		t.Fatalf("ParseRepoConfig: %v", err)
	}
	if cfg.set["provider"] {
		t.Errorf("the provider knob must not appear in the file on its own — the key store is outside it")
	}
}

// TestEnvKeyBeatsStoredKey is AC2: the provider's standard env var
// overrides the stored key, and the resolution says which layer won.
func TestEnvKeyBeatsStoredKey(t *testing.T) {
	pinKeyEnv(t)
	mustStoreKey(t, "anthropic", "stored-secret")
	t.Setenv("ANTHROPIC_API_KEY", "env-secret")
	res, err := ResolveProviderKey("anthropic", "claude-model")
	if err != nil {
		t.Fatalf("ResolveProviderKey: %v", err)
	}
	if res.Key != "env-secret" || res.Source != "env" {
		t.Errorf("resolution = %+v — the env var must beat the stored key", res)
	}
	if res.KeyPath == "" {
		t.Errorf("the env resolution must still name the unused key file path")
	}
}

// TestEnvKeyBlankIsErrorNoFallback: a set-but-blank env var is an
// override that lost its value — an explicit error naming the
// provider and the var, never a silent fall back to the stored key.
func TestEnvKeyBlankIsErrorNoFallback(t *testing.T) {
	pinKeyEnv(t)
	mustStoreKey(t, "anthropic", "stored-secret")
	for _, c := range []struct {
		name    string
		val     string
		wantErr bool
	}{
		{"empty", "", true},
		{"whitespace only", "   \t", true},
		{"inner whitespace", "abc def", true},
		{"trailing newline", "abc\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ANTHROPIC_API_KEY", c.val)
			res, err := ResolveProviderKey("anthropic", "")
			if c.wantErr {
				if err == nil {
					t.Fatalf("env value %q must error — an override that lost its value never falls back", c.val)
				}
				if !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") || !strings.Contains(err.Error(), "anthropic") {
					t.Errorf("error %q must name the env var and the provider", err.Error())
				}
				if strings.Contains(err.Error(), "stored-secret") {
					t.Errorf("no error may echo key material: %v", err)
				}
				return
			}
			if err != nil {
				t.Errorf("outer whitespace must trim clean, got: %v", err)
			}
			if res.Key != "abc" || res.Source != "env" || res.EnvVar != "ANTHROPIC_API_KEY" {
				t.Errorf("trimmed env resolution = %+v, want the trimmed env value", res)
			}
		})
	}
	if _, err := ResolveProviderKey("anthropic", ""); err != nil {
		t.Errorf("the absent-env state must be restored for following tests: %v", err)
	}
}

// TestStoredKeyMissingIsError is the no-fallback half for the store:
// no env var and no key file is an explicit error naming the
// provider, the env var to set and the path to store at.
func TestStoredKeyMissingIsError(t *testing.T) {
	pinKeyEnv(t)
	for _, c := range []struct{ provider, envVar string }{
		{"anthropic", "ANTHROPIC_API_KEY"},
		{"openai", "OPENAI_API_KEY"},
	} {
		_, err := ResolveProviderKey(c.provider, "")
		if err == nil {
			t.Fatalf("%s with no key anywhere must error", c.provider)
		}
		for _, want := range []string{c.provider, c.envVar, "keys"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q must name %s", err.Error(), want)
			}
		}
	}
}

// TestStoredKeyMalformedIsError: a stored key that is empty or carries
// whitespace is a malformed key — an explicit error naming the
// provider, never a silent fallback.
func TestStoredKeyMalformedIsError(t *testing.T) {
	pinKeyEnv(t)
	for _, c := range []struct {
		name    string
		body    string
		wantSub string
	}{
		{"empty", "", "not usable"},
		{"whitespace only", "  \n\t ", "not usable"},
		{"inner whitespace", "sk-one two", "not usable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_ = pinKeyEnv(t)
			keys := keysDir(t)
			if err := os.MkdirAll(keys, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(keys, "anthropic"), []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := ResolveProviderKey("anthropic", "")
			if err == nil {
				t.Fatalf("stored body %q must error", c.body)
			}
			if !strings.Contains(err.Error(), c.wantSub) || !strings.Contains(err.Error(), "anthropic") {
				t.Errorf("error %q must name the provider and be explicit", err.Error())
			}
			if !strings.Contains(err.Error(), filepath.Join(keys, "anthropic")) {
				t.Errorf("error %q must name the key file path", err.Error())
			}
			if strings.Contains(err.Error(), "sk-") {
				t.Errorf("no error may echo key material: %v", err)
			}
		})
	}
}

// TestStoredKeyLoosePermsIsError: a key file more open than 0600 is
// refused, not silently used — the store contract holds even when
// someone chmods behind the factory's back.
func TestStoredKeyLoosePermsIsError(t *testing.T) {
	for _, mode := range []os.FileMode{0o644, 0o664, 0o640} {
		pinKeyEnv(t)
		keys := keysDir(t)
		if err := os.MkdirAll(keys, 0o700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(keys, "anthropic")
		if err := os.WriteFile(path, []byte("loose-secret"), mode); err != nil {
			t.Fatal(err)
		}
		_, err := ResolveProviderKey("anthropic", "")
		if err == nil {
			t.Fatalf("mode %o must error", mode)
		}
		if !strings.Contains(err.Error(), "0600") {
			t.Errorf("error %q must point at the fix", err.Error())
		}
	}
}

// TestStoreAndResolveRejectUnknownProvider: anything beyond the
// supported set is an explicit error naming the supported providers,
// at both the store and the resolution — no silent anything.
func TestStoreAndResolveRejectUnknownProvider(t *testing.T) {
	pinKeyEnv(t)
	for _, provider := range []string{"mistral", "palm", "azure", "open ai"} {
		if _, err := StoreProviderKey(provider, "secret"); err == nil || !strings.Contains(err.Error(), "anthropic, ollama, openai") {
			t.Errorf("StoreProviderKey(%q) must refuse with the supported set, got %v", provider, err)
		}
		if _, err := ResolveProviderKey(provider, ""); err == nil || strings.Contains(err.Error(), provider) || !strings.Contains(err.Error(), "anthropic, ollama, openai") {
			t.Errorf("ResolveProviderKey(%q) must refuse with the supported set and must not echo the value, got %v", provider, err)
		}
	}
}

// TestProviderSandboxMappingLockstep is the #860 lockstep pin: the
// provider switch in docker/session-run.sh must map every provider to
// exactly the env var and egress host the Go layer carries, so the
// fence carves exactly the selected provider's key and opens exactly
// its host — never another provider's. It also pins the two arms the
// map cannot express: an unknown provider fails closed, and ollama's
// local gateway rides the shipped default allow-list (which itself
// names host.docker.internal and names no other provider's host).
func TestProviderSandboxMappingLockstep(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "..", "docker", "session-run.sh"))
	if err != nil {
		t.Fatalf("read session-run.sh: %v", err)
	}
	arm := regexp.MustCompile(`(?m)^ *([a-z*]+)\)\n *provider_key_var="([^"]*)"\n *provider_egress_host="([^"]*)"`)
	found := map[string][2]string{}
	for _, m := range arm.FindAllStringSubmatch(string(text), -1) {
		p, mapping := m[1], [2]string{m[2], m[3]}
		if _, dup := found[p]; dup {
			t.Errorf("provider %q has a duplicate case arm in session-run.sh", p)
		}
		found[p] = mapping
	}
	for _, p := range ProviderNames {
		wantKey, wantHost := ProviderEnvKeys[p], ProviderEgressHost(p)
		got, ok := found[p]
		if !ok {
			t.Errorf("session-run.sh has no case arm for provider %q; the fence map drifted from %v", p, found)
			continue
		}
		if got[0] != wantKey || got[1] != wantHost {
			t.Errorf("provider %q maps to (key %q, host %q) in Go but (key %q, host %q) in session-run.sh", p, wantKey, wantHost, got[0], got[1])
		}
	}
	bullet := strings.Index(string(text), "provider_key_var=\"\"")
	if bullet < 0 || len(found) == 0 {
		t.Fatal("the provider switch block in session-run.sh went missing")
	}
	tail := string(text)[bullet:]
	end := strings.Index(tail, "\nfi\n")
	if end < 0 {
		t.Fatal("the provider switch block never closes in session-run.sh")
	}
	block := tail[:end]
	starIdx := strings.Index(block, "*)\n")
	if starIdx < 0 || !strings.Contains(block[starIdx:], "exit 3") {
		t.Errorf("an unknown provider must fail closed in session-run.sh (case * leading to exit 3):\n%s", block)
	}
	if _, ok := found["mistral"]; ok {
		t.Errorf("session-run.sh must only armor the providers the Go layer resolves, not extra ones:\n%v", found)
	}

	defaults, err := os.ReadFile(filepath.Join("..", "..", "..", egressAllowHostsDefaultsPath))
	if err != nil {
		t.Fatalf("read %s: %v", egressAllowHostsDefaultsPath, err)
	}
	// Ollama's exemption is NO_PROXY (direct gateway traffic, never
	// through the proxy), not an allow-list entry — and no provider's
	// API host may be pre-baked into the shared defaults: the fence
	// opens exactly the selected session's provider host, additively.
	defaultsText := string(defaults)
	for _, p := range ProviderNames {
		if host := ProviderEgressHost(p); host != "" && strings.Contains(defaultsText, host) {
			t.Errorf("%s hard-codes provider host %s for %s — the provider appends its own host additively, the defaults must not pre-bake it", egressAllowHostsDefaultsPath, host, p)
		}
	}
}

// TestAdvisorSandboxMappingLockstep is the #1239 advisor mirror of the
// provider lockstep above: the advisor arm in docker/session-run.sh
// must map every advisor provider to exactly the egress host the Go
// layer carries (there is no key var — the advisor rides name-only,
// #1240 owns any key plumbing), an unknown advisor must fail closed,
// and no key for the advisor may be carved anywhere in the script.
func TestAdvisorSandboxMappingLockstep(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "..", "docker", "session-run.sh"))
	if err != nil {
		t.Fatalf("read session-run.sh: %v", err)
	}
	arm := regexp.MustCompile(`(?m)^ *([a-z*]+)\)\n *advisor_egress_host="([^"]*)"`)
	found := map[string]string{}
	for _, m := range arm.FindAllStringSubmatch(string(text), -1) {
		p, host := m[1], m[2]
		if _, dup := found[p]; dup {
			t.Errorf("advisor %q has a duplicate case arm in session-run.sh", p)
		}
		found[p] = host
	}
	for _, p := range ProviderNames {
		wantHost := ProviderEgressHost(p)
		got, ok := found[p]
		if !ok {
			t.Errorf("session-run.sh has no advisor arm for provider %q; the advisor map drifted from the worker map %v", p, found)
			continue
		}
		if got != wantHost {
			t.Errorf("advisor %q maps to host %q in Go but %q in session-run.sh — the advisor must reuse the worker's egress map", p, wantHost, got)
		}
	}
	head := strings.Index(string(text), "advisor_egress_host=\"\"")
	if head < 0 || len(found) == 0 {
		t.Fatal("the advisor switch block in session-run.sh went missing")
	}
	tail := string(text)[head:]
	end := strings.Index(tail, "\nfi\n")
	if end < 0 {
		t.Fatal("the advisor switch block never closes in session-run.sh")
	}
	block := tail[:end]
	starIdx := strings.Index(block, "*)\n")
	if starIdx < 0 || !strings.Contains(block[starIdx:], "exit 3") {
		t.Errorf("an unknown advisor must fail closed in session-run.sh (case * leading to exit 3):\n%s", block)
	}
	if _, ok := found["mistral"]; ok {
		t.Errorf("session-run.sh must only map the advisors the Go layer resolves, not extra ones:\n%v", found)
	}
	// The advisor is a name-only reference: no advisor key var may be
	// carved into the container env — the key leaves the launcher
	// env untouched until #1240 wires the consult engine.
	for _, line := range strings.Split(string(text), "\n") {
		if strings.Contains(line, "advisor") && strings.Contains(line, "KEY") {
			t.Errorf("session-run.sh must not carve an advisor key var (%q): the advisor rides name-only", line)
		}
	}
}
