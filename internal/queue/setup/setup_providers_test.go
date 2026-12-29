// The #858 provider-stage tests: the prompts, the masked key entry,
// the non-interactive pre-seeding and the read-only --check pass. The
// interactive surface hangs on package hooks (setupStdin, setupIsTTY,
// setupPromptOut) swapped per test — no pty needed, because
// term.ReadMasked degrades to a plain line read on a non-terminal
// file, which is exactly what a maskable prompt may never do on a
// real terminal but exactly what a test wants here.
package setup

import (
	"bytes"
	"github.com/mlhamel/factory/internal/queue"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/spinner"
)

// pinSetupHooks swaps the provider stage's interactive surface for a
// controlled one and restores the package defaults at cleanup: f is
// the file the prompts read (nil keeps the original), out captures
// the prompt/banner text (nil keeps stderr) and tty decides whether
// prompts may run at all.
func pinSetupHooks(t *testing.T, f *os.File, out io.Writer, tty bool) {
	t.Helper()
	isTTY, stdin, promptOut := setupIsTTY, setupStdin, setupPromptOut
	if f != nil {
		setupStdin = f
	}
	if out != nil {
		setupPromptOut = out
	}
	setupIsTTY = func() bool { return tty }
	t.Cleanup(func() { setupIsTTY, setupStdin, setupPromptOut = isTTY, stdin, promptOut })
}

// pinSetupIsTTY pins only the terminal probe — the escape hatch for
// fixtures (setupEnv) that just need Setup to stay non-interactive.
func pinSetupIsTTY(t *testing.T, tty bool) {
	t.Helper()
	pinSetupHooks(t, nil, nil, tty)
}

// promptAnswersFile is a replacement stdin preloaded with the answer
// lines, closed at cleanup. Lines end plainly with \n; a masked read
// over this non-terminal file degrades to the same line read.
func promptAnswersFile(t *testing.T, lines string) *os.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prompt-stdin")
	if err := os.WriteFile(path, []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// stageRun drives the provider stage the way Setup does, with a
// spinner that prints nothing under go test's non-terminal stderr.
func stageRun(opts SetupOptions, root string) (string, setupStep, error) {
	sp := spinner.Start("setting up the queue")
	defer sp.Stop()
	return providerSetupStage(opts, root, sp)
}

// writeSetupKnobFile drops a factory.toml at root with the given body.
func writeSetupKnobFile(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, queue.FactoryTomlName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setupKnobFile reads root's factory.toml back (tests assert the
// persisted knobs by content).
func setupKnobFile(t *testing.T, root string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, queue.FactoryTomlName))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// writeStoredKey pre-seeds the home key store with one provider key —
// HOME is the caller's to pin.
func writeStoredKey(t *testing.T, provider, key string) {
	t.Helper()
	dir, err := queue.ProviderKeysDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, provider), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
}

// storedKey reads one provider key back out of the store.
func storedKey(t *testing.T, provider string) string {
	t.Helper()
	path, err := queue.ProviderKeyPath(provider)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// pinProviderEnv pins all providers' env vars empty so the ambient
// environment of whatever box runs the suite cannot leak a key into
// the stage's resolution — each test then sets the one it wants.
func pinProviderEnv(t *testing.T) {
	t.Helper()
	for _, envVar := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "OLLAMA_API_KEY"} {
		t.Setenv(envVar, "")
	}
}

func providerStageSetup(t *testing.T) (root string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	pinProviderEnv(t)
	return t.TempDir()
}

func TestProviderModelDefault(t *testing.T) {
	cases := map[string]string{"anthropic": "claude-sonnet-4-5", "ollama": "ollama/glm-5.3-flash:cloud", "openai": "gpt-5.1"}
	for provider, want := range cases {
		if got := queue.ProviderModelDefault(provider); got != want {
			t.Errorf("queue.ProviderModelDefault(%q) = %q, want %q", provider, got, want)
		}
	}
}

func TestProviderStageCheckReadOnly(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"anthropic\"\nmodel = \"claude-3-haiku\"\n")
	writeStoredKey(t, "anthropic", "sk-ant-store")
	before := setupKnobFile(t, root)

	line, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-3-haiku · key: configured" {
		t.Errorf("check line: %q", line)
	}
	if step.name != "provider" || step.state != setupVerified {
		t.Errorf("check step: %+v", step)
	}
	// A check never writes — the knobs, the store, nothing.
	if after := setupKnobFile(t, root); after != before {
		t.Errorf("--check rewrote factory.toml:\nbefore: %q\nafter:  %q", before, after)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-store" {
		t.Errorf("stored key changed: %q", got)
	}
}

// TestProviderStageCheckOllamaLocalVerified is ollama's check-time
// zero-key row (#859): provider and model resolve, no key resolves
// anywhere, and the row is still verified — the local-server setup
// owes no fix.
func TestProviderStageCheckOllamaLocalVerified(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"ollama\"\nmodel = \"llama3\"\n")

	line, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if line != "provider: ollama · model: llama3 · key: absent" {
		t.Errorf("check line: %q", line)
	}
	if step.state != setupVerified || step.fix != "" {
		t.Errorf("check step: %+v", step)
	}
}

// TestProviderStageCheckOllamaCloudKeyRequired keeps the one ollama
// exception honest: a `:cloud` model needs a key the local setup does
// not, so the --check row turns action-required with the standard fix.
func TestProviderStageCheckOllamaCloudKeyRequired(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"ollama\"\nmodel = \"glm-5.3-flash:cloud\"\n")
	before := setupKnobFile(t, root)

	line, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if line != "provider: ollama · model: glm-5.3-flash:cloud · key: absent" {
		t.Errorf("check line: %q", line)
	}
	if step.state != setupActionRequired || !strings.Contains(step.fix, "export OLLAMA_API_KEY") {
		t.Errorf("check step: %+v", step)
	}
	// A check never writes.
	if after := setupKnobFile(t, root); after != before {
		t.Errorf("--check rewrote factory.toml:\nbefore: %q\nafter:  %q", before, after)
	}
}

// TestProviderStageOllamaLocalNeedsNoKey is the non-interactive
// ollama path (#859): the knobs rewrite lands (knobsChanged true) and
// no key resolves anywhere, yet the stage stays verified and creates
// no store file — ollama's key is optional off `:cloud`.
func TestProviderStageOllamaLocalNeedsNoKey(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"openai\"\nmodel = \"gpt-4o\"\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, nil, promptOut, false)

	line, step, err := stageRun(SetupOptions{Provider: "ollama", Model: "llama3"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if got := promptOut.String(); got != "" {
		t.Errorf("non-interactive run must not prompt: %q", got)
	}
	if step.state != setupVerified || step.fix != "" {
		t.Errorf("step: %+v", step)
	}
	if line != "provider: ollama · model: llama3 · key: absent" {
		t.Errorf("line: %q", line)
	}
	knobs := setupKnobFile(t, root)
	if !strings.Contains(knobs, "provider = \"ollama\"") || !strings.Contains(knobs, "model = \"llama3\"") {
		t.Errorf("knobs missing the ollama pair:\n%s", knobs)
	}
	path, err := queue.ProviderKeyPath("ollama")
	if err != nil {
		t.Fatalf("key path: %v", err)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("local setup must not create a store file, stat: %v", statErr)
	}
}

func TestProviderStageCheckAbsenceNeverPrompts(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"openai\"\n")
	answers := promptAnswersFile(t, "anthropic\nsk-ant-anything\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if step.state != setupActionRequired {
		t.Errorf("check step: %+v", step)
	}
	if line != "provider: openai · model: (default) · key: absent" {
		t.Errorf("check line: %q", line)
	}
	if got := promptOut.String(); got != "" {
		t.Errorf("--check must not prompt, prompt output: %q", got)
	}
	if remaining, err := io.ReadAll(answers); err != nil || len(remaining) != len("anthropic\nsk-ant-anything\n") {
		t.Errorf("stdin was read under --check: leftover %q (%v)", remaining, err)
	}
}

func TestProviderStageCheckNoProviderSkips(t *testing.T) {
	root := providerStageSetup(t)
	line, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if line != "provider: not configured" {
		t.Errorf("line: %q", line)
	}
	if step.name != "provider" || step.state != setupSkipped {
		t.Errorf("step: %+v", step)
	}
	if _, err := os.Stat(filepath.Join(root, queue.FactoryTomlName)); !os.IsNotExist(err) {
		t.Errorf("--check must not scaffold factory.toml: %v", err)
	}
}

// A provider with no key anywhere turns the check row into action
// required — the fix names re-running setup or the env var, never
// anything key-shaped.
func TestProviderStageCheckActionFix(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"anthropic\"\n")
	_, step, err := stageRun(SetupOptions{Check: true}, root)
	if err != nil {
		t.Fatalf("check stage: %v", err)
	}
	if step.state != setupActionRequired {
		t.Fatalf("step: %+v", step)
	}
	if step.fix == "" || strings.Contains(step.fix, "sk-ant") {
		t.Errorf("fix %q", step.fix)
	}
}

func TestProviderStageNonInteractiveFlagSeedsFromEnv(t *testing.T) {
	root := providerStageSetup(t)
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, nil, promptOut, false)
	t.Setenv("OPENAI_API_KEY", "sk-openai-seed")

	line, step, err := stageRun(SetupOptions{Provider: "openai"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if got := promptOut.String(); got != "" {
		t.Errorf("non-interactive run must not prompt: %q", got)
	}
	if step.state != setupCreated || step.name != "provider" {
		t.Errorf("step: %+v", step)
	}
	if line != "provider: openai · model: (default) · key: configured" {
		t.Errorf("line: %q", line)
	}
	if got := storedKey(t, "openai"); got != "sk-openai-seed" {
		t.Errorf("store: %q", got)
	}
	knobs := setupKnobFile(t, root)
	if !strings.Contains(knobs, "provider = \"openai\"") {
		t.Errorf("knobs missing provider:\n%s", knobs)
	}
	// No model requested: the file stays model-free (the scaffold's
	// commented example stays commented), the report says so.
	parsed, err := queue.ParseRepoConfig(filepath.Join(root, queue.FactoryTomlName))
	if err != nil {
		t.Fatalf("knob file: %v", err)
	}
	if queue.RepoConfigValue(parsed, "model") != "" {
		t.Errorf("unwanted model knob: %q", queue.RepoConfigValue(parsed, "model"))
	}
}

// With an explicit model, both knobs land in factory.toml.
func TestProviderStageNonInteractiveExplicitModel(t *testing.T) {
	root := providerStageSetup(t)
	line, step, err := stageRun(SetupOptions{Provider: "openai", Model: "gpt-5-mini"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: openai · model: gpt-5-mini · key: absent" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupActionRequired {
		t.Errorf("step: %+v", step)
	}
	knobs := setupKnobFile(t, root)
	if !strings.Contains(knobs, "provider = \"openai\"") || !strings.Contains(knobs, "model = \"gpt-5-mini\"") {
		t.Errorf("knobs:\n%s", knobs)
	}
}

// The env seed only lands when the store is empty — an explicit stored
// key is never clobbered by whatever the ambient environment carries.
func TestProviderStageNonInteractivePreservesStoredKey(t *testing.T) {
	root := providerStageSetup(t)
	writeStoredKey(t, "anthropic", "sk-ant-explicit")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ambient")

	line, step, err := stageRun(SetupOptions{Provider: "anthropic"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-explicit" {
		t.Errorf("store clobbered: %q", got)
	}
	if step.state != setupVerified && step.state != setupCreated {
		t.Errorf("step: %+v", step)
	}
	if line != "provider: anthropic · model: (default) · key: configured" {
		t.Errorf("line: %q", line)
	}
}

// A malformed env var is not seeded: the report stays honest (absent)
// and the row becomes an action.
func TestProviderStageNonInteractiveIgnoresBadEnvShape(t *testing.T) {
	root := providerStageSetup(t)
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant has spaces")

	line, step, err := stageRun(SetupOptions{Provider: "anthropic"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: (default) · key: absent" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupActionRequired {
		t.Errorf("step: %+v", step)
	}
	path, err := queue.ProviderKeyPath("anthropic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Errorf("bad env value seeded into the store")
	}
}

// With no provider anywhere, the non-interactive path writes nothing.
func TestProviderStageNonInteractiveNoProviderNoWrites(t *testing.T) {
	root := providerStageSetup(t)
	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: not configured" || step.state != setupSkipped {
		t.Fatalf("line %q step %+v", line, step)
	}
	if _, err := os.Stat(filepath.Join(root, queue.FactoryTomlName)); !os.IsNotExist(err) {
		t.Errorf("factory.toml materialized with no provider: %v", err)
	}
}

// The file's knobs are the answers when the flags are silent — and a
// pass that changes nothing rewrites nothing (idempotent).
func TestProviderStageNonInteractiveKeepsFileKnobs(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "# factory queue configuration\nprovider = \"openai\"\nmodel = \"gpt-5-mini\"\n")
	before := setupKnobFile(t, root)

	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: openai · model: gpt-5-mini · key: absent" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupActionRequired {
		t.Errorf("step: %+v", step)
	}
	if after := setupKnobFile(t, root); after != before {
		t.Errorf("unchanged knobs were rewritten:\nbefore: %q\nafter:  %q", before, after)
	}
}

func TestProviderStageInteractiveFreshAnswers(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "anthropic\n\nsk-ant-typed\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-sonnet-4-5 · key: configured" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupCreated {
		t.Errorf("step: %+v", step)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-typed" {
		t.Errorf("store: %q", got)
	}
	knobs := setupKnobFile(t, root)
	if !strings.Contains(knobs, "provider = \"anthropic\"") ||
		!strings.Contains(knobs, "model = \"claude-sonnet-4-5\"") {
		t.Errorf("knobs:\n%s", knobs)
	}
	// The Enter-to-accept contract: the model prompt showed the
	// suggestion, the empty answer took it.
	if prompt := promptOut.String(); !strings.Contains(prompt, "model [claude-sonnet-4-5]:") {
		t.Errorf("model prompt missing suggestion:\n%s", prompt)
	}
	// The key material rides no prompt, banner or echo.
	if prompt := promptOut.String(); strings.Contains(prompt, "sk-ant-typed") {
		t.Errorf("prompt output leaked the key:\n%s", prompt)
	}
}

// No incumbent anywhere and an empty provider answer skips the whole
// stage — no prompt for model or key afterwards, nothing written.
func TestProviderStageInteractiveEmptyProviderSkips(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: not configured" || step.state != setupSkipped {
		t.Fatalf("line %q step %+v", line, step)
	}
	if _, err := os.Stat(filepath.Join(root, queue.FactoryTomlName)); !os.IsNotExist(err) {
		t.Errorf("factory.toml materialized on a skip: %v", err)
	}
	if prompt := promptOut.String(); strings.Contains(prompt, "model [") || strings.Contains(prompt, "api key") {
		t.Errorf("model/key prompts reached beyond a skip:\n%s", prompt)
	}
}

// An unknown provider is refused without leaving the prompt loop; the
// retry comes back to the same question.
func TestProviderStageInteractiveUnknownProviderReprompts(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "nonsense\nopenai\n\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: openai · model: gpt-5.1 · key: absent" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupActionRequired {
		t.Errorf("step: %+v", step)
	}
	if got := promptOut.String(); strings.Count(got, "provider (") != 2 {
		t.Errorf("provider prompt must re-ask after a refusal:\n%s", got)
	}
}

// A stored key is preserved when the key prompt gets an empty answer,
// the banner says so, and the masked read still runs (Enter to keep).
func TestProviderStageInteractiveKeepsStoredKey(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"anthropic\"\nmodel = \"claude-3-haiku\"\n")
	writeStoredKey(t, "anthropic", "sk-ant-kept")
	answers := promptAnswersFile(t, "\n\n\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, step, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-3-haiku · key: configured" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupVerified {
		t.Errorf("step: %+v", step)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-kept" {
		t.Errorf("stored key replaced on an empty answer: %q", got)
	}
	if prompt := promptOut.String(); !strings.Contains(prompt, "key already configured") {
		t.Errorf("banner missing the already-configured note:\n%s", prompt)
	}
}

// A typed key replaces an explicitly stored one.
func TestProviderStageInteractiveReplacesStoredKey(t *testing.T) {
	root := providerStageSetup(t)
	writeSetupKnobFile(t, root, "provider = \"openai\"\n")
	writeStoredKey(t, "openai", "sk-openai-old")
	answers := promptAnswersFile(t, "\n\nsk-openai-new\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	_, _, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if got := storedKey(t, "openai"); got != "sk-openai-new" {
		t.Errorf("typed replacement not stored: %q", got)
	}
}

// A malformed typed key is rejected and the prompt re-asks; the error
// names the problem without echoing the value.
func TestProviderStageInteractiveRepromptsOnBadKey(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "anthropic\n\nsk-ant bad shape\nsk-ant-good\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, _, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-sonnet-4-5 · key: configured" {
		t.Errorf("line: %q", line)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-good" {
		t.Errorf("store: %q", got)
	}
	if prompt := promptOut.String(); !strings.Contains(prompt, "try again") || strings.Contains(prompt, "sk-ant bad shape") {
		t.Errorf("reprompt feedback:\n%s", prompt)
	}
}

// A flag pre-answers its prompt in a TTY run: no provider/question
// output for the answered one, the key prompt still asks.
func TestProviderStageInteractiveFlagsSkipPrompts(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "sk-ant-flag-prompt\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, _, err := stageRun(SetupOptions{Provider: "anthropic", Model: "claude-3-haiku"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-3-haiku · key: configured" {
		t.Errorf("line: %q", line)
	}
	if got := storedKey(t, "anthropic"); got != "sk-ant-flag-prompt" {
		t.Errorf("store: %q", got)
	}
	if prompt := promptOut.String(); strings.Contains(prompt, "provider (") || strings.Contains(prompt, "model [") {
		t.Errorf("answered prompts still asked:\n%s", prompt)
	}
}

// The env escape silences prompts even with a terminal on stdin.
func TestProviderStageEnvEscapeSilencesPrompts(t *testing.T) {
	root := providerStageSetup(t)
	answers := promptAnswersFile(t, "anthropic\nnever-read\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)
	t.Setenv(noPromptsEnv, "1")

	line, step, err := stageRun(SetupOptions{Provider: "anthropic"}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: (default) · key: absent" {
		t.Errorf("line: %q", line)
	}
	if step.state != setupActionRequired {
		t.Errorf("step: %+v", step)
	}
	remaining, err := io.ReadAll(answers)
	if err != nil {
		t.Fatal(err)
	}
	if string(remaining) != "anthropic\nnever-read\n" {
		t.Errorf("prompts ran despite %s: leftover %q", noPromptsEnv, remaining)
	}
}

func TestReadPromptLine(t *testing.T) {
	t.Run("crlf drops the carriage return", func(t *testing.T) {
		f := promptAnswersFile(t, "anthropic\r\nopenai\n")
		line, err := readPromptLine(f)
		if err != nil || line != "anthropic" {
			t.Fatalf("first line %q (%v)", line, err)
		}
		line, err = readPromptLine(f)
		if err != nil || line != "openai" {
			t.Fatalf("second line %q (%v)", line, err)
		}
	})
	t.Run("eof without newline keeps the partial line", func(t *testing.T) {
		f := promptAnswersFile(t, "partial")
		line, err := readPromptLine(f)
		if err != nil || line != "partial" {
			t.Fatalf("line %q (%v)", line, err)
		}
	})
	t.Run("eof on empty reads as the empty keep answer", func(t *testing.T) {
		f := promptAnswersFile(t, "")
		line, err := readPromptLine(f)
		if err != nil || line != "" {
			t.Fatalf("line %q (%v)", line, err)
		}
	})
}
