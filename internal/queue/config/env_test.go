package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/mlhamel/factory/internal/testgh"
)

// stubTokenBody writes a gh-app-token helper stub in dir and returns
// its path — the resolver probe needs a helper at ~/.local/bin
// (#1183: helper went with the queue fixtures; this clone covers the
// moved env tests).
func stubTokenBody(t *testing.T, dir, body string) string {
	t.Helper()
	tokenPath := filepath.Join(dir, "gh-app-token")
	testgh.StubBin(t, dir, "gh-app-token", body)
	return tokenPath
}

func TestFromEnvReviewDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("GITHUB_APP_CONF", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	t.Setenv("QUEUE_LIMITER_STATE_FILE", "")

	e := FromEnv()
	if e.BotUser != "mlhamel-factory-agent[bot]" {
		t.Errorf("BotUser = %q, want default mlhamel-factory-agent[bot]", e.BotUser)
	}
	wantRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if e.Root != wantRoot {
		t.Errorf("Root = %q, want %q", e.Root, wantRoot)
	}
	if e.Slug != "mlhamel--factory" {
		t.Errorf("Slug = %q, want mlhamel--factory", e.Slug)
	}
	if e.LogDir != filepath.Join(wantRoot, "logs") {
		t.Errorf("LogDir = %q, want <root>/logs", e.LogDir)
	}
	if e.ReviewStateFile != filepath.Join(wantRoot, "review-state.json") {
		t.Errorf("ReviewStateFile = %q, want <root>/review-state.json", e.ReviewStateFile)
	}
	if e.LimiterStateFile != filepath.Join(filepath.Dir(wantRoot), "limiter-state.json") {
		t.Errorf("LimiterStateFile = %q, want the installation-scoped default beside every root (#1264)", e.LimiterStateFile)
	}
	if e.WorktreeDir != filepath.Join(wantRoot, "worktrees") {
		t.Errorf("WorktreeDir = %q, want <root>/worktrees", e.WorktreeDir)
	}
	if e.LockFile != filepath.Join(wantRoot, "queue.lock") {
		t.Errorf("LockFile = %q, want <root>/queue.lock", e.LockFile)
	}
	if e.Labels != DefaultLabels {
		t.Errorf("Labels = %+v, want %+v", e.Labels, DefaultLabels)
	}
}

func TestFromEnvReviewOverrides(t *testing.T) {
	home := t.TempDir()
	logDir := filepath.Join(home, "logs")
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", logDir)
	t.Setenv("QUEUE_BOT_USER", "other-agent[bot]")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")

	e := FromEnv()
	if e.BotUser != "other-agent[bot]" {
		t.Errorf("BotUser = %q, want other-agent[bot]", e.BotUser)
	}
	wantRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if e.LogDir != logDir {
		t.Errorf("LogDir = %q, want explicit override %q", e.LogDir, logDir)
	}
	if e.ReviewStateFile != filepath.Join(wantRoot, "review-state.json") {
		t.Errorf("ReviewStateFile = %q, want <root>/review-state.json (the explicit override keeps that name in TestFromEnvReviewStateFileExplicit)", e.ReviewStateFile)
	}
}

// TestFromEnvBotUserConfFallback pins the bot-user ladder NewEnv
// walks: the environment first, then a generic install's conf line —
// the QUEUE_BOT_USER a setup pass recorded next to the App id when the
// conversion carried the slug — then the factory default, with no
// env write involved.
func TestFromEnvBotUserConfFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "octo-org/repo")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("GITHUB_APP_CONF", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	confPath := filepath.Join(home, ".config", "openhands", "github-app.conf")
	if err := os.MkdirAll(filepath.Dir(confPath), 0o700); err != nil {
		t.Fatal(err)
	}
	writeConf := func(body string) {
		t.Helper()
		if err := os.WriteFile(confPath, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	e := FromEnv()
	if e.BotUser != DefaultBotUser {
		t.Errorf("no conf, no env: BotUser = %q, want the default %q", e.BotUser, DefaultBotUser)
	}

	writeConf("GITHUB_APP_ID=123456\nQUEUE_BOT_USER=acme-widgets-factory[bot]\n")
	e = FromEnv()
	if e.BotUser != "acme-widgets-factory[bot]" {
		t.Errorf("conf line: BotUser = %q, want acme-widgets-factory[bot]", e.BotUser)
	}

	t.Setenv("QUEUE_BOT_USER", "env-agent[bot]")
	e = FromEnv()
	if e.BotUser != "env-agent[bot]" {
		t.Errorf("env beat conf: BotUser = %q, want env-agent[bot]", e.BotUser)
	}
	t.Setenv("QUEUE_BOT_USER", "")

	writeConf("GITHUB_APP_ID=123456\n")
	e = FromEnv()
	if e.BotUser != DefaultBotUser {
		t.Errorf("conf without a bot line: BotUser = %q, want the default %q", e.BotUser, DefaultBotUser)
	}
}

// QUEUE_PROVIDER beats the same knob scaffolded in factory.toml: the
// env var wins in loadRepoConfig, so a file cannot override what the
// drainer was explicitly launched with.
func TestFromEnvProviderOverridesFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", home)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	if err := os.WriteFile(filepath.Join(home, "factory.toml"), []byte("provider = \"anthropic\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUEUE_PROVIDER", "openai")
	e := FromEnv()
	if e.ConfigErr != nil {
		t.Fatalf("loadRepoConfig: %v", e.ConfigErr)
	}
	if e.Provider != "openai" {
		t.Errorf("Provider = %q, want openai — QUEUE_PROVIDER must beat the file", e.Provider)
	}
}

// QUEUE_ADVISOR/#1239 follows the worker switch through FromEnv: the
// env var normalizes (trimmed, lowercased — Anthropic and anthropic
// are one value, the model keeps its case but loses its dress), an
// env-set advisor beats the file's advisor pair, and the gate accepts
// a stored key so a fully configured advisor passes dispatch clean.
func TestFromEnvAdvisorSwitchAndModel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", home)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	t.Setenv("QUEUE_PROVIDER", "")
	if err := os.WriteFile(filepath.Join(home, "factory.toml"), []byte(
		"advisor = \"ollama\"\nadvisor_model = \"ollama/file-model\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustStoreKey(t, "openai", "sk-oai-envadvisor")
	t.Setenv("QUEUE_ADVISOR", "  OpenAI  ")
	t.Setenv("QUEUE_ADVISOR_MODEL", " oai/gpt-5 ")
	e := FromEnv()
	if e.ConfigErr != nil {
		t.Fatalf("loadRepoConfig: %v", e.ConfigErr)
	}
	if e.Advisor != "openai" {
		t.Errorf("Advisor = %q, want openai — QUEUE_ADVISOR must normalize like QUEUE_PROVIDER", e.Advisor)
	}
	if e.AdvisorModel != "oai/gpt-5" {
		t.Errorf("AdvisorModel = %q, want oai/gpt-5 — QUEUE_ADVISOR_MODEL must trim its dress", e.AdvisorModel)
	}
	if e.ConfigSources["advisor"] != "env" {
		t.Errorf("sources[advisor] = %q, want env — QUEUE_ADVISOR must beat the file", e.ConfigSources["advisor"])
	}
}

func TestFromEnvReviewStateFileExplicit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "~/qstate.json")

	e := FromEnv()
	if e.ReviewStateFile != filepath.Join(home, "qstate.json") {
		t.Errorf("ReviewStateFile = %q, want ~ expanded to %q", e.ReviewStateFile, filepath.Join(home, "qstate.json"))
	}
}

func TestFromEnvLimiterStateFileExplicit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_LIMITER_STATE_FILE", "~/limiter.json")

	e := FromEnv()
	if e.LimiterStateFile != filepath.Join(home, "limiter.json") {
		t.Errorf("LimiterStateFile = %q, want ~ expanded to %q", e.LimiterStateFile, filepath.Join(home, "limiter.json"))
	}
}

func TestFromEnvReviewStateFileNoHome(t *testing.T) {
	home, had := os.LookupEnv("HOME")
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")
	if had {
		os.Unsetenv("HOME")
		// t.Setenv would UNSET HOME on cleanup: it snapshots at call
		// time, HOME is already gone here, so the restore must be
		// explicit or every later test runs without HOME (#883).
		t.Cleanup(func() { os.Setenv("HOME", home) })
	}
	e := FromEnv()
	want := filepath.Join(".local", "share", "factory", "queue", "mlhamel--factory", "review-state.json")
	if e.ReviewStateFile != want {
		t.Errorf("ReviewStateFile = %q, want %q", e.ReviewStateFile, want)
	}
}

func TestFromEnvPathPrefixMirrorsShell(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, ".opencode", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("PATH", "usr/bin")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")

	FromEnv()
	localBin := filepath.Join(home, ".local", "bin")
	opencodeBin := filepath.Join(home, ".opencode", "bin")
	want := opencodeBin + ":" + localBin + ":usr/bin"
	if os.Getenv("PATH") != want {
		t.Errorf("PATH = %q, want %q (.local/bin then .opencode/bin prepended)", os.Getenv("PATH"), want)
	}
}

func TestFromEnvPathAbsentDirsLeavePath(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", "usr/bin")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")

	FromEnv()
	if os.Getenv("PATH") != "usr/bin" {
		t.Errorf("PATH = %q, want untouched usr/bin when the bin dirs are absent", os.Getenv("PATH"))
	}
}

func TestFromEnvLabelsAllOrNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_REVIEW_STATE_FILE", "")

	for _, k := range []string{
		"QUEUE_LABEL_READY",
		"QUEUE_LABEL_WORKING",
		"QUEUE_LABEL_DONE",
		"QUEUE_LABEL_NEEDS_HUMAN",
		"QUEUE_LABEL_TRIAGE",
	} {
		t.Setenv(k, "")
	}

	e := FromEnv()
	if e.Labels != DefaultLabels {
		t.Errorf("Labels = %+v, want %+v with no label env set", e.Labels, DefaultLabels)
	}

	custom := Labels{Ready: "r", Working: "w", Done: "d", NeedsHuman: "h", Triage: "t", Blocked: "b"}
	for name, want := range map[string]string{
		"QUEUE_LABEL_READY":       custom.Ready,
		"QUEUE_LABEL_WORKING":     custom.Working,
		"QUEUE_LABEL_DONE":        custom.Done,
		"QUEUE_LABEL_NEEDS_HUMAN": custom.NeedsHuman,
		"QUEUE_LABEL_TRIAGE":      custom.Triage,
		"QUEUE_LABEL_BLOCKED":     custom.Blocked,
	} {
		t.Setenv(name, want)
	}
	e = FromEnv()
	if e.Labels != custom {
		t.Errorf("Labels = %+v, want %+v with the full label set", e.Labels, custom)
	}

	t.Setenv("QUEUE_LABEL_TRIAGE", "")
	e = FromEnv()
	wantNoTriage := custom
	wantNoTriage.Triage = "needs-triage"
	if e.Labels != wantNoTriage {
		t.Errorf("Labels = %+v, want %+v: an empty QUEUE_LABEL_TRIAGE must default to needs-triage", e.Labels, wantNoTriage)
	}

	for _, k := range []string{"QUEUE_LABEL_WORKING", "QUEUE_LABEL_DONE", "QUEUE_LABEL_NEEDS_HUMAN"} {
		t.Setenv(k, "")
	}
	e = FromEnv()
	if e.Labels != DefaultLabels {
		t.Errorf("Labels = %+v, want %+v: a partial quartet must fall back to the defaults wholesale", e.Labels, DefaultLabels)
	}
}

func TestStateSlug(t *testing.T) {
	for repo, want := range map[string]string{
		"mlhamel/factory": "mlhamel--factory",
		"a/b c/d":         "a--b-c--d",
		"":                "default",
	} {
		if got := StateSlug(repo); got != want {
			t.Errorf("StateSlug(%q) = %q, want %q", repo, got, want)
		}
	}
}

func TestMigrateLegacyMovesLogsAndState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// The old single-repo base (issue #135) is named by the migration
	// under test — MigrateLegacy derives it from HOME.
	legacy := filepath.Join(home, ".local", "share", "factory", "queue-drain")
	state := filepath.Join(legacy, "mlhamel--factory")
	logDir := filepath.Join(state, "logs")
	for _, dir := range []string{legacy, logDir, filepath.Join(legacy, "worktrees")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writef := func(path string) {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writef(filepath.Join(legacy, "review-state.json"))
	writef(filepath.Join(legacy, "issue-41-20261201-101500.log"))
	writef(filepath.Join(legacy, "issue-42-20261202-093000.log"))
	writef(filepath.Join(legacy, "issue-42-20261202-093000-reviewed-review.log"))
	writef(filepath.Join(legacy, "unrelated.txt"))
	writef(filepath.Join(legacy, "queue.lock"))
	writef(filepath.Join(legacy, "worktrees", "issue-43-20261201-154400.log"))

	e := &Env{
		Root:            state,
		LogDir:          logDir,
		ReviewStateFile: filepath.Join(state, "review-state.json"),
		Progress:        &strings.Builder{},
	}
	MigrateLegacy(e)

	for _, want := range []string{
		filepath.Join(state, "review-state.json"),
		filepath.Join(logDir, "issue-41-20261201-101500.log"),
		filepath.Join(logDir, "issue-42-20261202-093000.log"),
		filepath.Join(logDir, "issue-42-20261202-093000-reviewed-review.log"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("migration did not produce %s: %v", want, err)
		}
	}
	for _, keep := range []string{
		filepath.Join(legacy, "unrelated.txt"),
		filepath.Join(legacy, "queue.lock"),
		filepath.Join(legacy, "worktrees", "issue-43-20261201-154400.log"),
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("migration moved or removed %s, must not: %v", keep, err)
		}
	}
}

func TestMigrateLegacySkipsOnOverrideAndSameRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// The old single-repo base (issue #135), as MigrateLegacy derives it.
	legacy := filepath.Join(home, ".local", "share", "factory", "queue-drain")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	stateFile := filepath.Join(legacy, "review-state.json")
	if err := os.WriteFile(stateFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	other := filepath.Join(home, "other-state")
	t.Setenv("QUEUE_LOG_DIR", filepath.Join(other, "logs"))
	defer os.Unsetenv("QUEUE_LOG_DIR")
	e := &Env{
		Root:            filepath.Join(legacy, "mlhamel--factory"),
		LogDir:          filepath.Join(other, "logs"),
		ReviewStateFile: filepath.Join(other, "review-state.json"),
		Progress:        &strings.Builder{},
	}
	MigrateLegacy(e)
	if _, err := os.Stat(stateFile); err != nil {
		t.Errorf("an explicit state override must skip migration entirely: %v", err)
	}

	os.Unsetenv("QUEUE_LOG_DIR")
	MigrateLegacy(&Env{
		Root:            legacy,
		LogDir:          legacy,
		ReviewStateFile: stateFile,
		Progress:        &strings.Builder{},
	})
	if _, err := os.Stat(stateFile); err != nil {
		t.Errorf("migrating into itself must not remove %s: %v", stateFile, err)
	}

	MigrateLegacy(&Env{
		LogDir:          legacy,
		ReviewStateFile: stateFile,
		Progress:        &strings.Builder{},
	})
	if _, err := os.Stat(stateFile); err != nil {
		t.Errorf("an empty root must be a no-op: %v", err)
	}
}

func TestMigrateLegacyMovesPerRepoOldLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// Template-era old layout (issue #135): state files in the
	// per-repo directory under the old base, next to locks and
	// worktrees that must be left in place.
	legacyRepo := filepath.Join(home, ".local", "share", "factory", "queue-drain", "mlhamel--factory")
	legacyLogs := filepath.Join(legacyRepo, "logs")
	newRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	for _, dir := range []string{legacyLogs, filepath.Join(legacyRepo, "worktrees"), newRoot} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writef := func(path string) {
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writef(filepath.Join(legacyRepo, "review-state.json"))
	writef(filepath.Join(legacyRepo, "conflicts-state.json"))
	writef(filepath.Join(legacyRepo, "ci-state.json"))
	writef(filepath.Join(legacyLogs, "issue-41-20261201-101500.log"))
	writef(filepath.Join(legacyLogs, "issue-41-20261201-101500-reviewed-review.log"))
	writef(filepath.Join(legacyRepo, "queue.lock"))
	writef(filepath.Join(legacyRepo, "worktrees", "issue-42-20261202-093000.log"))

	e := &Env{
		Slug:               filepath.Base(newRoot),
		Root:               newRoot,
		LogDir:             filepath.Join(newRoot, "logs"),
		ReviewStateFile:    filepath.Join(newRoot, "review-state.json"),
		ConflictsStateFile: filepath.Join(newRoot, "conflicts-state.json"),
		CIStateFile:        filepath.Join(newRoot, "ci-state.json"),
		Progress:           &strings.Builder{},
	}
	MigrateLegacy(e)

	for _, want := range []string{
		filepath.Join(newRoot, "review-state.json"),
		filepath.Join(newRoot, "conflicts-state.json"),
		filepath.Join(newRoot, "ci-state.json"),
		filepath.Join(e.LogDir, "issue-41-20261201-101500.log"),
		filepath.Join(e.LogDir, "issue-41-20261201-101500-reviewed-review.log"),
	} {
		if _, err := os.Stat(want); err != nil {
			t.Errorf("migration did not produce %s: %v", want, err)
		}
	}
	for _, keep := range []string{
		filepath.Join(legacyRepo, "queue.lock"),
		filepath.Join(legacyRepo, "worktrees", "issue-42-20261202-093000.log"),
	} {
		if _, err := os.Stat(keep); err != nil {
			t.Errorf("migration moved or removed %s, must not: %v", keep, err)
		}
	}
}

// pinXdgEmpty unsets the XDG vars the CI runner (and any desktop
// session) exports: the startup-dir pre-create must exercise the home
// fallbacks, not whatever the ambient environment points at.
func pinXdgEmpty(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
}

func TestEnsureOpenCodeDirsCreatesStartupDirs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}
	for _, dir := range []string{
		filepath.Join(home, ".config", "opencode"),
		filepath.Join(home, ".cache", "opencode"),
		filepath.Join(home, ".local", "share", "opencode"),
		filepath.Join(home, ".local", "state", "opencode"),
		filepath.Join(home, ".cache", "opencode", "bin"),
		filepath.Join(home, ".local", "share", "opencode", "log"),
		filepath.Join(home, ".local", "share", "opencode", "repos"),
	} {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			t.Errorf("want dir %s created, stat: %v", dir, err)
		}
	}
}

func TestEnsureOpenCodeDirsHonorsXDG(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, "state"))

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}
	for _, dir := range []string{
		filepath.Join(home, "cfg", "opencode"),
		filepath.Join(home, "cache", "opencode"),
		filepath.Join(home, "data", "opencode"),
		filepath.Join(home, "state", "opencode"),
		filepath.Join(home, "cache", "opencode", "bin"),
		filepath.Join(home, "data", "opencode", "log"),
		filepath.Join(home, "data", "opencode", "repos"),
	} {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			t.Errorf("want dir %s created, stat: %v", dir, err)
		}
	}
	for _, dir := range []string{
		filepath.Join(home, ".config", "opencode"),
		filepath.Join(home, ".cache", "opencode"),
	} {
		if _, err := os.Stat(dir); err == nil {
			t.Errorf("XDG override set but %s was created", dir)
		}
	}
}

func TestEnsureOpenCodeDirsIdempotentAndConcurrent(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	// #939: the stage acts on $XDG_CONFIG_HOME/opencode when the override
	// is set (env.go's xdg closure) — under a hostile ambient override the
	// mkdirs die before the idempotency/concurrency claims below get
	// exercised. Pin the XDG surface like every other home-driven fixture.
	pinXdgEmpty(t)

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("first EnsureOpenCodeDirs: %v", err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- EnsureOpenCodeDirs(nil)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent EnsureOpenCodeDirs: %v", err)
		}
	}
}

func TestEnsureOpenCodeDirsNoHome(t *testing.T) {
	home := os.Getenv("HOME")
	if home != "" {
		os.Unsetenv("HOME")
		// Same snapshot trap: a deferred t.Setenv would unset HOME.
		t.Cleanup(func() { os.Setenv("HOME", home) })
	}

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs with no HOME: %v", err)
	}
}

func TestEnsureOpenCodeDirsRepairsDanglingSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	// The #254 signature: a docker session (issue #240) linked the host
	// startup dir into a slot worktree, and the reave removed the
	// target. The dangling link must be replaced by the real dir.
	if err := os.Symlink(filepath.Join(home, "reaped-worktree", "opencode"), filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	st, err := os.Stat(filepath.Join(config, "opencode"))
	if err != nil || !st.IsDir() {
		t.Fatalf("want the dangling symlink replaced by a real dir: stat %v", err)
	}
	for _, dir := range []string{
		filepath.Join(home, ".cache", "opencode"),
		filepath.Join(home, ".local", "share", "opencode"),
		filepath.Join(home, ".local", "state", "opencode"),
	} {
		if _, err := os.Stat(dir); err != nil {
			t.Errorf("want dir %s created: %v", dir, err)
		}
	}
}

func TestEnsureOpenCodeDirsKeepsValidSymlink(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	real := filepath.Join(home, "real-opencode-config")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	// A symlink resolving OUTSIDE the per-repo state root — a
	// deliberately relocated config — stays valid even when the
	// state root exists (#265).
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.MkdirAll(filepath.Join(stateRoot, "worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureOpenCodeDirs(&Env{Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	link := filepath.Join(config, "opencode")
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("a symlink to a real directory outside the state root must not be replaced: lstat %v", err)
	}
}

// TestEnsureOpenCodeDirsRepairsSymlinkWithLiveTargetInStateRoot pins
// the #265 sibling of the #254 dangling case: a startup-dir symlink
// whose target is ALIVE but sits inside the drainer's own per-repo
// state root (~/.local/share/factory/queue/<slug>, the worktrees
// included — reaped after the session, recreated on the next claim)
// is garbage by construction. The link is removed and the real dir
// rebuilt; the target itself is left intact.
func TestEnsureOpenCodeDirsRepairsSymlinkWithLiveTargetInStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")

	// The observed shape: a re-created slot worktree shipping an
	// in-tree opencode/ directory (#265).
	slot := filepath.Join(stateRoot, "worktrees", "slot-0")
	target := filepath.Join(slot, "opencode")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "marker"), []byte("in-tree\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		target string
	}{
		{"worktree in-tree opencode", target},
		{"slot worktree", slot},
		{"worktrees dir", filepath.Join(stateRoot, "worktrees")},
		{"state root itself", stateRoot},
		{"state root subdir", filepath.Join(stateRoot, "logs")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.MkdirAll(tc.target, 0o755); err != nil {
				t.Fatal(err)
			}
			home := t.TempDir()
			t.Setenv("HOME", home)
			pinXdgEmpty(t)
			config := filepath.Join(home, ".config")
			if err := os.MkdirAll(config, 0o755); err != nil {
				t.Fatal(err)
			}
			link := filepath.Join(config, "opencode")
			if err := os.Symlink(tc.target, link); err != nil {
				t.Fatal(err)
			}

			if err := EnsureOpenCodeDirs(&Env{Root: stateRoot}); err != nil {
				t.Fatalf("EnsureOpenCodeDirs: %v", err)
			}

			info, err := os.Lstat(link)
			if err != nil {
				t.Fatalf("lstat %s: %v", link, err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				t.Fatalf("symlink into the state root must be removed, still a symlink -> %s", tc.target)
			}
			if !info.IsDir() {
				t.Fatalf("%s must be rebuilt as a real directory", link)
			}
			// The target itself is drainer-managed; only the link goes.
			if st, err := os.Stat(tc.target); err != nil || !st.IsDir() {
				t.Fatalf("target %s must be left intact: %v", tc.target, err)
			}
		})
	}

	// The in-tree marker inside the re-created worktree is untouched.
	if b, err := os.ReadFile(filepath.Join(target, "marker")); err != nil || string(b) != "in-tree\n" {
		t.Fatalf("in-tree marker inside the worktree must survive: %q %v", b, err)
	}
}

// TestEnsureOpenCodeDirsKeepsSymlinkToSiblingOfStateRoot pins that
// only targets UNDER the per-repo state root count: a sibling sharing
// the root's name prefix, or any directory outside it, stays valid.
func TestEnsureOpenCodeDirsKeepsSymlinkToSiblingOfStateRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	base := filepath.Join(home, ".local", "share", "factory", "queue")
	stateRoot := filepath.Join(base, "mlhamel--factory")
	// Shares the string prefix but is NOT under the root.
	sibling := filepath.Join(base, "mlhamel--factory-evil")
	if err := os.MkdirAll(filepath.Join(stateRoot, "worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(config, "opencode")
	if err := os.Symlink(sibling, link); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink to a sibling outside the state root must stay: %v", err)
	}
}

func TestEnsureOpenCodeDirsDiesOnNonDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(config, "opencode")
	if err := os.WriteFile(plain, []byte("not a dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := EnsureOpenCodeDirs(nil)
	if err == nil {
		t.Fatal("a file in the startup-dir slot must die")
	}
	want := plain + " is a file, not a directory — move it aside and re-run"
	if err.Error() != want {
		t.Errorf("error = %q, want the actionable message %q", err, want)
	}
}

func TestWithTargetRepoFlagOverridesAndDerives(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")

	e := WithTarget("a/b", "")
	wantRoot := filepath.Join(home, ".local", "share", "factory", "queue", "a--b")
	if e.Repo != "a/b" {
		t.Errorf("Repo = %q, want a/b", e.Repo)
	}
	if e.Slug != "a--b" {
		t.Errorf("Slug = %q, want a--b", e.Slug)
	}
	if e.Root != wantRoot {
		t.Errorf("Root = %q, want %q", e.Root, wantRoot)
	}
	if e.RepoDir != "." {
		t.Errorf("RepoDir = %q, want the cwd default .", e.RepoDir)
	}
	if e.LogDir != filepath.Join(wantRoot, "logs") {
		t.Errorf("LogDir = %q, want <root>/logs re-derived", e.LogDir)
	}
	if e.LockFile != filepath.Join(wantRoot, "queue.lock") {
		t.Errorf("LockFile = %q, want <root>/queue.lock re-derived", e.LockFile)
	}
	if e.WorktreeDir != filepath.Join(wantRoot, "worktrees") {
		t.Errorf("WorktreeDir = %q, want <root>/worktrees re-derived", e.WorktreeDir)
	}
}

func TestWithTargetDirFlagOverridesAndFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_REPO", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")

	dir := t.TempDir()
	e := WithTarget("", dir)
	if e.RepoDir != dir {
		t.Errorf("RepoDir = %q, want the --dir value %q", e.RepoDir, dir)
	}
	if e.Slug != "default" {
		t.Errorf("Slug = %q, want default (a checkout with no origin)", e.Slug)
	}
	if e.Root != filepath.Join(home, ".local", "share", "factory", "queue", "default") {
		t.Errorf("Root = %q, want the per-checkout re-derivation of the default slug", e.Root)
	}

	t.Setenv("QUEUE_REPO", "a/b")
	e = WithTarget("", dir)
	if e.RepoDir != dir || e.Slug != "a--b" {
		t.Errorf("Env target = (%q, %q), want dir from the flag and the repo from QUEUE_REPO", dir, "a--b")
	}
}

func TestWithTargetDirExpandsHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_LOG_DIR", "")
	t.Setenv("QUEUE_BOT_USER", "")

	e := WithTarget("", "~")
	if e.RepoDir != home {
		t.Errorf("RepoDir = %q, want ~ expanded to %q", e.RepoDir, home)
	}
}

func TestWithTargetKeepsEnvLogOverride(t *testing.T) {
	home := t.TempDir()
	logDir := filepath.Join(home, "custom-logs")
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_LOG_DIR", logDir)
	t.Setenv("QUEUE_BOT_USER", "")

	e := WithTarget("a/b", "")
	if e.LogDir != logDir {
		t.Errorf("LogDir = %q, want the QUEUE_LOG_DIR override to survive --repo", e.LogDir)
	}
}

func TestContextLineNamesRepoAndDir(t *testing.T) {
	e := &Env{Repo: "a/b", RepoDir: "/tmp/checkout"}
	want := "queue: repo a/b · dir /tmp/checkout"
	if got := e.ContextLine(); got != want {
		t.Errorf("ContextLine = %q, want %q", got, want)
	}
}

func TestContextLineUnresolvedEmptyDir(t *testing.T) {
	want := "queue: repo (unresolved) · dir ."
	if got := (&Env{}).ContextLine(); got != want {
		t.Errorf("ContextLine = %q, want %q", got, want)
	}
}

func TestContextLineUnresolvedNonRepoDir(t *testing.T) {
	dir := t.TempDir()
	want := "queue: repo (unresolved) · dir " + dir
	if got := (&Env{RepoDir: dir}).ContextLine(); got != want {
		t.Errorf("ContextLine = %q, want %q", got, want)
	}
}

func TestContextLineDiscoversOrigin(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		{"init", dir},
		{"-C", dir, "remote", "add", "origin", "https://github.com/owner/repo.git"},
	} {
		if out, err := RunOut("git", args...); err != nil {
			t.Fatalf("git %v: %v (%s)", args, err, out)
		}
	}
	want := "queue: repo owner/repo · dir " + dir
	e := &Env{RepoDir: dir}
	if got := e.ContextLine(); got != want {
		t.Errorf("ContextLine = %q, want %q", got, want)
	}
}

func TestContextLineAbsolutizesRelativeDir(t *testing.T) {
	e := &Env{RepoDir: "relative-checkout"}
	wantRel, err := filepath.Abs("relative-checkout")
	if err != nil {
		t.Fatal(err)
	}
	want := "queue: repo (unresolved) · dir " + wantRel
	if got := e.ContextLine(); got != want {
		t.Errorf("ContextLine = %q, want %q", got, want)
	}
}

func TestEnsureOpenCodeDirsReplacesNestedDanglingSymlinks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	if err := os.MkdirAll(filepath.Join(home, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone"), filepath.Join(home, ".cache", "opencode")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone-too"), filepath.Join(home, ".local")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}
	for _, dir := range []string{
		filepath.Join(home, ".cache", "opencode"),
		filepath.Join(home, ".local", "share", "opencode"),
		filepath.Join(home, ".local", "state", "opencode"),
	} {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			t.Errorf("want real dir %s after clearing nested dangling symlinks, stat: %v", dir, err)
		}
	}
}

func TestEnsureOpenCodeDirsAncestorFileNamesBase(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)

	base := filepath.Join(home, ".config")
	if err := os.WriteFile(base, []byte("a file, not a dir\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := EnsureOpenCodeDirs(nil)
	if err == nil {
		t.Fatal("want an error when an ancestor is a real file")
	}
	if !strings.Contains(err.Error(), base+" is a file, not a directory — move it aside and re-run") {
		t.Errorf("want the error to name the blocking ancestor %s, not the opencode leaf, got: %v", base, err)
	}
}

// #281: a reaped worktree leaves ~/.config/opencode dangling into the
// drainer state root, and the plain-dir repair the dangle used to get
// silently dropped the global config. When the checkout ships an
// opencode/ config of its own, the strip restores the install symlink
// to that config instead.
func TestEnsureOpenCodeDirsRestoresConfigSymlinkFromRepo(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	repoDir := filepath.Join(home, "factory")
	repoConfig := filepath.Join(repoDir, "opencode")
	if err := os.MkdirAll(repoConfig, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoConfig, "opencode.json"), []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	// The #240 alias after a reap: dangling into the dead slot.
	if err := os.Symlink(filepath.Join(stateRoot, "worktrees", "slot-0", "opencode"), filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{RepoDir: repoDir, Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	link := filepath.Join(config, "opencode")
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("want the install symlink re-created, got: lstat %v", err)
	}
	if target, rerr := os.Readlink(link); rerr != nil || target != repoConfig {
		t.Errorf("symlink target = %q (readlink err %v), want %q", target, rerr, repoConfig)
	}
	if _, err := os.Stat(filepath.Join(link, "opencode.json")); err != nil {
		t.Errorf("the checkout's config must be reachable through the restored link: %v", err)
	}
	for _, dir := range []string{
		filepath.Join(home, ".cache", "opencode"),
		filepath.Join(home, ".local", "share", "opencode"),
		filepath.Join(home, ".local", "state", "opencode"),
	} {
		st, err := os.Stat(dir)
		if err != nil || !st.IsDir() {
			t.Errorf("want dir %s created: %v", dir, err)
		}
	}
}

// The raw readlink target of an alias can be relative; classification
// must resolve it against the link's own directory before the
// under-test, or the restore misses the state-root match.
func TestEnsureOpenCodeDirsDanglingRelativeStateRootTargetRestores(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	repoDir := filepath.Join(home, "factory")
	repoConfig := filepath.Join(repoDir, "opencode")
	if err := os.MkdirAll(repoConfig, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../.local/share/factory/queue/mlhamel--factory/worktrees/slot-0/opencode", filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{RepoDir: repoDir, Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	link := filepath.Join(config, "opencode")
	if target, rerr := os.Readlink(link); rerr != nil || target != repoConfig {
		t.Errorf("symlink target = %q (readlink err %v), want %q", target, rerr, repoConfig)
	}
}

// The #281 case with the alias still alive: the worktree target exists
// now but is reaped after the session, so the live-strip path must
// also re-point the config at the checkout's own copy.
func TestEnsureOpenCodeDirsRestoresConfigSymlinkFromLiveStateRootTarget(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	repoDir := filepath.Join(home, "factory")
	repoConfig := filepath.Join(repoDir, "opencode")
	if err := os.MkdirAll(repoConfig, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	slot := filepath.Join(stateRoot, "worktrees", "slot-0", "opencode")
	if err := os.MkdirAll(slot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(slot, filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{RepoDir: repoDir, Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	link := filepath.Join(config, "opencode")
	if target, rerr := os.Readlink(link); rerr != nil || target != repoConfig {
		t.Errorf("symlink target = %q (readlink err %v), want %q", target, rerr, repoConfig)
	}
	if _, err := os.Stat(slot); err != nil {
		t.Errorf("the live worktree target must stay intact: %v", err)
	}
}

// No checkout config to restore — repo opencode/ absent — so the
// strip must fall back to the plain-dir repair the dangle always got.
func TestEnsureOpenCodeDirsConfigStripWithoutRepoConfigFallsBackToPlainDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	repoDir := filepath.Join(home, "factory")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(stateRoot, "worktrees", "slot-0", "opencode"), filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{RepoDir: repoDir, Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	info, err := os.Lstat(filepath.Join(config, "opencode"))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("want a plain real dir after the repair, got: lstat %v (mode %v)", err, info)
	}
}

// A nil Env knows no state root and no repo config: the #247 repair
// stays a plain dir even when the dangle's target names a state root.
func TestEnsureOpenCodeDirsNilEnvKeepsPlainDirRepair(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	config := filepath.Join(home, ".config")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.Symlink(filepath.Join(stateRoot, "worktrees", "slot-0", "opencode"), filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(nil); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}

	info, err := os.Lstat(filepath.Join(config, "opencode"))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("want a plain real dir after the repair, got: lstat %v (mode %v)", err, info)
	}
}

// TestClassifyPath pins each class of the one classifier behind all
// startup-dir symlink decisions (#287): live-internal (EvalSymlinks
// trace), dangling-internal (raw readlink trace, absolute and
// relative targets) and dangling-external, plus the plain entries and
// the empty-stateRoot behavior a nil Env sees.
func TestClassifyPath(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "state-root")
	under := filepath.Join(root, "worktrees", "slot-0", "opencode")
	if err := os.MkdirAll(under, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(home, "bare")
	if err := os.WriteFile(bare, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(home, "leaf")
	deadAbs := filepath.Join(home, "dead-abs")
	deadRel := filepath.Join(home, "dead-rel")

	tcs := []struct {
		name   string
		path   string
		target string
		root   string
		want   pathClass
	}{
		{"missing", filepath.Join(home, "absent"), "", root, pathMissing},
		{"plain dir", outside, "", root, pathPlainDir},
		{"plain file", bare, "", root, pathFile},
		{"live link to the state root itself", link, root, root, pathLiveInternal},
		{"live link under the state root", link, under, root, pathLiveInternal},
		{"live link outside the state root", link, outside, root, pathExternal},
		{"live link with an empty root", link, under, "", pathExternal},
		{"dangling link into the state root (abs target)", deadAbs, filepath.Join(root, "worktrees", "gone", "opencode"), root, pathDanglingInternal},
		{"dangling link into the state root (rel target)", deadRel, "state-root/worktrees/gone/opencode", root, pathDanglingInternal},
		{"dangling link outside the state root", deadAbs, filepath.Join(home, "gone-outside"), root, pathDanglingExternal},
		{"dangling link with an empty root", deadAbs, filepath.Join(root, "gone"), "", pathDanglingExternal},
	}
	for _, tc := range tcs {
		t.Run(tc.name, func(t *testing.T) {
			for _, p := range []string{link, deadAbs, deadRel} {
				_ = os.Remove(p)
			}
			if tc.target != "" {
				if err := os.Symlink(tc.target, tc.path); err != nil {
					t.Fatal(err)
				}
			}
			if got := classifyPath(tc.path, tc.root); got != tc.want {
				t.Errorf("classifyPath(%q, %q) = %v, want %v", tc.path, tc.root, got, tc.want)
			}
		})
	}
}

// A dangling leaf whose raw target lies OUTSIDE the state root is
// garbage to reap but is never restore-eligible: #281 re-points the
// config only for state-root-owned links. This pins the classifier
// boundary through the ensureOcDir decision.
func TestEnsureOpenCodeDirsDanglingExternalTargetGetsNoRestore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	repoDir := filepath.Join(home, "factory")
	if err := os.MkdirAll(filepath.Join(repoDir, "opencode"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(home, ".config")
	stateRoot := filepath.Join(home, ".local", "share", "factory", "queue", "mlhamel--factory")
	if err := os.MkdirAll(config, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "gone-elsewhere"), filepath.Join(config, "opencode")); err != nil {
		t.Fatal(err)
	}

	if err := EnsureOpenCodeDirs(&Env{RepoDir: repoDir, Root: stateRoot}); err != nil {
		t.Fatalf("EnsureOpenCodeDirs: %v", err)
	}
	info, err := os.Lstat(filepath.Join(config, "opencode"))
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Errorf("a dangling external leaf must become a plain real dir, never a restore link: lstat %v (mode %v)", err, info)
	}
}

func TestVerboseTargetsLine(t *testing.T) {
	e := &Env{
		Root:        "/srv/factory/mlhamel--factory",
		LogDir:      "/srv/factory/mlhamel--factory/logs",
		WorktreeDir: "/srv/factory/mlhamel--factory/worktrees",
		UnitDir:     "/home/u/.config/systemd/user",
		TokenBin:    "/home/u/.opencode/bin/gh-app-token",
	}
	want := "queue: setup detail: root /srv/factory/mlhamel--factory" +
		" · logs /srv/factory/mlhamel--factory/logs" +
		" · worktrees /srv/factory/mlhamel--factory/worktrees" +
		" · units /home/u/.config/systemd/user" +
		" · token helper /home/u/.opencode/bin/gh-app-token\n"
	if got := e.VerboseTargets(); got != want {
		t.Errorf("VerboseTargets = %q, want %q", got, want)
	}
}

// TestShippedOpenCodeConfigExposesTodo pins the shipped
// opencode/opencode.json to the experimental todo flag the queue's
// tracker contract relies on (#337): the drainer prompt tells every
// queue session to manage its plan in the exposed tracker tool, so a
// session whose config has the flag pruned silently loses that
// premise. Flipping the flag off is a deliberate rework of that
// contract, not a config prune.
func TestShippedOpenCodeConfigExposesTodo(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "opencode", "opencode.json"))
	if err != nil {
		t.Fatalf("read shipped opencode/opencode.json: %v", err)
	}
	var cfg struct {
		Experimental struct {
			Todo bool `json:"todo"`
		} `json:"experimental"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse shipped opencode/opencode.json: %v", err)
	}
	if !cfg.Experimental.Todo {
		t.Fatal("shipped opencode/opencode.json no longer sets experimental.todo: the queue prompt requires the tracker tool exposed (#337); restore the flag unless the tracker contract itself is reworked (internal/queue/prompt.go)")
	}
}

// TestResolveTokenBinOverrideWinsVerbatim (#891 acceptance 3):
// QUEUE_GH_APP_TOKEN bypasses the standard probes entirely — an
// absolute path survives untouched and an inline ~ is expanded against
// the caller's home, and both win even when nothing exists at the
// named location (a stale override stays loud in checkGhPrereqs — it
// never silently falls back to the probes or to the in-process mint).
func TestResolveTokenBinOverrideWinsVerbatim(t *testing.T) {
	cases := []struct{ name, override, want string }{
		{"absolute", "/opt/gh-app-token/gh-app-token", "/opt/gh-app-token/gh-app-token"},
		{"tilde", "~/tools/bin/gh-app-token", filepath.Join(Home(), "tools", "bin", "gh-app-token")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveTokenBin(tc.override); got != tc.want {
				t.Fatalf("resolveTokenBin(%q) = %q — want %q (the override wins verbatim, nothing probed)", tc.override, got, tc.want)
			}
		})
	}
}

// TestResolveTokenBinProbesTheStandardLocations (#891 acceptance 1):
// without an override the resolver honours the standard install
// locations — the first executable helper wins, ordered most specific
// first — with no repo checkout path anywhere in the candidate list.
func TestResolveTokenBinProbesTheStandardLocations(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_GH_APP_TOKEN", "")
	// Trim the probes to the home-relative candidate only: the invoking
	// box may ship /usr/local/bin/gh-app-token and the trim keeps the
	// answer deterministic (the package-level probes are the test knob).
	orig := tokenBinProbePaths
	tokenBinProbePaths = []string{"~/.local/bin/gh-app-token"}
	t.Cleanup(func() { tokenBinProbePaths = orig })

	missing := resolveTokenBin("")
	if missing != "" {
		t.Fatalf("resolveTokenBin(\"\") = %q — want \"\" before any helper exists", missing)
	}
	binDir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	want := stubTokenBody(t, binDir, "# resolver stub\nexit 0")
	if got := resolveTokenBin(""); got != want {
		t.Fatalf("resolveTokenBin(\"\") = %q — want the stub at the standard location %q", got, want)
	}
}

// TestFromEnvTokenBinSkipsTheRepoCheckout (#891 acceptance 1):
// FromEnv's TokenBin is the resolver's answer alone. With neither
// override nor helper at the probed locations, TokenBin is the empty
// steering value for the in-process mint — the env-resolution test
// that must find no checkout: the value is "", and the candidate list
// carries no repo-dir path.
func TestFromEnvTokenBinSkipsTheRepoCheckout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", "")
	t.Setenv("QUEUE_GH_APP_TOKEN", "")
	t.Setenv("QUEUE_ROOT", "")
	orig := tokenBinProbePaths
	tokenBinProbePaths = nil
	t.Cleanup(func() { tokenBinProbePaths = orig })

	e := FromEnv()
	if e.TokenBin != "" {
		t.Fatalf("TokenBin = %q — want \"\" (no override, no standard helper: the mint goes in process, never to a checkout)", e.TokenBin)
	}
}
