package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const configTestToml = "factory.toml"

func pinKnobEnv(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for _, k := range []string{
		"QUEUE_MAX_PARALLEL", "QUEUE_MODEL", "QUEUE_SIGNALS",
		"QUEUE_CONFLICT_MAX_ATTEMPTS", "QUEUE_CI_MAX_ATTEMPTS",
		"QUEUE_TIMEOUT_SECONDS",
		"QUEUE_EGRESS_ALLOW_HOSTS", "QUEUE_DOCKER_IMAGE",
		"QUEUE_DOCKER_SCRIPT", "QUEUE_TIMER_INTERVAL", "QUEUE_PROVIDER", "OPENCODE_VERSION",
		"QUEUE_ADVISOR", "QUEUE_ADVISOR_MODEL",
	} {
		t.Setenv(k, "")
	}
	return dir
}

func TestParseRepoConfigMissingFile(t *testing.T) {
	cfg, err := ParseRepoConfig(filepath.Join(t.TempDir(), configTestToml))
	if err != nil || cfg != nil {
		t.Fatalf("missing file: want (nil, nil), got (%v, %v)", cfg, err)
	}
}

func TestParseRepoConfigValidAllKeys(t *testing.T) {
	body := "# header comment\n\n" +
		"max_parallel = 4\n" +
		"  model = \"provider/model\" # trailing comment with a # bare\n" +
		"signals = ' CI, ci , Reviews '\n" +
		"conflict_max_attempts=7\n" +
		"ci_max_attempts = 5\n" +
		"stall_seconds = 600\n" +
		"stall_max_attempts=2\n" +
		"timeout_seconds = 7200\n" +
		"egress_allow_hosts = ' host.docker.internal , registry.example.org '\n" +
		"provider = \"Anthropic\"\n" +
		"image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n" +
		"timer_interval = 15\n"
	path := filepath.Join(t.TempDir(), configTestToml)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := ParseRepoConfig(path)
	if err != nil {
		t.Fatalf("valid file must parse, got: %v", err)
	}
	want := map[string]string{
		"max_parallel":          "4",
		"model":                 "provider/model",
		"signals":               "ci,reviews",
		"conflict_max_attempts": "7",
		"ci_max_attempts":       "5",
		"stall_seconds":         "600",
		"stall_max_attempts":    "2",
		"timeout_seconds":       "7200",
		"egress_allow_hosts":    "host.docker.internal,registry.example.org",
		"provider":              "anthropic",
		"image":                 "ghcr.io/mlhamel/second-velocity-session:1.0.0",
		"timer_interval":        "15",
	}
	for key, wantValue := range want {
		if !cfg.set[key] {
			t.Errorf("%s: want set in the file", key)
		}
		if cfg.values[key] != wantValue {
			t.Errorf("%s = %q, want %q", key, cfg.values[key], wantValue)
		}
	}
}

// provider and backend are one knob under two file keys, so agreeing
// duplicates must parse on either spelling — the generic duplicate-key
// guard skips this pair and the provider case's agree/disagree check
// takes over.
func TestParseRepoConfigProviderAliasDuplicates(t *testing.T) {
	for _, c := range []struct {
		name string
		body string
		want string
	}{
		{"provider twice agreeing", "provider = \"anthropic\"\nprovider = \"Anthropic\"\n", "anthropic"},
		{"backend then provider agreeing", "backend = \"openai\"\nprovider = \"openai\"\n", "openai"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), configTestToml)
			if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := ParseRepoConfig(path)
			if err != nil {
				t.Fatalf("agreeing provider/backend duplicates must parse, got: %v", err)
			}
			if !cfg.set["provider"] || cfg.values["provider"] != c.want {
				t.Errorf("provider = %q (set=%v), want %q", cfg.values["provider"], cfg.set["provider"], c.want)
			}
		})
	}
}

func TestParseRepoConfigErrors(t *testing.T) {
	for _, c := range []struct {
		name     string
		body     string
		wantLine int
		wantSub  string
	}{
		{"unknown key", "parallels = 2\n", 1, "unknown key"},
		{"duplicate key", "max_parallel = 2\nmax_parallel = 3\n", 2, "duplicate key"},
		{"bad integer", "max_parallel = two\n", 1, "takes an integer"},
		{"below one", "timeout_seconds = 0\n", 1, "must be >= 1"},
		{"bare model", "model = gpt-5\n", 1, "takes a quoted string"},
		{"empty model", "model = \"\"\n", 1, "model is empty"},
		{"bare provider", "provider = anthropic\n", 1, "takes a quoted string"},
		{"empty provider", "provider = \"\"\n", 1, "provider is empty"},
		{"whitespace provider", "provider = \"   \"\n", 1, "provider is empty"},
		{"unknown provider", "provider = \"mistral\"\n", 1, "unknown provider"},
		{"backend unknown provider", "backend = \"palm\"\n", 1, "unknown provider"},
		{"provider and backend disagree", "provider = \"anthropic\"\nbackend = \"openai\"\n", 2, "provider and backend disagree"},
		{"backend then provider disagree", "backend = \"anthropic\"\nprovider = \"openai\"\n", 2, "provider and backend disagree"},
		{"bare advisor", "advisor = anthropic\n", 1, "takes a quoted string"},
		{"empty advisor", "advisor = \"\"\n", 1, "advisor is empty"},
		{"whitespace advisor", "advisor = \"   \"\n", 1, "advisor is empty"},
		{"unknown advisor", "advisor = \"gemini\"\n", 1, "unknown advisor provider"},
		{"bare advisor_model", "advisor_model = claude\n", 1, "takes a quoted string"},
		{"empty advisor_model", "advisor_model = \"\"\n", 1, "advisor_model is empty"},
		{"unknown signal", "signals = \"conflicts,deploy\"\n", 1, "unknown signal"},
		{"signals all empty", "signals = \",,\"\n", 1, "no signal survives"},
		{"egress all empty", "egress_allow_hosts = ' , '\n", 1, "no host survives"},
		{"egress bare token", "egress_allow_hosts = host.a\n", 1, "takes a quoted string"},
		{"bare image", "image = ghcr.io/x/y:1\n", 1, "takes a quoted string"},
		{"empty image", "image = \"\"\n", 1, "image is empty"},
		{"whitespace image", "image = \"   \"\n", 1, "image is empty"},
		{"unterminated basic", "model = \"gpt\n", 1, "unterminated"},
		{"unterminated literal", "signals = 'conflicts\n", 1, "unterminated"},
		{"text after value", "model = \"gpt\" extra\n", 1, "unexpected text after the value"},
		{"escape sequences", "model = \"a\\tb\"\n", 1, "escape sequences"},
		{"no value", "model =\n", 1, "has no value"},
		{"no equals", "garbage\n", 1, "want `key = value`"},
		{"uppercase key", "MAX_PARALLEL = 2\n", 1, "not a bare lowercase key"},
		{"interval zero", "timer_interval = 0\n", 1, "not a legal cadence"},
		{"interval non-divisor", "timer_interval = 7\n", 1, "not a legal cadence"},
		{"interval over thirty", "timer_interval = 45\n", 1, "not a legal cadence"},
		{"interval negative", "timer_interval = -1\n", 1, "not a legal cadence"},
		{"interval not a number", "timer_interval = x\n", 1, "takes a whole number"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), configTestToml)
			if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := ParseRepoConfig(path)
			if err == nil {
				t.Fatalf("want a parse error, got nil for:\n%s", c.body)
			}
			wantPrefix := path + ": line " + strconv.Itoa(c.wantLine) + ": "
			if !strings.HasPrefix(err.Error(), wantPrefix) {
				t.Errorf("error must open with %q, got %q", wantPrefix, err.Error())
			}
			if !strings.Contains(err.Error(), c.wantSub) {
				t.Errorf("error must contain %q, got %q", c.wantSub, err.Error())
			}
		})
	}
}

func TestApplyRepoConfigPrecedence(t *testing.T) {
	e := &Env{MaxParallel: "8", DockerImage: "registry.example/env:1", Provider: "env/provider"}
	cfg := &repoConfig{
		values: map[string]string{
			"max_parallel": "4",
			"model":        "p/m",
			"provider":     "anthropic",
			"image":        "ghcr.io/file:2",
		},
		set: map[string]bool{
			"max_parallel": true,
			"model":        true,
			"provider":     true,
			"image":        true,
		},
	}
	sources := applyRepoConfig(e, cfg)
	if e.MaxParallel != "8" {
		t.Errorf("env must beat the file: MaxParallel = %q, want 8", e.MaxParallel)
	}
	if e.Model != "p/m" {
		t.Errorf("the file fills the env gap: Model = %q, want p/m", e.Model)
	}
	if e.Provider != "env/provider" {
		t.Errorf("env must beat the file: Provider = %q, want env/provider", e.Provider)
	}
	if e.DockerImage != "registry.example/env:1" {
		t.Errorf("env must beat the file: DockerImage = %q, want registry.example/env:1", e.DockerImage)
	}
	if sources["max_parallel"] != "env" || sources["model"] != "file" || sources["image"] != "env" {
		t.Errorf("sources: max_parallel %q, model %q, image %q — want env, file, env", sources["max_parallel"], sources["model"], sources["image"])
	}
	if sources["provider"] != "env" {
		t.Errorf("sources: provider %q, want env — the env var must beat the file", sources["provider"])
	}
	for _, key := range []string{"signals", "conflict_max_attempts", "ci_max_attempts", "stall_seconds", "stall_max_attempts", "timeout_seconds"} {
		if sources[key] != "default" {
			t.Errorf("sources[%s] = %q, want default", key, sources[key])
		}
	}
}

// #1240: consult_max is the one integer knob where 0 is a legal file
// value — the documented kill switch, same contract as the env var —
// while a negative stays rejected.
func TestParseRepoConfigConsultMax(t *testing.T) {
	cases := []struct {
		raw  string
		ok   bool
		want string
	}{
		{"0", true, "0"},
		{"1", true, "1"},
		{"3", true, "3"},
		{"-1", false, ""},
		{"abc", false, ""},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), configTestToml)
			if err := os.WriteFile(path, []byte("consult_max = "+c.raw+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := ParseRepoConfig(path)
			if c.ok {
				if err != nil {
					t.Fatalf("consult_max = %s must parse, got: %v", c.raw, err)
				}
				if !cfg.set["consult_max"] || cfg.values["consult_max"] != c.want {
					t.Fatalf("consult_max = %q (set %v) with file %q, want set %v = %q", cfg.values["consult_max"], cfg.set["consult_max"], c.raw, true, c.want)
				}
				return
			}
			if err == nil || cfg != nil {
				t.Fatalf("consult_max = %v must not parse, got (%v, %v)", c.raw, cfg, err)
			}
		})
	}
}

func TestSeedRepoConfigFreshAndExisting(t *testing.T) {
	dir := t.TempDir()
	line, err := SeedRepoConfig(dir)
	if err != nil {
		t.Fatalf("fresh scaffold: %v", err)
	}
	if !strings.Contains(line, "scaffolded") {
		t.Errorf("fresh scaffold line %q must say scaffolded", line)
	}
	body, err := os.ReadFile(filepath.Join(dir, configTestToml))
	if err != nil {
		t.Fatal(err)
	}
	for _, knob := range configKnobs {
		if !strings.Contains(string(body), "# "+knob.fileKey+" = ") {
			t.Errorf("scaffold must carry %q as a commented key:\n%s", knob.fileKey, body)
		}
	}
	custom := "# mine\n"
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	line, err = SeedRepoConfig(dir)
	if err != nil {
		t.Fatalf("existing scaffold: %v", err)
	}
	if !strings.Contains(line, "already present") {
		t.Errorf("existing file line %q must say already present", line)
	}
	body, err = os.ReadFile(filepath.Join(dir, configTestToml))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != custom {
		t.Errorf("existing file must be left as is, got:\n%s", body)
	}
}

// applyKnobsTestFile writes a factory.toml with the given body into a
// fresh temp dir and returns the dir and the file's path.
func applyKnobsTestFile(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, configTestToml)
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir, path
}

// #858 — the setup knob writer: a scaffold's commented examples flip
// to real assignments, an existing assignment rewrites in place, a
// key-less file gains appended lines, an exact match is a no-op (the
// re-run stays byte-identical) and an unknown provider is refused
// without echoing the value.
func TestApplyRepoConfigKnobs(t *testing.T) {
	t.Run("flips the scaffold examples", func(t *testing.T) {
		dir, path := applyKnobsTestFile(t, RepoConfigScaffold)
		changed, err := ApplyRepoConfigKnobs(dir, "anthropic", "claude-sonnet-4-5")
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if !changed {
			t.Fatal("changed = false, want true for a scaffold flip")
		}
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `provider = "anthropic"`+"\n") {
			t.Errorf("provider line not flipped:\n%s", body)
		}
		if !strings.Contains(string(body), `model = "claude-sonnet-4-5"`+"\n") {
			t.Errorf("model line not flipped:\n%s", body)
		}
		if strings.Contains(string(body), `# provider =`) || strings.Contains(string(body), `# model =`) {
			t.Errorf("commented examples must be gone:\n%s", body)
		}
		// The untouched knobs stay commented where they were.
		if !strings.Contains(string(body), "# max_parallel = 2\n") {
			t.Errorf("unrelated commented knobs must stay:\n%s", body)
		}
		cfg, err := ParseRepoConfig(path)
		if err != nil {
			t.Fatalf("rewritten file does not parse: %v", err)
		}
		if cfg.values["provider"] != "anthropic" || cfg.values["model"] != "claude-sonnet-4-5" {
			t.Errorf("parsed provider/model = %q/%q, want the written ones", cfg.values["provider"], cfg.values["model"])
		}
	})

	t.Run("rewrites an existing assignment", func(t *testing.T) {
		body := `# mine
provider = "openai"
`
		dir, path := applyKnobsTestFile(t, body)
		if _, err := ApplyRepoConfigKnobs(dir, "anthropic", ""); err != nil {
			t.Fatalf("apply: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := `# mine
provider = "anthropic"
`
		if string(got) != want {
			t.Errorf("rewrite:\ngot:  %s\nwant: %s", got, want)
		}
	})

	t.Run("appends to a key-less file", func(t *testing.T) {
		dir, path := applyKnobsTestFile(t, "# mine\n")
		if _, err := ApplyRepoConfigKnobs(dir, "openai", "gpt-5.1"); err != nil {
			t.Fatalf("apply: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := "# mine\nprovider = \"openai\"\nmodel = \"gpt-5.1\"\n"
		if string(got) != want {
			t.Errorf("append:\ngot:  %s\nwant: %s", got, want)
		}
	})

	t.Run("second run is byte-identical", func(t *testing.T) {
		dir, path := applyKnobsTestFile(t, RepoConfigScaffold)
		if _, err := ApplyRepoConfigKnobs(dir, "anthropic", "claude-sonnet-4-5"); err != nil {
			t.Fatalf("first apply: %v", err)
		}
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		changed, err := ApplyRepoConfigKnobs(dir, "anthropic", "claude-sonnet-4-5")
		if err != nil {
			t.Fatalf("second apply: %v", err)
		}
		if changed {
			t.Error("second apply changed = true, want false")
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(before) != string(after) {
			t.Errorf("idempotent re-run changed bytes:\nbefore: %s\nafter:  %s", before, after)
		}
	})

	t.Run("empty values write nothing", func(t *testing.T) {
		body := "# mine\n"
		dir, path := applyKnobsTestFile(t, body)
		changed, err := ApplyRepoConfigKnobs(dir, "", "")
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if changed {
			t.Error("changed = true, want false for empty values")
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != body {
			t.Errorf("file must be untouched, got:\n%s", got)
		}
	})

	t.Run("one knob alone", func(t *testing.T) {
		body := `provider = "anthropic"
`
		dir, path := applyKnobsTestFile(t, body)
		if _, err := ApplyRepoConfigKnobs(dir, "anthropic", "mymodel"); err != nil {
			t.Fatalf("apply: %v", err)
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		want := `provider = "anthropic"
model = "mymodel"
`
		if string(got) != want {
			t.Errorf("provider line must stay untouched:\ngot:  %s\nwant: %s", got, want)
		}
	})

	t.Run("unknown provider refuses without echoing", func(t *testing.T) {
		body := "# mine\n"
		dir, path := applyKnobsTestFile(t, body)
		changed, err := ApplyRepoConfigKnobs(dir, "sk-ant-secretvalue", "")
		if err == nil {
			t.Fatal("apply must refuse an unknown provider")
		}
		if changed {
			t.Error("a refused apply must not report changed")
		}
		if strings.Contains(err.Error(), "secretvalue") {
			t.Errorf("error must not echo the value: %v", err)
		}
		got, err2 := os.ReadFile(path)
		if err2 != nil {
			t.Fatal(err2)
		}
		if string(got) != body {
			t.Errorf("file must be untouched by a refusal, got:\n%s", got)
		}
	})

	t.Run("absent file scaffolds with the knobs", func(t *testing.T) {
		dir, path := applyKnobsTestFile(t, "")
		changed, err := ApplyRepoConfigKnobs(dir, "openai", "gpt-5.1")
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if !changed {
			t.Fatal("changed = false, want true for the belt-and-braces scaffold")
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), `provider = "openai"`+"\n") {
			t.Errorf("provider knob missing:\n%s", got)
		}
	})
}

// #743 — the scaffold itself must stay valid TOML in the #521 shape
// and change nothing on its own: every documented key sits commented
// out — the numeric knobs at their built-in defaults, the rest
// illustrative examples — so loading the bare scaffold yields the
// all-default source map: uncommenting a key is the opt-in.
func TestRepoConfigScaffoldParsesAllDefaults(t *testing.T) {
	dir := pinKnobEnv(t)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", dir)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	t.Setenv("QUEUE_PROVIDER", "")
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(RepoConfigScaffold), 0o644); err != nil {
		t.Fatal(err)
	}
	e := FromEnv()
	if e.ConfigErr != nil {
		t.Fatalf("scaffold does not parse: %v", e.ConfigErr)
	}
	if !e.ConfigPresent {
		t.Fatal("ConfigPresent = false, want true for the scaffolded file")
	}
	for _, knob := range configKnobs {
		if got := e.ConfigSources[knob.fileKey]; got != "default" {
			t.Errorf("scaffold sources[%s] = %q, want default — a commented key must not register", knob.fileKey, got)
		}
		if !strings.Contains(RepoConfigScaffold, "# "+knob.fileKey+" = ") {
			t.Errorf("scaffold is missing the commented line for %s", knob.fileKey)
		}
	}
}

// TestRepoConfigScaffoldPinsNumericDefaults pins the scaffold's
// commented numeric literals to the live built-in defaults (#752): a
// default bumped in env.go must force the scaffold to follow it so
// factory setup never seeds a stale commented default. Only the six
// numeric keys have true defaults to pin — model, egress_allow_hosts
// and image show illustrative examples, and their presence is
// asserted in TestSeedRepoConfigFreshAndExisting.
func TestRepoConfigScaffoldPinsNumericDefaults(t *testing.T) {
	pinKnobEnv(t)
	env := &Env{}
	defaults := map[string]string{
		"max_parallel":          strconv.Itoa(env.GetEffectiveMaxParallel()),
		"conflict_max_attempts": strconv.Itoa(env.GetConflictMaxAttempts()),
		"ci_max_attempts":       strconv.Itoa(env.GetCiMaxAttempts()),
		"stall_seconds":         strconv.Itoa(env.GetStallSeconds()),
		"stall_max_attempts":    strconv.Itoa(env.GetStallMaxAttempts()),
		"timeout_seconds":       env.GetTimeoutSeconds(),
		"timer_interval":        strconv.Itoa(env.GetTimerIntervalMinutes()),
	}
	for key, want := range defaults {
		m := regexp.MustCompile(`(?m)^# ` + key + ` = (.+)$`).FindStringSubmatch(RepoConfigScaffold)
		if m == nil {
			t.Fatalf("scaffold must carry %q as a commented assignment:\n%s", key, RepoConfigScaffold)
		}
		if got := strings.TrimSpace(m[1]); got != want {
			t.Errorf("scaffold pins %q = %q, want %q — the built-in default it must not drift from", key, got, want)
		}
	}
}

func TestLoadRepoConfigFoldsFileUnderEnv(t *testing.T) {
	for _, c := range []struct {
		name        string
		envKey      string
		envValue    string
		file        string
		wantFunc    func(e *Env) bool
		wantSources map[string]string
	}{
		{
			name:     "file only",
			file:     "max_parallel = 3\ntimeout_seconds = 900\n",
			wantFunc: func(e *Env) bool { return e.MaxParallel == "3" && e.TimeoutSeconds == "900" },
			wantSources: map[string]string{
				"max_parallel": "file", "timeout_seconds": "file",
				"model": "default", "signals": "default", "conflict_max_attempts": "default",
			},
		},
		{
			name:     "env beats file",
			envKey:   "QUEUE_MAX_PARALLEL",
			envValue: "9",
			file:     "max_parallel = 3\n",
			wantFunc: func(e *Env) bool { return e.MaxParallel == "9" },
			wantSources: map[string]string{
				"max_parallel": "env", "model": "default", "signals": "default",
				"conflict_max_attempts": "default", "timeout_seconds": "default",
			},
		},
		{
			name:     "no file",
			file:     "",
			wantFunc: func(e *Env) bool { return e.MaxParallel == "" && e.Model == "" },
			wantSources: map[string]string{
				"max_parallel": "default", "model": "default", "signals": "default",
				"conflict_max_attempts": "default", "timeout_seconds": "default",
			},
		},
		{
			name:     "image file only",
			file:     "image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n",
			wantFunc: func(e *Env) bool { return e.DockerImage == "ghcr.io/mlhamel/second-velocity-session:1.0.0" },
			wantSources: map[string]string{
				"image": "file",
			},
		},
		{
			name:     "image env beats file",
			envKey:   "QUEUE_DOCKER_IMAGE",
			envValue: "registry.example/session:9",
			file:     "image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n",
			wantFunc: func(e *Env) bool { return e.DockerImage == "registry.example/session:9" },
			wantSources: map[string]string{
				"image": "env",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			t.Setenv("QUEUE_REPO", "mlhamel/factory")
			t.Setenv("QUEUE_REPO_DIR", dir)
			t.Setenv("QUEUE_LOG_DIR", "")
			t.Setenv("QUEUE_BOT_USER", "")
			t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
			t.Setenv("QUEUE_PROVIDER", "")
			if c.envKey != "" {
				t.Setenv(c.envKey, c.envValue)
			}
			if c.file != "" {
				if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(c.file), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			e := FromEnv()
			if e.ConfigErr != nil {
				t.Fatalf("ConfigErr: %v", e.ConfigErr)
			}
			if e.ConfigPath != filepath.Join(dir, configTestToml) {
				t.Errorf("ConfigPath = %q, want %q", e.ConfigPath, filepath.Join(dir, configTestToml))
			}
			if want, got := c.file != "", e.ConfigPresent; got != want {
				t.Errorf("ConfigPresent = %v, want %v", got, want)
			}
			if !c.wantFunc(e) {
				t.Errorf("file values not folded as expected:\n%s", c.file)
			}
			for key, want := range c.wantSources {
				if got := e.ConfigSources[key]; got != want {
					t.Errorf("sources[%s] = %q, want %q", key, got, want)
				}
			}
		})
	}
}

func TestLoadRepoConfigBrokenFileIsConfigErr(t *testing.T) {
	dir := pinKnobEnv(t)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", dir)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	t.Setenv("QUEUE_PROVIDER", "")
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte("max_parallel = 2\nmax_parallel = 3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := FromEnv()
	if e.ConfigErr == nil {
		t.Fatal("want ConfigErr on a duplicate key, got nil")
	}
	if !strings.Contains(e.ConfigErr.Error(), "line 2") {
		t.Errorf("ConfigErr must name the line, got %q", e.ConfigErr.Error())
	}
	if len(e.ConfigSources) != 0 {
		t.Errorf("ConfigSources must be empty on an error, got %v", e.ConfigSources)
	}
}

func TestQueueConfigAbsentFile(t *testing.T) {
	dir := pinKnobEnv(t)
	e := &Env{RepoDir: dir}
	e.LoadRepoConfig()
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	wantHeader := e.ConfigPath + ": absent — every knob takes its default (scaffold: factory setup)"
	if !strings.Contains(out, wantHeader) {
		t.Errorf("output must carry the absent header %q:\n%s", wantHeader, out)
	}
	for knob, row := range map[string]string{
		"max_parallel":          "2 default",
		"model":                 "(opencode default) default",
		"provider":              "(none) default",
		"signals":               "conflicts,ci,reviews default",
		"conflict_max_attempts": "3 default",
		"ci_max_attempts":       "2 default",
		"stall_seconds":         "900 default",
		"stall_max_attempts":    "3 default",
		"timeout_seconds":       "3600 default",
		"egress_allow_hosts":    "(none) default",
		"egress_allow_list":     "(docker/egress-allow-hosts.txt not found) default",
		"image":                 "(base image) default",
	} {
		assertConfigRow(t, out, knob+" "+row)
	}
}

func TestQueueConfigWithFileAndEnv(t *testing.T) {
	dir := pinKnobEnv(t)
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(
		"max_parallel = 4\nmodel = \"p/m\"\nprovider = \"Anthropic\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Env{RepoDir: dir, Model: "env/model", TimeoutSeconds: "1800"}
	e.LoadRepoConfig()
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	wantHeader := e.ConfigPath + " (file overrides the defaults; env overrides the file)"
	if !strings.Contains(out, wantHeader) {
		t.Errorf("output must carry the present header %q:\n%s", wantHeader, out)
	}
	for knob, row := range map[string]string{
		"max_parallel":          "4 file",
		"model":                 "env/model env",
		"provider":              "anthropic file",
		"signals":               "conflicts,ci,reviews default",
		"conflict_max_attempts": "3 default",
		"ci_max_attempts":       "2 default",
		"stall_seconds":         "900 default",
		"stall_max_attempts":    "3 default",
		"timeout_seconds":       "1800 env",
		"egress_allow_hosts":    "(none) default",
		"egress_allow_list":     "(docker/egress-allow-hosts.txt not found),api.anthropic.com default + provider",
		"image":                 "(base image) default",
	} {
		assertConfigRow(t, out, knob+" "+row)
	}
}

// wantDefaultEgress is the exact fence allow-list the runner loads
// from docker/egress-allow-hosts.txt (#612) — the no-op repo must get
// exactly today's list, so the fixture pins it host by host.
const wantDefaultEgress = "api.github.com,github.com,proxy.golang.org,sum.golang.org," +
	"crates.io,index.crates.io,static.crates.io,static.rust-lang.org," +
	"registry.npmjs.org,models.opencode.ai"

// writeDockerEgressFixture lays down the runner's data file the way
// the repo ships it, so the renderer resolves the defaults beside the
// script the way a drainer checkout looks.
func writeDockerEgressFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := "# fence defaults (#649)\napi.github.com\n" +
		"github.com\nproxy.golang.org\n\nsum.golang.org\ncrates.io\n" +
		"index.crates.io\nstatic.crates.io  # trailing reasonless comment\nstatic.rust-lang.org\n" +
		"registry.npmjs.org\nmodels.opencode.ai\n"
	if err := os.WriteFile(filepath.Join(dir, "docker", "egress-allow-hosts.txt"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQueueConfigEgressListSources(t *testing.T) {
	for _, c := range []struct {
		name     string
		fileBody string
		envValue string
		knobRow  string
		listRow  string
	}{
		{
			name:    "no-op repo takes exactly the shipped default list",
			knobRow: "egress_allow_hosts (none) default",
			listRow: "egress_allow_list " + wantDefaultEgress + " default",
		},
		{
			name:     "file extras are additive to the defaults",
			fileBody: "egress_allow_hosts = ' host.docker.internal , Registry.Example '\n",
			knobRow:  "egress_allow_hosts host.docker.internal,Registry.Example file",
			listRow:  "egress_allow_list " + wantDefaultEgress + ",host.docker.internal,Registry.Example default + file",
		},
		{
			name:     "env extras ride over the file extras",
			fileBody: "egress_allow_hosts = 'host.docker.internal'\n",
			envValue: "registry.example.org",
			knobRow:  "egress_allow_hosts registry.example.org env",
			listRow:  "egress_allow_list " + wantDefaultEgress + ",registry.example.org default + env",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			writeDockerEgressFixture(t, dir)
			if c.fileBody != "" {
				if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(c.fileBody), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("QUEUE_EGRESS_ALLOW_HOSTS", c.envValue)
			e := &Env{RepoDir: dir, EgressAllowHosts: c.envValue}
			e.LoadRepoConfig()
			out, err := QueueConfig(e)
			if err != nil {
				t.Fatalf("QueueConfig: %v", err)
			}
			if c.envValue != "" {
				if e.EgressAllowHosts != c.envValue {
					t.Errorf("the env value must survive, got %q", e.EgressAllowHosts)
				}
			} else if c.fileBody != "" {
				if e.EgressAllowHosts != "host.docker.internal,Registry.Example" {
					t.Errorf("the file value must fold in trimmed, got %q", e.EgressAllowHosts)
				}
			}
			assertConfigRow(t, out, c.knobRow)
			assertConfigRow(t, out, c.listRow)
		})
	}
}

// TestQueueConfigTimerIntervalRow pins the effective-cadence row
// (#679): the knob shows the minutes the timer will actually render —
// 1 when nothing sets it, the file or env value when one does — with
// the same source suffix the other knobs carry.
func TestQueueConfigTimerIntervalRow(t *testing.T) {
	for _, c := range []struct {
		name      string
		fileBody  string
		envValue  string
		wantRow   string
		wantField string
	}{
		{"nothing set shows the built-in 1", "", "", "timer_interval 1 default", ""},
		{"file value folds in", "timer_interval = 15\n", "", "timer_interval 15 file", "15"},
		{"env rides over file", "timer_interval = 20\n", "30", "timer_interval 30 env", "30"},
		{"garbage env falls back", "", "banana", "timer_interval 1 env", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			if c.fileBody != "" {
				if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(c.fileBody), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("QUEUE_TIMER_INTERVAL", c.envValue)
			e := &Env{RepoDir: dir, TimerInterval: c.envValue}
			e.LoadRepoConfig()
			if c.wantField != "" && e.TimerInterval != c.wantField {
				t.Errorf("the effective value must be %q, got %q", c.wantField, e.TimerInterval)
			}
			out, err := QueueConfig(e)
			if err != nil {
				t.Fatalf("QueueConfig: %v", err)
			}
			assertConfigRow(t, out, c.wantRow)
		})
	}
}

// TestQueueConfigImageRow pins the image row across the same surface
// the other knobs cover: the unresolvable `(base image)` placeholder,
// the versions.env-derived pin behind the staged session script, the
// file value and the env ride (#722).
func TestQueueConfigImageRow(t *testing.T) {
	for _, c := range []struct {
		name      string
		stagePin  bool
		fileBody  string
		envValue  string
		wantRow   string
		wantField string
	}{
		{"nothing set shows the base image placeholder", false, "", "", "image (base image) default", ""},
		{"staged script derives the versions.env pin", true, "", "", "image factory-queue-factory:8.8.8 default", ""},
		{"file value folds in", false, "image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n", "", "image ghcr.io/mlhamel/second-velocity-session:1.0.0 file", "ghcr.io/mlhamel/second-velocity-session:1.0.0"},
		{"env rides over file", false, "image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n", "registry.example/session:9", "image registry.example/session:9 env", "registry.example/session:9"},
		{"whitespace env is unset — the file stands", false, "image = \"ghcr.io/mlhamel/second-velocity-session:1.0.0\"\n", "   ", "image ghcr.io/mlhamel/second-velocity-session:1.0.0 file", "ghcr.io/mlhamel/second-velocity-session:1.0.0"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			if c.stagePin {
				scriptDir := filepath.Join(dir, "docker")
				if err := os.MkdirAll(scriptDir, 0o755); err != nil {
					t.Fatal(err)
				}
				script := filepath.Join(scriptDir, "session-run.sh")
				if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "versions.env"), []byte("OPENCODE_VERSION=\"${OPENCODE_VERSION:-8.8.8}\"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if c.fileBody != "" {
				if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(c.fileBody), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("QUEUE_DOCKER_IMAGE", c.envValue)
			// DockerImage mirrors FromEnv: the env var is trimmed on
			// the way in, so whitespace is unset like an empty value.
			e := &Env{RepoDir: dir, DockerImage: strings.TrimSpace(c.envValue)}
			e.LoadRepoConfig()
			if c.wantField != "" && e.DockerImage != c.wantField {
				t.Errorf("the effective value must be %q, got %q", c.wantField, e.DockerImage)
			}
			out, err := QueueConfig(e)
			if err != nil {
				t.Fatalf("QueueConfig: %v", err)
			}
			assertConfigRow(t, out, c.wantRow)
		})
	}
}

// TestQueueConfigEgressListNotFoundKeepsExtras pins the not-found
// row's consistency (#649 review nit): with the defaults file absent
// the list row leads with the note and still carries the extras, so
// it keeps agreeing with its source.
func TestQueueConfigEgressListNotFoundKeepsExtras(t *testing.T) {
	dir := pinKnobEnv(t)
	t.Setenv("QUEUE_EGRESS_ALLOW_HOSTS", "registry.example.org")
	e := &Env{RepoDir: dir, EgressAllowHosts: "registry.example.org"}
	e.LoadRepoConfig()
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	assertConfigRow(t, out,
		"egress_allow_list (docker/egress-allow-hosts.txt not found),registry.example.org default + env")
}

// The same render with no extras stays the bare not-found row.
func TestQueueConfigEgressListNotFoundBare(t *testing.T) {
	dir := pinKnobEnv(t)
	e := &Env{RepoDir: dir}
	e.LoadRepoConfig()
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	assertConfigRow(t, out,
		"egress_allow_list (docker/egress-allow-hosts.txt not found) default")
}

func assertConfigRow(t *testing.T, out, want string) {
	t.Helper()
	key, rest, _ := strings.Cut(want, " ")
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == key && strings.Join(fields[1:], " ") == rest {
			return
		}
	}
	t.Errorf("output missing config row %q:\n%s", want, out)
}

// TestQueueConfigEgressListProviderRow pins the #860 provider row:
// the effective allow-list appends exactly the selected provider's API
// host — anthropic's or openai's — and the source tag grows a
// "+ provider" suffix so the row never reports a host it did not add;
// ollama adds no host (its gateway is NO_PROXY-exempt) and no provider
// keeps today's list byte-for-byte.
func TestQueueConfigEgressListProviderRow(t *testing.T) {
	for _, c := range []struct {
		name     string
		provider string
		listRow  string
	}{
		{
			name:     "no provider keeps the exact default list",
			provider: "",
			listRow:  "egress_allow_list " + wantDefaultEgress + " default",
		},
		{
			name:     "anthropic appends api.anthropic.com",
			provider: "anthropic",
			listRow:  "egress_allow_list " + wantDefaultEgress + ",api.anthropic.com default + provider",
		},
		{
			name:     "openai appends api.openai.com",
			provider: "openai",
			listRow:  "egress_allow_list " + wantDefaultEgress + ",api.openai.com default + provider",
		},
		{
			name:     "ollama appends no host",
			provider: "ollama",
			listRow:  "egress_allow_list " + wantDefaultEgress + " default",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			writeDockerEgressFixture(t, dir)
			e := &Env{RepoDir: dir, Provider: c.provider}
			e.LoadRepoConfig()
			out, err := QueueConfig(e)
			if err != nil {
				t.Fatalf("QueueConfig: %v", err)
			}
			if c.provider != "" {
				assertConfigRow(t, out, "provider "+c.provider+" env")
			}
			assertConfigRow(t, out, c.listRow)
		})
	}
}

// --- advisor (#1239): the opt-in second provider ---------------------------

// TestRepoConfigAdvisorDefaultsDisabled is the advisor half of AC1:
// without the advisor pair everything reads byte-identical to the
// pre-#1239 posture — the fields stay empty, the credential gate is a
// no-op (no ConfigErr), both knobs report their default source and the
// display renders the disabled rows.
func TestRepoConfigAdvisorDefaultsDisabled(t *testing.T) {
	dir := pinKnobEnv(t)
	e := &Env{RepoDir: dir}
	e.LoadRepoConfig()
	if e.ConfigErr != nil {
		t.Fatalf("an unset advisor must gate nothing: %v", e.ConfigErr)
	}
	if e.Advisor != "" || e.AdvisorModel != "" {
		t.Errorf("unset advisor must leave both fields empty, got (%q, %q)", e.Advisor, e.AdvisorModel)
	}
	if got := e.ConfigSources["advisor"]; got != "default" {
		t.Errorf("advisor source = %q, want the %q default", got, "default")
	}
	if got := e.ConfigSources["advisor_model"]; got != "default" {
		t.Errorf("advisor_model source = %q, want the %q default", got, "default")
	}
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	assertConfigRow(t, out, "advisor (disabled) default")
	assertConfigRow(t, out, "advisor_model (none) default")
}

// TestAdvisorModelWithoutAdvisorIsAnInertKnob pins the pair check: a
// file may not carry advisor_model alone — the knob would sit inert
// (the advisor stays off) and that silent-disabling is exactly what a
// config error must refuse.
func TestAdvisorModelWithoutAdvisorIsAnInertKnob(t *testing.T) {
	dir := pinKnobEnv(t)
	path := filepath.Join(dir, configTestToml)
	if err := os.WriteFile(path, []byte(
		"provider = \"anthropic\"\nadvisor_model = \"oai/gpt-5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseRepoConfig(path); err == nil {
		t.Fatal("advisor_model alone must refuse to parse, got nil")
	} else if !strings.Contains(err.Error(), "advisor_model set without advisor") {
		t.Errorf("the error must name the pair rule, got %q", err.Error())
	} else if !strings.Contains(err.Error(), path) {
		t.Errorf("the error must name the file, got %q", err.Error())
	}
	// The env layer cannot fail this way (the pair check rides the
	// file parse), so the display must at least make the asymmetry
	// visible: the advisor row reads disabled next to a set model.
	// A fresh dir — the file above would fail the pair check the
	// same way for the file layer, and this branch pins the env
	// posture, not another copy of it.
	t.Setenv("QUEUE_ADVISOR", "")
	t.Setenv("QUEUE_ADVISOR_MODEL", "oai/gpt-5")
	e := &Env{RepoDir: pinKnobEnv(t), AdvisorModel: "oai/gpt-5"}
	e.LoadRepoConfig()
	if e.ConfigErr != nil {
		t.Fatalf("an env-only advisor_model must not gate: %v", e.ConfigErr)
	}
	out, err := QueueConfig(e)
	if err != nil {
		t.Fatalf("QueueConfig: %v", err)
	}
	assertConfigRow(t, out, "advisor (disabled) default")
	assertConfigRow(t, out, "advisor_model oai/gpt-5 env")
}

// #1241: the four budget knobs ride the advisor pair rule — each one
// is dead weight while the advisor is off, so a file may not carry a
// budget key alone; the error names the key and the file.
// TestAdvisorBudgetKeysWithoutAdvisorAreInertKnobs pins the pair
// check for the four budget keys: without an advisor each would sit
// inert (the caps and the stop rule stay off), and that
// silent-disabling is exactly what a config error must refuse.
func TestAdvisorBudgetKeysWithoutAdvisorAreInertKnobs(t *testing.T) {
	for _, key := range []string{"advisor_budget_count", "advisor_budget_cost", "advisor_strikes", "advisor_redemptions"} {
		t.Run(key, func(t *testing.T) {
			dir := pinKnobEnv(t)
			path := filepath.Join(dir, configTestToml)
			if err := os.WriteFile(path, []byte(
				"provider = \"anthropic\"\n"+key+" = 1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if _, err := ParseRepoConfig(path); err == nil {
				t.Fatalf("%s alone must refuse to parse, got nil", key)
			} else if !strings.Contains(err.Error(), key+" set without advisor") {
				t.Errorf("the error must name the pair rule for %s, got %q", key, err.Error())
			} else if !strings.Contains(err.Error(), path) {
				t.Errorf("the error must name the file, got %q", err.Error())
			}
		})
	}
}

// #1241: advisor_redemptions shares the budget integer case — 0 is
// the legal explicit off (the stop rule never arms, the episode parks
// at the threshold) while a negative or a non-integer is refused.
// The advisor line rides along: the pair rule refuses a lone budget
// key before the parse case is ever reached.
func TestParseRepoConfigAdvisorRedemptions(t *testing.T) {
	cases := []struct {
		raw  string
		ok   bool
		want string
	}{
		{"0", true, "0"},
		{"1", true, "1"},
		{"3", true, "3"},
		{"-1", false, ""},
		{"abc", false, ""},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), configTestToml)
			if err := os.WriteFile(path, []byte("advisor = \"ollama\"\nadvisor_redemptions = "+c.raw+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := ParseRepoConfig(path)
			if c.ok {
				if err != nil {
					t.Fatalf("advisor_redemptions = %s must parse, got: %v", c.raw, err)
				}
				if !cfg.set["advisor_redemptions"] || cfg.values["advisor_redemptions"] != c.want {
					t.Fatalf("advisor_redemptions = %q with file %q, want set %v = %q", cfg.values["advisor_redemptions"], c.raw, true, c.want)
				}
				return
			}
			if err == nil || cfg != nil {
				t.Fatalf("advisor_redemptions = %v must not parse, got (%v, %v)", c.raw, cfg, err)
			}
		})
	}
}

// TestRepoConfigAdvisorPrecedence mirrors the worker knobs: the file
// lowercases the advisor switch, the env beats the file, an env var
// that merely holds whitespace counts as unset (file wins) and the
// model rides raw like `model` does.
func TestRepoConfigAdvisorPrecedence(t *testing.T) {
	t.Run("file only, lowercased like the provider switch", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		mustStoreKey(t, "openai", "sk-oai-file-precedence")
		path := filepath.Join(dir, configTestToml)
		if err := os.WriteFile(path, []byte(
			"advisor = \"  OpenAI  \"\nadvisor_model = \" oai/gpt-5 \"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		e := &Env{RepoDir: dir}
		e.LoadRepoConfig()
		if e.ConfigErr != nil {
			t.Fatalf("a whitespace-dressed but valid advisor must parse clean: %v", e.ConfigErr)
		}
		if e.Advisor != "openai" {
			t.Errorf("the file lowercases the advisor switch, got %q", e.Advisor)
		}
		// Stored raw like `model` — consumption points trim, so the
		// dress must survive into the field untouched.
		if e.AdvisorModel != " oai/gpt-5 " {
			t.Errorf("the file layer keeps advisor_model raw, got %q", e.AdvisorModel)
		}
		if e.ConfigSources["advisor"] != "file" || e.ConfigSources["advisor_model"] != "file" {
			t.Errorf("sources = (%q, %q), want both \"file\"", e.ConfigSources["advisor"], e.ConfigSources["advisor_model"])
		}
	})

	t.Run("env beats file", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		mustStoreKey(t, "anthropic", "sk-ant-env-precedence")
		path := filepath.Join(dir, configTestToml)
		if err := os.WriteFile(path, []byte(
			"advisor = \"openai\"\nadvisor_model = \"oai/file\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QUEUE_ADVISOR", "Anthropic")
		e := &Env{RepoDir: dir, Advisor: "Anthropic"}
		e.LoadRepoConfig()
		if e.Advisor != "Anthropic" {
			t.Errorf("env must win raw like the other knobs, got %q", e.Advisor)
		}
		if e.AdvisorModel != "oai/file" {
			t.Errorf("the unoverridden model must keep the file value, got %q", e.AdvisorModel)
		}
		if e.ConfigSources["advisor"] != "env" || e.ConfigSources["advisor_model"] != "file" {
			t.Errorf("sources = (%q, %q), want (env, file)", e.ConfigSources["advisor"], e.ConfigSources["advisor_model"])
		}
	})

	t.Run("whitespace env var counts as unset and the file fills in", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		mustStoreKey(t, "ollama", "sk-ollama-whitespace-fallback")
		path := filepath.Join(dir, configTestToml)
		if err := os.WriteFile(path, []byte("advisor = \"ollama\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("QUEUE_ADVISOR", "   ")
		e := &Env{RepoDir: dir, Advisor: "   "}
		e.LoadRepoConfig()
		if e.Advisor != "ollama" {
			t.Errorf("a whitespace env var must not shadow the file, got %q", e.Advisor)
		}
		if e.ConfigSources["advisor"] != "file" {
			t.Errorf("source = %q, want \"file\"", e.ConfigSources["advisor"])
		}
	})
}

// TestAdvisorCredentialGateMirrorsWorkerGate pins the one gate the
// slice owns: a configured advisor must resolve a credential exactly
// like the worker's switch does — env var over key store, ollama
// keyless on a local model, everything else failing ConfigErr with an
// "advisor: "-prefixed, value-free message.
func TestAdvisorCredentialGateMirrorsWorkerGate(t *testing.T) {
	t.Run("missing key names advisor and the remedy, never the value", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		t.Setenv("QUEUE_ADVISOR", "anthropic")
		e := &Env{RepoDir: dir, Advisor: "anthropic"}
		e.LoadRepoConfig()
		if e.ConfigErr == nil {
			t.Fatal("an advisor without any key must set ConfigErr, got nil")
		}
		want := "advisor: no anthropic key found — set ANTHROPIC_API_KEY or store one in the key store at "
		if !strings.Contains(e.ConfigErr.Error(), want) {
			t.Errorf("the gate must prefix and instruct, got %q", e.ConfigErr.Error())
		}
	})

	t.Run("stored key passes", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		mustStoreKey(t, "openai", "sk-oai-stored-gate")
		t.Setenv("QUEUE_ADVISOR", "openai")
		t.Setenv("QUEUE_ADVISOR_MODEL", "oai/gpt-5")
		e := &Env{RepoDir: dir, Advisor: "openai", AdvisorModel: "oai/gpt-5"}
		e.LoadRepoConfig()
		if e.ConfigErr != nil {
			t.Fatalf("a stored advisor key must pass the gate: %v", e.ConfigErr)
		}
	})

	t.Run("inner-whitespace env key fails and stays unechoed", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		// Trim first, then validate: a dressed-but-clean key is
		// formatting noise the env layer strips, but a key with
		// inner whitespace is a mis-paste and must fail.
		t.Setenv("OPENAI_API_KEY", "sk-leaky  KEYVALUE")
		t.Setenv("QUEUE_ADVISOR", "openai")
		e := &Env{RepoDir: dir, Advisor: "openai"}
		e.LoadRepoConfig()
		if e.ConfigErr == nil {
			t.Fatal("an inner-whitespace env key must fail the gate, got nil")
		}
		errText := e.ConfigErr.Error()
		for _, want := range []string{"advisor: OPENAI_API_KEY is set but not a usable openai key", "carries whitespace"} {
			if !strings.Contains(errText, want) {
				t.Errorf("the gate error must contain %q, got %q", want, errText)
			}
		}
		if strings.Contains(errText, "sk-leaky") {
			t.Errorf("the gate error must never echo the key value, got %q", errText)
		}
	})

	t.Run("ollama local advisor is keyless", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		t.Setenv("QUEUE_ADVISOR", "ollama")
		t.Setenv("QUEUE_ADVISOR_MODEL", "ollama/glm-5.3-flash:local")
		e := &Env{RepoDir: dir, Advisor: "ollama", AdvisorModel: "ollama/glm-5.3-flash:local"}
		e.LoadRepoConfig()
		if e.ConfigErr != nil {
			t.Fatalf("a local-model ollama advisor needs no key: %v", e.ConfigErr)
		}
	})

	t.Run("ollama :cloud advisor still demands a key", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		t.Setenv("QUEUE_ADVISOR", "ollama")
		t.Setenv("QUEUE_ADVISOR_MODEL", "ollama/glm-5.3-flash:cloud")
		e := &Env{RepoDir: dir, Advisor: "ollama", AdvisorModel: "ollama/glm-5.3-flash:cloud"}
		e.LoadRepoConfig()
		if e.ConfigErr == nil || !strings.Contains(e.ConfigErr.Error(), "advisor: no ollama key found") {
			t.Fatalf("a :cloud ollama advisor must fail the gate, got %v", e.ConfigErr)
		}
	})

	t.Run("unknown advisor names the menu, not the value", func(t *testing.T) {
		pinKeyEnv(t)
		dir := pinKnobEnv(t)
		t.Setenv("QUEUE_ADVISOR", "gemini")
		e := &Env{RepoDir: dir, Advisor: "gemini"}
		e.LoadRepoConfig()
		if e.ConfigErr == nil {
			t.Fatal("an unknown advisor must set ConfigErr, got nil")
		}
		errText := e.ConfigErr.Error()
		if !strings.Contains(errText, "advisor: unknown provider — provider takes anthropic, ollama, openai") {
			t.Errorf("the gate must name the provider menu under the advisor prefix, got %q", errText)
		}
		if strings.Contains(errText, "gemini") {
			t.Errorf("the gate error must never echo the advisor value, got %q", errText)
		}
	})
}
