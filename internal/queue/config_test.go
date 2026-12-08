package queue

import (
	"os"
	"path/filepath"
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
		"QUEUE_CONFLICT_MAX_ATTEMPTS", "QUEUE_TIMEOUT_SECONDS",
	} {
		t.Setenv(k, "")
	}
	return dir
}

func TestParseRepoConfigMissingFile(t *testing.T) {
	cfg, err := parseRepoConfig(filepath.Join(t.TempDir(), configTestToml))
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
		"timeout_seconds = 7200\n"
	path := filepath.Join(t.TempDir(), configTestToml)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := parseRepoConfig(path)
	if err != nil {
		t.Fatalf("valid file must parse, got: %v", err)
	}
	want := map[string]string{
		"max_parallel":          "4",
		"model":                 "provider/model",
		"signals":               "ci,reviews",
		"conflict_max_attempts": "7",
		"timeout_seconds":       "7200",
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
		{"unknown signal", "signals = \"conflicts,deploy\"\n", 1, "unknown signal"},
		{"signals all empty", "signals = \",,\"\n", 1, "no signal survives"},
		{"unterminated basic", "model = \"gpt\n", 1, "unterminated"},
		{"unterminated literal", "signals = 'conflicts\n", 1, "unterminated"},
		{"text after value", "model = \"gpt\" extra\n", 1, "unexpected text after the value"},
		{"escape sequences", "model = \"a\\tb\"\n", 1, "escape sequences"},
		{"no value", "model =\n", 1, "has no value"},
		{"no equals", "garbage\n", 1, "want `key = value`"},
		{"uppercase key", "MAX_PARALLEL = 2\n", 1, "not a bare lowercase key"},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), configTestToml)
			if err := os.WriteFile(path, []byte(c.body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := parseRepoConfig(path)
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
	e := &Env{MaxParallel: "8"}
	cfg := &repoConfig{
		values: map[string]string{
			"max_parallel": "4",
			"model":        "p/m",
		},
		set: map[string]bool{
			"max_parallel": true,
			"model":        true,
		},
	}
	sources := applyRepoConfig(e, cfg)
	if e.MaxParallel != "8" {
		t.Errorf("env must beat the file: MaxParallel = %q, want 8", e.MaxParallel)
	}
	if e.Model != "p/m" {
		t.Errorf("the file fills the env gap: Model = %q, want p/m", e.Model)
	}
	if sources["max_parallel"] != "env" || sources["model"] != "file" {
		t.Errorf("sources: max_parallel %q, model %q — want env, file", sources["max_parallel"], sources["model"])
	}
	for _, key := range []string{"signals", "conflict_max_attempts", "timeout_seconds"} {
		if sources[key] != "default" {
			t.Errorf("sources[%s] = %q, want default", key, sources[key])
		}
	}
}

func TestSeedRepoConfigFreshAndExisting(t *testing.T) {
	dir := t.TempDir()
	line, err := seedRepoConfig(dir)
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
			t.Errorf("scaffold must carry %q commented at its default:\n%s", knob.fileKey, body)
		}
	}
	custom := "# mine\n"
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	line, err = seedRepoConfig(dir)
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
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := pinKnobEnv(t)
			t.Setenv("QUEUE_REPO", "mlhamel/factory")
			t.Setenv("QUEUE_REPO_DIR", dir)
			t.Setenv("QUEUE_LOG_DIR", "")
			t.Setenv("QUEUE_BOT_USER", "")
			t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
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
	e.loadRepoConfig()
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
		"signals":               "conflicts,ci,reviews default",
		"conflict_max_attempts": "3 default",
		"timeout_seconds":       "3600 default",
	} {
		assertConfigRow(t, out, knob+" "+row)
	}
}

func TestQueueConfigWithFileAndEnv(t *testing.T) {
	dir := pinKnobEnv(t)
	if err := os.WriteFile(filepath.Join(dir, configTestToml), []byte(
		"max_parallel = 4\nmodel = \"p/m\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := &Env{RepoDir: dir, Model: "env/model", TimeoutSeconds: "1800"}
	e.loadRepoConfig()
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
		"signals":               "conflicts,ci,reviews default",
		"conflict_max_attempts": "3 default",
		"timeout_seconds":       "1800 env",
	} {
		assertConfigRow(t, out, knob+" "+row)
	}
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
