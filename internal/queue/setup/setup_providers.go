// The #858 provider setup stage: `factory setup` gains the provider,
// model and API-key prompts. Provider and model persist to the per-repo
// factory.toml (applyRepoConfigKnobs), the key to the home key store
// (storeProviderKey) — the factory.toml never holds a key, and no
// report, error or prompt ever echoes the key material.
package setup

import (
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlhamel/factory/internal/spinner"
	"github.com/mlhamel/factory/internal/term"
	"github.com/mlhamel/factory/internal/theme"
)

// The interactive surface hangs on three package vars so in-package
// tests can swap them without a pty: setupStdin is the file the prompts
// read, setupIsTTY says whether prompts may run at all (the terminal
// probe over setupStdin in real runs) and setupPromptOut is where the
// prompt text goes — stderr, so stdout stays the pure report stream.
var (
	setupStdin     *os.File  = os.Stdin
	setupIsTTY               = func() bool { return term.IsTerminal(setupStdin) }
	setupPromptOut io.Writer = os.Stderr
)

// noPromptsEnv is the scripted-run escape (#858): with the variable
// set in the environment, setup keeps silent even with a terminal on
// stdin — the non-interactive contract on demand, for fixtures and
// wrappers that hold a tty but must never see a prompt. A TTY alone
// is not enough to prompt when it is set.
const noPromptsEnv = "FACTORY_SETUP_NO_PROMPTS"

// setupPromptsAllowed decides whether the provider stage may prompt:
// a terminal on stdin, minus the forced-silent escape above.
func setupPromptsAllowed() bool {
	return setupIsTTY() && os.Getenv(noPromptsEnv) == ""
}

// ProviderModelDefault is the model value the prompt suggests for a
// provider with no model configured yet — a suggestion in interactive
// runs only, never an implicit write in the non-interactive path.
func ProviderModelDefault(provider string) string {
	switch provider {
	case "anthropic":
		return "claude-sonnet-4-5"
	case "ollama":
		return "ollama/glm-5.3-flash:cloud"
	case "openai":
		return "gpt-5.1"
	}
	return ""
}

// providerKnobsFromRepo reads the current provider and model knobs from
// the repo's factory.toml, best-effort: a missing file, or one that
// fails to parse, reads as unset rather than killing a setup pass whose
// knob writer does not depend on the parse. This is the prompt incumbent
// and the non-interactive fallback — never the key (the file cannot
// carry one).
func providerKnobsFromRepo(root string) (string, string) {
	cfg, err := config.ParseRepoConfig(filepath.Join(root, config.FactoryTomlName))
	if err != nil || cfg == nil {
		return "", ""
	}
	return cfg.Value("provider"), cfg.Value("model")
}

// storeKeyFileAbsent says whether the home key store is missing the
// provider's file (or holds a blank one): the layer the env seed and the
// prompt banner both key off, because the env var alone never counts as
// "stored".
func storeKeyFileAbsent(provider string) bool {
	if provider == "" {
		return true
	}
	path, err := config.ProviderKeyPath(provider)
	if err != nil {
		return true
	}
	body, err := os.ReadFile(path)
	return err != nil || strings.TrimSpace(string(body)) == ""
}

// providerKeyUsable reports whether a key for provider resolves today:
// the store's non-blank file or the provider's standard env var. It is
// the report-facing fact ("key: configured") — the secret itself never
// crosses it. Both layers gate on the drain-time shape rule
// (validateProviderKeyShape): resolveProviderKey errors on a malformed
// key, so a junk-shaped env var must not report as configured — absent,
// with the fix line, is the honest row.
func providerKeyUsable(provider string) bool {
	if provider == "" {
		return false
	}
	if !storeKeyFileAbsent(provider) {
		return true
	}
	envVar, ok := config.ProviderEnvKeys[provider]
	if !ok {
		return false
	}
	key := strings.TrimSpace(os.Getenv(envVar))
	return key != "" && config.ValidateProviderKeyShape(provider, key) == nil
}

// seedKeyFromEnv is the non-interactive seed (#858): with the provider's
// store file still empty, the provider's standard env var becomes the
// stored key — only when it holds a well-shaped secret; anything blank
// or malformed leaves the store untouched so the report's "key: absent"
// row stays honest.
func seedKeyFromEnv(provider string) string {
	if provider == "" || !storeKeyFileAbsent(provider) {
		return ""
	}
	envVar, ok := config.ProviderEnvKeys[provider]
	if !ok {
		return ""
	}
	key := strings.TrimSpace(os.Getenv(envVar))
	if key == "" || config.ValidateProviderKeyShape(provider, key) != nil {
		return ""
	}
	return key
}

// providerSetupStage is setup's provider/model/key step (#858). It runs
// after the config seed, so factory.toml exists by the time the knobs
// are written. Three shapes fall out of one stage:
//
//   - --check is read-only: it reports the knobs on disk and whether a
//     key resolves, and never prompts, never writes — the flags are
//     ignored (nothing is writable in a check).
//   - an interactive run (stdin is a TTY, and not silenced by
//     FACTORY_SETUP_NO_PROMPTS) prompts for provider, model and
//     masked key; a --provider/--model flag pre-answers and skips
//     its prompt.
//   - a non-interactive run prompts nothing: the flags and the file's
//     current knobs are the answers, and the store seeds itself from
//     the provider's standard env var only when its file is empty.
//
// The returned line prints right after the config line; the row slots
// in right after config's in the step list.
func providerSetupStage(opts SetupOptions, root string, sp *spinner.Spinner) (string, setupStep, error) {
	fileProvider, fileModel := providerKnobsFromRepo(root)
	if opts.Check {
		return providerSetupReport(root, true, fileProvider, fileModel, "")
	}
	provider, model := strings.TrimSpace(opts.Provider), strings.TrimSpace(opts.Model)
	if provider == "" {
		provider = fileProvider
	}
	if model == "" {
		model = fileModel
	}
	typedKey := ""
	if setupPromptsAllowed() {
		sp.Pause()
		var err error
		provider, model, typedKey, err = promptProviderAnswers(opts, provider, model)
		sp.Resume()
		if err != nil {
			return "", setupStep{}, err
		}
	} else {
		typedKey = seedKeyFromEnv(provider)
	}
	return providerSetupReport(root, false, provider, model, typedKey)
}

// promptProviderAnswers asks the three questions of an interactive run.
// Each prompt accepts an empty answer (keep the incumbent, or skip the
// whole stage when no provider was ever configured) and takes a flag as
// a pre-answer, skipping the question. The key prompt is masked and
// re-asks on a malformed value — a mis-pasted secret is fought over
// before anything is stored.
func promptProviderAnswers(opts SetupOptions, provider, model string) (string, string, string, error) {
	if opts.Provider == "" {
		for {
			// Questions are not tag: body rows — a dressSetupLine cut
			// would hit the terminal ": " and swallow the trailing
			// space, so the head word dresses alone (#976) and the
			// choices, hint text and trailing space stay plain.
			if provider != "" {
				fmt.Fprint(setupPromptOut, setupPromptAsk("provider")+
					fmt.Sprintf(" [%s] (anthropic | ollama | openai): ", provider))
			} else {
				fmt.Fprint(setupPromptOut, setupPromptAsk("provider")+
					" (anthropic | ollama | openai, Enter to skip): ")
			}
			answer, err := readPromptLine(setupStdin)
			if err != nil {
				return "", "", "", err
			}
			answer = strings.ToLower(strings.TrimSpace(answer))
			if answer == "" {
				break // keep the incumbent — possibly none (skip the stage)
			}
			if config.SlicesContains(config.ProviderNames, answer) {
				provider = answer
				break
			}
			fmt.Fprintln(setupPromptOut, theme.Alarm(setupHUD,
				"  provider takes anthropic, ollama or openai"))
		}
	}
	if provider == "" {
		return "", model, "", nil
	}
	if opts.Model == "" {
		suggest := model
		if suggest == "" {
			suggest = ProviderModelDefault(provider)
		}
		fmt.Fprint(setupPromptOut, setupPromptAsk("model")+
			fmt.Sprintf(" [%s]: ", suggest))
		answer, err := readPromptLine(setupStdin)
		if err != nil {
			return "", "", "", err
		}
		model = strings.TrimSpace(answer)
		if model == "" {
			model = suggest
		}
	}
	for {
		if providerKeyUsable(provider) {
			fmt.Fprintln(setupPromptOut, theme.Dim(setupHUD, fmt.Sprintf(
				"  %s key already configured — press Enter to keep it stoked", provider)))
		} else {
			fmt.Fprintln(setupPromptOut, theme.Dim(setupHUD, fmt.Sprintf(
				"  no %s key found — press Enter to bank the fire and decide later", provider)))
		}
		fmt.Fprint(setupPromptOut, setupPromptAsk("api key")+
			" (input hidden): ")
		line, err := term.ReadMasked(setupStdin)
		if err != nil {
			return "", "", "", err
		}
		key := strings.TrimSpace(line)
		if key == "" {
			return provider, model, "", nil // keep whatever resolves today
		}
		if err := config.ValidateProviderKeyShape(provider, key); err != nil {
			fmt.Fprintln(setupPromptOut, theme.Alarm(setupHUD, fmt.Sprintf("  %v — try again", err)))
			continue
		}
		return provider, model, key, nil
	}
}

// providerSetupReport persists the answered knobs (#858) — except in a
// --check pass, which writes nothing — stores the typed or
// env-sourced key, and derives the report line and row from where the
// pass landed. The env-sourced seed only lands when the store file is
// still empty: an explicit stored key is never replaced by whatever
// the ambient environment happens to hold.
func providerSetupReport(root string, check bool, provider, model, typedKey string) (string, setupStep, error) {
	knobsChanged, keyStored := false, false
	if !check && provider != "" {
		var err error
		if knobsChanged, err = config.ApplyRepoConfigKnobs(root, provider, model); err != nil {
			return "", setupStep{}, err
		}
	}
	keyPresent := providerKeyUsable(provider)
	if !check && provider != "" && typedKey != "" {
		// A typed key is an explicit replacement: it lands even when
		// some key already resolves, because "preserves the stored
		// key unless explicitly replaced" cuts both ways. The store
		// never shadows the env var at drain time anyway, so this
		// write can only ever restore the file layer's truth.
		if _, err := config.StoreProviderKey(provider, typedKey); err != nil {
			return "", setupStep{}, err
		}
		keyStored, keyPresent = true, true
	}
	if provider == "" {
		return "provider: not configured", setupStep{"provider", setupSkipped, ""}, nil
	}
	modelTxt := model
	if modelTxt == "" {
		modelTxt = "(default)"
	}
	keyTxt, fix := "absent", ""
	if keyPresent {
		keyTxt = "configured"
	} else {
		envVar := config.ProviderEnvKeys[provider]
		fix = "re-run factory setup to store a key, or export " + envVar
	}
	line := fmt.Sprintf("provider: %s · model: %s · key: %s", provider, modelTxt, keyTxt)
	var step setupStep
	switch {
	case keyPresent && (knobsChanged || keyStored):
		step = setupStep{"provider", setupCreated, ""}
	case keyPresent:
		step = setupStep{"provider", setupVerified, ""}
	// ollama without a key is a local-server setup (#859): no fix is
	// owed — only a `:cloud` model keeps the absent-key row below.
	case provider == "ollama" && !strings.HasSuffix(strings.TrimSpace(model), ":cloud"):
		step = setupStep{"provider", setupVerified, ""}
	default:
		step = setupStep{"provider", setupActionRequired, fix}
	}
	return line, step, nil
}

// readPromptLine reads one line from f byte-at-a-time — a bufio
// reader's look-ahead would steal the bytes a later ReadMasked prompt
// needs from the same file. The contract mirrors ReadMasked's: the \r
// of a CRLF pair drops, a plain \n (or EOF) ends the line, and the
// answer is untrimmed — trimming is the prompt's job.
func readPromptLine(f *os.File) (string, error) {
	var b strings.Builder
	one := make([]byte, 1)
	for {
		n, err := f.Read(one)
		if n > 0 && one[0] != '\n' && one[0] != '\r' {
			b.WriteByte(one[0])
		}
		if n == 1 && one[0] == '\n' {
			return b.String(), nil
		}
		if err != nil {
			if err == io.EOF {
				return b.String(), nil
			}
			return "", err
		}
	}
}
