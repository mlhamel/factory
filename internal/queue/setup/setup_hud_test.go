// The #976 styled pins: under a full palette the setup pass, its
// --check report and the provider prompts dress through
// internal/theme — the header runs as the heading role, settled rows
// read as completed work, actionable rows surface as blocked work and
// verdicts speak through the same roles status/list uses. The plain
// half is held by setup_test.go (a zero palette is a dressing no-op,
// so the plain pins there keep their bytes) plus the NO_COLOR pin at
// the bottom, which exercises the env half of the theme gate directly.
package setup

import (
	"bytes"
	"errors"
	"github.com/mlhamel/factory/internal/queue"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/theme"
)

// seedSetupHUD plants the full steampunk palette on the package
// carrier — the seed a direct stage call needs (Setup seeds setupHUD
// itself from e.HUD; a stage invoked outside that pass renders with
// whatever the caller planted here). Restored at cleanup.
func seedSetupHUD(t *testing.T) theme.Palette {
	t.Helper()
	p := fullHUD(t)
	orig := setupHUD
	setupHUD = p
	t.Cleanup(func() { setupHUD = orig })
	return p
}

// checkFixture seeds the read-only fresh-repo shape the #933 --check
// tests use: setupEnv's stub PATH rewired to carry the real git
// binary (the tree snapshots and the trailing clean-status check run
// it), and an empty git checkout.
func checkFixture(t *testing.T) (*queue.Env, string) {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	e, bin, listFile, logFile, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	// setupEnv's #936 git stub holds LookPath down for this fixture
	// too, but the snapshot and the trailing clean-status check need
	// the real binary: drop the stub and symlink the real git in its
	// place.
	if err := os.Remove(filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realGit, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	initGitRepo(t, e.RepoDir)
	return e, logFile
}

// TestSetupFullPassStyled drives the fresh-install write pass through
// the full palette: the header is the heading color, created detail
// tags ride the done color with their prose, fix commands and seeded
// file paths left plain, and the verdict closes none/ready in
// Dim/Done — the exact bytes styled mode adds to the plain pass
// TestSetupFreshInstallFull pins.
func TestSetupFullPassStyled(t *testing.T) {
	e, bin, listFile, logFile, _ := setupEnv(t, "mlhamel/second-velocity")
	writeLabelList(t, listFile)
	stubBin(t, bin, "loginctl", "echo Linger=no")
	sandboxStageScript(t, e, "1.2.3")
	p := fullHUD(t)
	e.HUD = p

	out, hint, err := Setup(e, SetupOptions{})
	if err != nil {
		t.Fatalf("fresh install must come back clean:\n%v\nout:\n%s", err, out)
	}
	for _, frag := range []string{
		// The header dresses the repo name only — `queue: setup for `
		// stays plain and the repo rides the heading color.
		"queue: setup for " + p.Or + "mlhamel/second-velocity" + p.Reset,
		p.Or + "queue: setup report" + p.Reset,
		p.Laiton + "labels:" + p.Reset + " created agent-ready, agent-working, agent-done, agent-blocked, needs-human, needs-triage, tracker",
		p.Laiton + "agents:" + p.Reset + " created AGENTS.md with the tooling boundary",
		p.Laiton + "template:" + p.Reset + " created .github/ISSUE_TEMPLATE/agent-task.md",
		p.Laiton + "label-state:" + p.Reset + " reconciled by the drainer pass on mlhamel/second-velocity",
		p.Laiton + "config:" + p.Reset + " scaffolded factory.toml — every key commented out; uncomment to set",
		"  " + p.Laiton + "app: present" + p.Reset,
		"  " + p.Laiton + "key: present" + p.Reset,
		"  " + p.Laiton + "labels: created" + p.Reset,
		"  " + p.Laiton + "config: created" + p.Reset,
		"  " + p.Laiton + "label-state: ✓" + p.Reset,
		"  " + p.Laiton + "units: created" + p.Reset,
		"  " + p.Laiton + "sandbox: ✓" + p.Reset,
		"queue: " + p.Fer + "remaining manual actions: none" + p.Reset,
		"queue: " + p.Laiton + "setup ready" + p.Reset,
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("styled out missing %q:\n%s", frag, out)
		}
	}
	// The embedded install core report rides through verbatim (the
	// install surface is a recorded follow-up): its verdict line stays
	// plain even under a styled pass — no contiguous plain bytes means
	// it was dressed somewhere.
	if !strings.Contains(out, "queue: installed — the timer dispatches a pass every 1 minute, each pass its own systemd-run unit") {
		t.Fatalf("install core report must stay plain:\n%s", out)
	}
	if !strings.Contains(hint, "enable-linger") {
		t.Fatalf("hint: %q", hint)
	}
	// Styling must not perturb the work: the label stage created the
	// same rows as the plain pass.
	if got := readCreatedLog(t, logFile); !equalLines(got, wantCreateLog(e.Repo)) {
		t.Fatalf("label create log:\ngot:  %v\nwant: %v", got, wantCreateLog(e.Repo))
	}
}

// TestSetupCheckStyled drives the fresh-repo --check pass through the
// full palette: present rows read as done, absent rows surface in the
// blocked color with their fix command left plain outside the frame,
// the skip row recedes, the manual-item list stays plain and the
// action-required verdict raises — with the read-only property and the
// action error intact.
func TestSetupCheckStyled(t *testing.T) {
	e, logFile := checkFixture(t)
	p := fullHUD(t)
	e.HUD = p
	before := repoTreeSnapshot(t, e.RepoDir)

	out, hint, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("styled fresh-repo --check must come back action-required:\n%v\nout:\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("action-required pass must swallow the hint, got %q", hint)
	}
	// Styled rendering sits outside the work: byte-identical inventory.
	if after := repoTreeSnapshot(t, e.RepoDir); !equalLines(after, before) {
		t.Fatalf("styled --check rewrote the checkout:\nbefore: %v\nafter:  %v", before, after)
	}
	if got := readCreatedLog(t, logFile); len(got) != 0 {
		t.Fatalf("styled --check must not create labels, logged:\n%v", got)
	}
	for _, frag := range []string{
		// The header dresses the repo name only — `queue: setup for `
		// stays plain and the repo rides the heading color.
		"queue: setup for " + p.Or + "mlhamel/second-velocity" + p.Reset,
		p.Or + "queue: setup report" + p.Reset,
		"  " + p.Laiton + "app: present" + p.Reset,
		"  " + p.Laiton + "key: present" + p.Reset,
		"  " + p.Cuivre + "labels: absent" + p.Reset + " — run: factory setup",
		"  " + p.Cuivre + "agents: absent" + p.Reset + " — run: factory setup",
		"  " + p.Cuivre + "template: absent" + p.Reset + " — run: factory setup",
		"  " + p.Laiton + "label-state: ✓" + p.Reset,
		"  " + p.Cuivre + "config: absent" + p.Reset + " — run: factory setup",
		p.Cuivre + "opencode-config:" + p.Reset + " ~/.config/opencode is missing — factory setup would write the 19 payload paths",
		"  " + p.Cuivre + "units: absent" + p.Reset + " — run: factory install",
		"  " + p.Fer + "sandbox: skipped" + p.Reset,
		"queue: " + p.Fer + "remaining manual actions:" + p.Reset,
		"  - labels: run: factory setup",
		"  - units: run: factory install",
		"queue: " + p.Brique + "setup action required (6)" + p.Reset,
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("styled check out missing %q:\n%s", frag, out)
		}
	}
	// Absent rows must not render their plain form anywhere: a
	// contiguous absence line was not dressed.
	for _, leak := range []string{
		"labels: absent — run: factory setup",
		"units: absent — run: factory install",
	} {
		if strings.Contains(out, leak) {
			t.Fatalf("plain bytes leaked into the styled check pass: %q:\n%s", leak, out)
		}
	}
}

// TestSetupCheckPlaintextUnderNOColor pins the env half of the theme
// gate on the setup surface: with the terminal probe passing but
// NO_COLOR set, theme.For still yields the zero palette, so the whole
// --check report — every row, verdict and detail line — renders the
// exact plain bytes and carries no escape byte at all.
func TestSetupCheckPlaintextUnderNOColor(t *testing.T) {
	orig := theme.Probe
	t.Cleanup(func() { theme.Probe = orig })
	theme.Probe = func(io.Writer) bool { return true }
	t.Setenv("NO_COLOR", "1")
	e, logFile := checkFixture(t)
	e.HUD = theme.For(&bytes.Buffer{})
	if e.HUD.Reset != "" {
		t.Fatal("theme.For must refuse color under NO_COLOR even for a stubbed terminal")
	}

	before := repoTreeSnapshot(t, e.RepoDir)
	out, hint, err := Setup(e, SetupOptions{Check: true})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("NO_COLOR fresh-repo --check must come back action-required:\n%v\nout:\n%s", err, out)
	}
	if hint != "" {
		t.Fatalf("action-required pass must swallow the hint, got %q", hint)
	}
	if after := repoTreeSnapshot(t, e.RepoDir); !equalLines(after, before) {
		t.Fatalf("NO_COLOR --check rewrote the checkout:\nbefore: %v\nafter:  %v", before, after)
	}
	if got := readCreatedLog(t, logFile); len(got) != 0 {
		t.Fatalf("NO_COLOR --check must not create labels, logged:\n%v", got)
	}
	for _, frag := range []string{
		"queue: setup for mlhamel/second-velocity",
		"queue: setup report",
		"  app: present",
		"  labels: absent — run: factory setup",
		"  label-state: ✓",
		"opencode-config: ~/.config/opencode is missing — factory setup would write the 19 payload paths",
		"  units: absent — run: factory install",
		"  sandbox: skipped",
		"  - labels: run: factory setup",
		"queue: setup action required (6)",
	} {
		if !strings.Contains(out, frag) {
			t.Fatalf("NO_COLOR out missing %q:\n%s", frag, out)
		}
	}
	if strings.Contains(out, "\x1b") {
		t.Fatalf("escape byte in the NO_COLOR check pass:\n%s", out)
	}
}

// TestProviderStageStyledPrompts runs the interactive provider stage
// with the palette seeded: the question heads dress their head word
// alone (Working) and the trailing space, choices and suggestion stay
// plain, the fire notice recedes (Dim), and the key material rides no
// styled or plain prompt.
func TestProviderStageStyledPrompts(t *testing.T) {
	root := providerStageSetup(t)
	p := seedSetupHUD(t)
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
	for _, frag := range []string{
		p.Accent + "provider" + p.Reset + " (anthropic | ollama | openai, Enter to skip): ",
		p.Accent + "model" + p.Reset + " [claude-sonnet-4-5]: ",
		p.Fer + "  no anthropic key found — press Enter to bank the fire and decide later" + p.Reset + "\n",
		p.Accent + "api key" + p.Reset + " (input hidden): ",
	} {
		if !strings.Contains(promptOut.String(), frag) {
			t.Errorf("styled prompt output missing %q:\n%s", frag, promptOut.String())
		}
	}
	// The head dresses alone — the question bodies carry no color.
	if n := strings.Count(promptOut.String(), p.Accent); n != 3 {
		t.Errorf("provider/model/api-key heads are the only Working lines, got %d:\n%s", n, promptOut.String())
	}
	if got := promptOut.String(); strings.Contains(got, "sk-ant-typed") {
		t.Errorf("styled prompt output leaked the key:\n%s", got)
	}
}

// TestProviderStageStyledReask runs the refused-provider loop through
// the palette: the refusal raises (Alarm) between two styled asks and
// no plain rendition of the question heads leaks through.
func TestProviderStageStyledReask(t *testing.T) {
	root := providerStageSetup(t)
	p := seedSetupHUD(t)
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
	got := promptOut.String()
	// The ask prints twice: once before the refusal, once after it —
	// both renditions must be styled.
	if n := strings.Count(got, p.Accent+"provider"+p.Reset+" (anthropic | ollama | openai, Enter to skip): "); n != 2 {
		t.Errorf("styled ask count = %d, want 2:\n%s", n, got)
	}
	if n := strings.Count(got, p.Brique+"  provider takes anthropic, ollama or openai"+p.Reset+"\n"); n != 1 {
		t.Errorf("styled refusal count = %d, want 1:\n%s", n, got)
	}
	if strings.Count(got, p.Accent+"provider"+p.Reset) != 2 {
		t.Errorf("the provider question must be styled on both asks:\n%s", got)
	}
	if strings.Contains(got, "provider (anthropic | ollama | openai") {
		t.Errorf("plain ask bytes leaked into the styled loop:\n%s", got)
	}
}

// TestProviderStageStyledIncumbent runs a keep-the-incumbent pass
// through the palette: the incumbent suggestion rides the styled head
// and the keep-key notice recedes (Dim).
func TestProviderStageStyledIncumbent(t *testing.T) {
	root := providerStageSetup(t)
	p := seedSetupHUD(t)
	writeSetupKnobFile(t, root, "provider = \"anthropic\"\nmodel = \"claude-3-haiku\"\n")
	writeStoredKey(t, "anthropic", "sk-ant-kept")
	answers := promptAnswersFile(t, "\n\n\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, _, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-3-haiku · key: configured" {
		t.Errorf("line: %q", line)
	}
	for _, frag := range []string{
		p.Accent + "provider" + p.Reset + " [anthropic] (anthropic | ollama | openai): ",
		p.Accent + "model" + p.Reset + " [claude-3-haiku]: ",
		p.Fer + "  anthropic key already configured — press Enter to keep it stoked" + p.Reset + "\n",
	} {
		if !strings.Contains(promptOut.String(), frag) {
			t.Errorf("styled prompt output missing %q:\n%s", frag, promptOut.String())
		}
	}
}

// TestProviderStagePromptsPlainWithoutPalette pins the no-op contract
// for a stage called outside a Setup pass: the package carrier is
// zeroed before the stage, so every prompt renders the exact plain
// bytes — the contract setup_providers_test.go's plain prompt tests
// lean on.
func TestProviderStagePromptsPlainWithoutPalette(t *testing.T) {
	root := providerStageSetup(t)
	orig := setupHUD
	setupHUD = theme.Palette{}
	t.Cleanup(func() { setupHUD = orig })
	answers := promptAnswersFile(t, "anthropic\n\nsk-ant-typed\n")
	promptOut := &bytes.Buffer{}
	pinSetupHooks(t, answers, promptOut, true)

	line, _, err := stageRun(SetupOptions{}, root)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	if line != "provider: anthropic · model: claude-sonnet-4-5 · key: configured" {
		t.Errorf("line: %q", line)
	}
	for _, frag := range []string{
		"provider (anthropic | ollama | openai, Enter to skip): ",
		"model [claude-sonnet-4-5]: ",
		"  no anthropic key found — press Enter to bank the fire and decide later\n",
		"api key (input hidden): ",
	} {
		if !strings.Contains(promptOut.String(), frag) {
			t.Errorf("plain prompt output missing %q:\n%s", frag, promptOut.String())
		}
	}
	if got := promptOut.String(); strings.Contains(got, "\x1b") {
		t.Errorf("escape bytes on the prompt channel under a zero palette:\n%s", got)
	}
}
