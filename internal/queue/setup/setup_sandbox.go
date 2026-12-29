package setup

// #935 — the setup-side gvisor stage. A repo configured for
// QUEUE_SANDBOX=gvisor runs its sessions under the runsc runtime, and
// the runtime is host state: docker/gvisor.sh provisions it by hand. A
// setup pass with consent for the privileged work runs the same recipe:
// fetch the pinned release tarball, sha512-verify it against RUNSC_SHA512
// (both pins single-sourced from versions.env, the same keep-pre-set rule
// the file itself follows), extract it, install runsc +
// containerd-shim-runsc-v1 (+ the gvisor-bin/ companions the tarball
// carries) into the bin dir, merge the runsc runtime into daemon.json —
// never clobbering the keys already there — write the install marker,
// then restart docker under the same restart-safety guard and probe the
// daemon. Everything privileged needs the explicit consent: a refused,
// non-interactive or sudo-less pass writes nothing outside its
// user-writable staging dir and leaves the manual recipe as an
// action-required row (ErrSetupAction's exit-2, full report intact).
// --check runs the same read-only state assessment and prompts nothing:
// the row reports installed version and registration state as the
// would-be artifact of a full pass.
//
// Step-row semantics throughout: the stage NEVER returns a non-nil
// error. Any failure — a refused, silent or sudo-less consent, a failed
// fetch or checksum, a corrupt or unreadable daemon.json, a failed
// privileged command, a skipped or failed restart, an exhausted probe —
// becomes a single action-required row whose fix points at the manual
// recipe printed in the detail lines; ErrSetupAction's exit-2 comes
// from the aggregation over the rows, with the full report on stdout.

import (
	"archive/tar"
	"compress/bzip2"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/mlhamel/factory/internal/theme"
)

// runscReleaseURLTemplate is the gvisor release download location; %s is
// the RUNSC_VERSION pin. A var so the sha512/download tests point it at
// an httptest server — production keeps the release host. gvisor.sh
// builds the same URL (its GVISOR_URL).
var runscReleaseURLTemplate = "https://storage.googleapis.com/gvisor/releases/release/%s/x86_64/gvisor.tar.bz2"

// RunscReleaseURL is the tarball URL for a pin.
func RunscReleaseURL(pin string) string {
	return fmt.Sprintf(runscReleaseURLTemplate, pin)
}

// The restart probe's shape, gvisor.sh parity: give the daemon five
// chances, two seconds apart, to list runsc. Vars so the tests pace
// their own probe loops.
var (
	runscProbeTries    = 5
	runscProbeInterval = 2 * time.Second
)

// versionsEnvRunscVersionRe / versionsEnvRunscSha512Re match the
// ${RUNSC_VERSION:-...} / ${RUNSC_SHA512:-...} default assignments
// versions.env carries; a pre-set RUNSC_* env var wins over them — the
// same keep-pre-set rule the sourced file itself follows.
var (
	versionsEnvRunscVersionRe = regexp.MustCompile(`\$\{RUNSC_VERSION:-([^}"]+)\}`)
	versionsEnvRunscSha512Re  = regexp.MustCompile(`\$\{RUNSC_SHA512:-([^}"]+)\}`)
)

// RunscPins is the resolved gvisor install pair: the release version to
// fetch and the sha512 to verify its tarball against.
type RunscPins struct {
	Version string
	Sha512  string
}

// ResolveRunscPins resolves the RUNSC_VERSION / RUNSC_SHA512 pair the
// stage installs with: a pre-set env var wins, else the assignments
// versions.env beside the session-run script's checkout make — the same
// file the image pin comes from and gvisor.sh sources.
func ResolveRunscPins(e *Env, k SandboxKnobs) (RunscPins, error) {
	var pins RunscPins
	script, err := config.SandboxDockerScript(e, k.Sandbox, k.Script)
	if err != nil {
		return pins, err
	}
	versionsPath := filepath.Join(filepath.Dir(script), "..", "versions.env")
	data, err := os.ReadFile(versionsPath)
	if err != nil {
		return pins, fmt.Errorf("read %s: %w", versionsPath, err)
	}
	pins.Version = strings.TrimSpace(os.Getenv("RUNSC_VERSION"))
	if pins.Version == "" {
		m := versionsEnvRunscVersionRe.FindSubmatch(data)
		if m == nil {
			return pins, fmt.Errorf("no ${RUNSC_VERSION:-x} default in %s", versionsPath)
		}
		pins.Version = strings.TrimSpace(string(m[1]))
	}
	pins.Sha512 = strings.TrimSpace(os.Getenv("RUNSC_SHA512"))
	if pins.Sha512 == "" {
		m := versionsEnvRunscSha512Re.FindSubmatch(data)
		if m == nil {
			return pins, fmt.Errorf("no ${RUNSC_SHA512:-x} default in %s", versionsPath)
		}
		pins.Sha512 = strings.TrimSpace(string(m[1]))
	}
	return pins, nil
}

// gvisorBinDir is the install target: GVISOR_BIN_DIR redirects it (the
// gvisor.sh test knob), defaulting to /usr/local/bin.
func gvisorBinDir() string {
	if v := os.Getenv("GVISOR_BIN_DIR"); v != "" {
		return v
	}
	return "/usr/local/bin"
}

// gvisorDaemonJSON is the docker daemon config to merge into:
// GVISOR_DAEMON_JSON redirects it, defaulting to /etc/docker/daemon.json.
func gvisorDaemonJSON() string {
	if v := os.Getenv("GVISOR_DAEMON_JSON"); v != "" {
		return v
	}
	return "/etc/docker/daemon.json"
}

// runscBinPath, markerPath are the state files the alignment reads:
// the pinned binary and the exact-line install marker beside it.
func runscBinPath(binDir string) string { return filepath.Join(binDir, "runsc") }

func RunscMarkerPath(binDir string) string {
	return filepath.Join(binDir, ".factory-gvisor-installed")
}

// runscReportsPinned execs the installed runsc's own version output and
// greps its release tag against the pin — gvisor.sh's
// runsc_reports_pinned. An absent or broken binary is not pinned.
func runscReportsPinned(ctx context.Context, binDir, pin string) (string, bool) {
	out, err := exec.CommandContext(ctx, runscBinPath(binDir), "--version").Output()
	if err != nil {
		return "", false
	}
	text := string(out)
	return text, strings.Contains(text, "release-"+pin)
}

// runscMarkerCurrent reads the install marker's exact single line
// against the pin — gvisor.sh's install_marker_current (`grep -qsx`).
func runscMarkerCurrent(binDir, pin string) (string, bool) {
	data, err := os.ReadFile(RunscMarkerPath(binDir))
	if err != nil {
		return "", false
	}
	text := string(data)
	return text, strings.TrimSpace(text) == "release-"+pin
}

// daemonOffersRunsc asks the docker daemon whether its runtime list
// carries runsc — gvisor.sh's daemon_offers_runsc (`docker info` grep).
func daemonOffersRunsc(ctx context.Context) bool {
	out, _, err := DockerRun(ctx, "info")
	if err != nil {
		return false
	}
	return strings.Contains(out, "runsc")
}

// gvisorConsent is the decision the stage printed about the privileged
// writes: asked is the prompt having gone out, granted its yes,
// refused anything else a TTY typed, non-interactive the no-TTY /
// FACTORY_SETUP_NO_PROMPTS state, and sudo-unavailable the missing
// privilege escalation on a consenting machine.
type gvisorConsent string

const (
	gvisorConsentAsked   gvisorConsent = "asked"
	gvisorConsentGranted gvisorConsent = "granted"
	gvisorConsentRefused gvisorConsent = "refused"
	gvisorConsentSilent  gvisorConsent = "non-interactive"
	gvisorConsentNoSudo  gvisorConsent = "sudo-unavailable"
)

// gvisorManualRecipe is the manual recipe the stage prints whenever it
// cannot carry the privileged work — the same commands gvisor.sh runs,
// with the pin and digest interpolated from the resolved pins so the
// text never drifts from versions.env.
func gvisorManualRecipe(pins RunscPins, binDir, daemonJSON string) []string {
	return []string{
		"gvisor: runsc needs root on the docker host — the manual recipe:",
		"gvisor:   mkdir -p /tmp/gvisor",
		"gvisor:   curl -fsSL -o /tmp/gvisor/gvisor.tar.bz2 " + RunscReleaseURL(pins.Version),
		"gvisor:   echo '" + pins.Sha512 + "  /tmp/gvisor/gvisor.tar.bz2' | sha512sum --check -",
		"gvisor:   tar -xjf /tmp/gvisor/gvisor.tar.bz2 -C /tmp/gvisor/",
		"gvisor:   mkdir -p " + binDir,
		"gvisor:   install -m 0755 /tmp/gvisor/runsc /tmp/gvisor/containerd-shim-runsc-v1 " + binDir,
		"gvisor:   # " + daemonJSON + " (create or merge, existing keys preserved):",
		"gvisor:   { \"runtimes\": { \"runsc\": { \"path\": \"" + binDir + "/runsc\" } } }",
		"gvisor:   install -m 0644 <(echo 'release-" + pins.Version + "') " + RunscMarkerPath(binDir),
		"gvisor:   systemctl restart docker — drain first: production containers run on this daemon",
		"gvisor: see docker/gvisor.sh (the same recipe, scripted)",
	}
}

// gvisorSetupStage runs the #935 gvisor provisioning stage inside
// setup's pass. With QUEUE_SANDBOX not gvisor it reports skipped — only
// that mode runs sessions under runsc. Otherwise it assesses the host's
// alignment (pinned runsc reporting its version, the exact-line install
// marker, the daemon offering runsc): aligned, the row is verified and
// nothing is written in either mode; unaligned, --check reports the
// three state findings and no more (absent row — the would-be artifact,
// no prompts, no writes), while a full pass asks for the sudo consent
// and, granted, carries gvisor.sh's whole install across. A refused or
// impossible consent prints the manual recipe and leaves an
// action-required row — as does every other failure of the privileged
// pipeline; see the step-row contract at the top of the file. Nothing
// outside user-writable staging is written without the granted consent.
func gvisorSetupStage(e *Env, check bool) ([]string, setupStep) {
	k := ResolveSandboxKnobs(e)
	if k.Sandbox != "gvisor" {
		return []string{"gvisor: skipped (sandbox mode is not gvisor)"},
			setupStep{name: "gvisor", state: setupSkipped}
	}

	pins, err := ResolveRunscPins(e, k)
	if err != nil {
		msg := "gvisor: runsc pins unresolvable: " + strings.TrimPrefix(err.Error(), "queue: ")
		return []string{msg},
			setupStep{name: "gvisor", state: setupActionRequired,
				fix: "restore versions.env (RUNSC_VERSION / RUNSC_SHA512) beside the session-run script's checkout"}
	}

	binDir := gvisorBinDir()
	ctx := context.Background()

	versionOut, versionPinned := runscReportsPinned(ctx, binDir, pins.Version)
	versionLine := "gvisor: runsc at " + binDir + " reports the install pin release-" + pins.Version
	if versionPinned {
		_ = versionOut
	} else if _, statErr := os.Stat(runscBinPath(binDir)); statErr == nil {
		versionLine += " — binary present but its version output does not name it"
	} else {
		versionLine = "gvisor: no runsc binary at " + binDir
	}
	markerText, markerCurrent := runscMarkerCurrent(binDir, pins.Version)
	markerLine := "gvisor: install marker " + RunscMarkerPath(binDir) + " matches the pin"
	if !markerCurrent {
		if len(strings.TrimSpace(markerText)) > 0 {
			markerLine += " — marker names " + strings.TrimSpace(markerText) + ", want release-" + pins.Version
		} else {
			markerLine = "gvisor: no install marker at " + RunscMarkerPath(binDir)
		}
	}
	daemonOK := daemonOffersRunsc(ctx)
	daemonLine := "gvisor: docker daemon offers runsc"
	if !daemonOK {
		daemonLine = "gvisor: docker daemon does not list runsc"
	}

	aligned := versionPinned && markerCurrent && daemonOK
	if aligned {
		return []string{versionLine, markerLine, daemonLine,
				"gvisor: aligned — runsc release-" + pins.Version + " installed and registered"},
			setupStep{name: "gvisor", state: setupVerified}
	}

	stateLines := []string{versionLine, markerLine, daemonLine}
	if check {
		return append(stateLines,
				"gvisor: missing runsc "+pins.Version+" — factory setup would fetch, install and register it with explicit sudo consent"),
			setupStep{name: "gvisor", state: setupAbsent,
				fix: "run: factory setup (consent to the sudo install) — or the manual recipe in the setup output"}
	}

	// The write pass wants privileged state: the explicit consent gate
	// first — the decision is printed either way (#935).
	return gvisorWritePass(ctx, pins, stateLines)
}

// gvisorWritePass is the unaligned write pass. It asks the consent, and
// every branch out of it is a row: a non-granted decision stops with the
// manual recipe (nothing privileged happened), a granted-but-sudo-less
// host stops the same way before the download, and a granted pass runs
// the pipeline and lets the alignment re-assessment speak last. The fix
// is the recipe pointer on every row; the recipe itself is printed as
// detail lines above it.
func gvisorWritePass(ctx context.Context, pins RunscPins, stateLines []string) ([]string, setupStep) {
	binDir, daemonJSON := gvisorBinDir(), gvisorDaemonJSON()
	askLines, decision := gvisorAskConsent(pins, binDir, daemonJSON)
	lines := append(stateLines, askLines...)
	row := setupStep{name: "gvisor", state: setupActionRequired,
		fix: "run the manual recipe printed above, or grant the sudo consent and re-run: factory setup"}
	if decision != gvisorConsentGranted {
		return append(lines, gvisorManualRecipe(pins, binDir, daemonJSON)...), row
	}
	// The escalation must exist before anything is downloaded: a
	// consent without sudo is a loud, empty-handed stop.
	if os.Getuid() != 0 && !gvisorSudoOnPath() {
		lines = append(lines,
			"gvisor: sudo consent granted, but the escalation is "+string(gvisorConsentNoSudo)+" — sudo is not on PATH; nothing elevated, nothing written")
		return append(lines, gvisorManualRecipe(pins, binDir, daemonJSON)...), row
	}
	provisionLines, failed := gvisorProvision(ctx, pins, binDir, daemonJSON)
	lines = append(lines, provisionLines...)
	if failed {
		return append(lines, gvisorManualRecipe(pins, binDir, daemonJSON)...), row
	}
	// The pipeline finished; the stage believes only a fresh assessment
	// of the same three anchors it checked on entry.
	_, versionPinned := runscReportsPinned(ctx, binDir, pins.Version)
	_, markerCurrent := runscMarkerCurrent(binDir, pins.Version)
	daemonOK := daemonOffersRunsc(ctx)
	if versionPinned && markerCurrent && daemonOK {
		lines = append(lines, "gvisor: aligned — runsc release-"+pins.Version+" installed and registered")
		return lines, setupStep{name: "gvisor", state: setupVerified}
	}
	lines = append(lines,
		"gvisor: the install ran, but the state did not settle — check "+binDir+" and "+daemonJSON)
	return lines, row
}

// gvisorAskConsent runs the consent gate for the privileged writes and
// returns the decision with the lines that report it: with a terminal
// (and no FACTORY_SETUP_NO_PROMPTS) it asks a yes/no and prints granted
// or refused; a non-interactive host reports the silent decision. It
// only reads and prompts — nothing is written here.
func gvisorAskConsent(pins RunscPins, binDir, daemonJSON string) ([]string, gvisorConsent) {
	if !setupPromptsAllowed() {
		return []string{
			fmt.Sprintf("gvisor: sudo consent %s — no TTY (or %s set); nothing written", gvisorConsentSilent, noPromptsEnv),
		}, gvisorConsentSilent
	}
	// #976: the question head runs hot; the version and the two paths
	// stay plain — styling never frames a path.
	fmt.Fprint(setupPromptOut, theme.Working(setupHUD, "install runsc")+
		fmt.Sprintf(" %s into %s and %s via sudo? (y/N): ",
			pins.Version, binDir, daemonJSON))
	askLines := []string{
		fmt.Sprintf("gvisor: sudo consent %s (install runsc %s)", gvisorConsentAsked, pins.Version),
	}
	answer, err := readPromptLine(setupStdin)
	if err != nil {
		return append(askLines,
			fmt.Sprintf("gvisor: sudo consent %s — reading the answer failed: %v, nothing written", gvisorConsentRefused, err)), gvisorConsentRefused
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return append(askLines,
			fmt.Sprintf("gvisor: sudo consent %s — proceeding with the install", gvisorConsentGranted)), gvisorConsentGranted
	default:
		return append(askLines,
			fmt.Sprintf("gvisor: sudo consent %s — nothing written", gvisorConsentRefused)), gvisorConsentRefused
	}
}

// execLookPath is exec.LookPath for the consent gate; a var seam so the
// sudo-less refusal is testable without a scrubbed PATH.
var execLookPath = exec.LookPath

// gvisorSudoOnPath reports whether the escalation exists — the consent
// gate's sudo preflight, run before anything is downloaded.
var gvisorSudoOnPath = func() bool {
	_, err := execLookPath("sudo")
	return err == nil
}

// gvisorProvision carries gvisor.sh's whole install across, step for
// step and string for string: staging, download, sha512 verify,
// extraction, the privileged installs (sudo-prefixed when not root, the
// script's `${SUDO[@]}`), the gvisor-bin/ companions, the daemon.json
// create-or-merge with the existing keys preserved, the install marker
// — only after binaries, companions and registration all settle, so a
// run failing anywhere above leaves no certificate behind — the restart
// guard and the five-try probe. Every failure stops the pipeline and
// returns its loud line(s) with failed set; !failed means the pipeline
// completed and the caller re-assesses the alignment.
func gvisorProvision(ctx context.Context, pins RunscPins, binDir, daemonJSON string) ([]string, bool) {
	sudo := gvisorSudoPrefix()
	tmp, err := os.MkdirTemp("", "factory-gvisor")
	if err != nil {
		return []string{"gvisor: staging the gvisor tarball failed: " + err.Error()}, true
	}
	defer os.RemoveAll(tmp)

	url := RunscReleaseURL(pins.Version)
	tarPath := filepath.Join(tmp, "gvisor.tar.bz2")
	if err := gvisorFetch(ctx, url, tarPath); err != nil {
		return []string{"gvisor: fetching " + url + " failed: " + err.Error()}, true
	}
	sum, err := gvisorSHA512(tarPath)
	if err != nil {
		return []string{"gvisor: reading " + tarPath + " failed: " + err.Error()}, true
	}
	if !strings.EqualFold(strings.TrimSpace(sum), strings.TrimSpace(pins.Sha512)) {
		return []string{fmt.Sprintf("gvisor: sha512 mismatch for %s; expected %s, got %s", url, pins.Sha512, sum)}, true
	}
	lines := []string{"gvisor: fetched " + url + " and verified its sha512 against versions.env"}

	if err := gvisorUntar(tarPath, tmp); err != nil {
		return append(lines, "gvisor: extracting the tarball failed: "+err.Error()), true
	}
	runscPath := filepath.Join(tmp, "runsc")
	if _, err := os.Stat(runscPath); err != nil {
		return append(lines, "gvisor: tarball does not contain the runsc binary"), true
	}
	shimPath := filepath.Join(tmp, "containerd-shim-runsc-v1")
	if _, err := os.Stat(shimPath); err != nil {
		return append(lines, "gvisor: tarball does not contain containerd-shim-runsc-v1"), true
	}

	if err := gvisorPrivRun(ctx, sudo, "mkdir", "-p", binDir); err != nil {
		return append(lines, "gvisor: preparing "+binDir+" failed: "+err.Error()), true
	}
	for _, binary := range [][2]string{
		{runscPath, runscBinPath(binDir)},
		{shimPath, filepath.Join(binDir, "containerd-shim-runsc-v1")},
	} {
		if err := gvisorPrivRun(ctx, sudo, "install", "-m", "0755", binary[0], binary[1]); err != nil {
			return append(lines, "gvisor: installing "+binary[1]+" failed: "+err.Error()), true
		}
	}
	lines = append(lines, "gvisor: installed runsc + containerd-shim-runsc-v1 (release-"+pins.Version+") to "+binDir)

	companions := filepath.Join(tmp, "gvisor-bin")
	if info, err := os.Stat(companions); err == nil && info.IsDir() {
		entries, readErr := os.ReadDir(companions)
		if readErr != nil {
			return append(lines, "gvisor: listing gvisor-bin/ companions failed: "+readErr.Error()), true
		}
		if err := gvisorPrivRun(ctx, sudo, "mkdir", "-p", filepath.Join(binDir, "gvisor-bin")); err != nil {
			return append(lines, "gvisor: preparing "+binDir+"/gvisor-bin failed: "+err.Error()), true
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			if err := gvisorPrivRun(ctx, sudo, "install", "-m", "0755",
				filepath.Join(companions, entry.Name()), filepath.Join(binDir, "gvisor-bin", entry.Name())); err != nil {
				return append(lines, "gvisor: installing "+entry.Name()+" failed: "+err.Error()), true
			}
		}
		lines = append(lines, "gvisor: installed gvisor-bin/ companions to "+binDir+"/gvisor-bin")
	}

	// The runtime registration: create or merge into daemon.json, the
	// keys not runsc's preserved. The shell relies on jq; the stage
	// parses and re-renders with encoding/json.
	mergeLines, changed, mergeStep := gvisorMergeDaemonJSON(ctx, sudo, tmp, runscBinPath(binDir), daemonJSON)
	if mergeStep != "" {
		return append(lines, mergeLines...), true
	}
	lines = append(lines, mergeLines...)
	// The marker lands only here — binaries, companions and
	// registration all settled — so the redo-on-next-run guarantee
	// holds (gvisor.sh's comment above its marker write).
	if err := gvisorPrivWrite(ctx, sudo, tmp, RunscMarkerPath(binDir),
		[]byte("release-"+pins.Version+"\n"), 0o644); err != nil {
		return append(lines, "gvisor: writing the install marker failed: "+err.Error()), true
	}

	// The restart guard: restart when the merge changed something or
	// the daemon does not offer runsc yet, and never under running
	// containers.
	needsRestart := changed || !daemonOffersRunsc(ctx)
	if !needsRestart {
		lines = append(lines, "gvisor: docker daemon already offers runsc")
		return lines, false
	}
	psOut, _, psErr := DockerRun(ctx, "ps", "-q")
	if psErr == nil && strings.TrimSpace(psOut) != "" && os.Getenv("FORCE_GVISOR_RESTART") != "1" {
		lines = append(lines,
			"gvisor: docker daemon carries running containers; skipping the restart",
			"gvisor: drain them (or export FORCE_GVISOR_RESTART=1), then re-run to activate runsc")
		return lines, false
	}
	if err := gvisorPrivRun(ctx, sudo, "systemctl", "restart", "docker"); err != nil {
		return append(lines, "gvisor: restarting docker failed: "+err.Error()), true
	}
	lines = append(lines, "gvisor: restarted docker to activate the runsc runtime")

	for try := 1; try <= runscProbeTries; try++ {
		if daemonOffersRunsc(ctx) {
			lines = append(lines, "gvisor: docker daemon now offers runsc")
			return lines, false
		}
		if try != runscProbeTries {
			select {
			case <-ctx.Done():
				return append(lines, "gvisor: the runsc probe gave up: "+ctx.Err().Error()), true
			case <-time.After(runscProbeInterval):
			}
		}
	}
	return append(lines,
		"gvisor: docker info does not list runsc after the restart; check "+daemonJSON), true
}

// gvisorSudoPrefix is the privileged-command prefix — gvisor.sh's
// `${SUDO[@]}`: root needs none, everyone else pays the sudo.
func gvisorSudoPrefix() []string {
	if os.Getuid() == 0 {
		return nil
	}
	return []string{"sudo"}
}

// gvisorPrivRun runs one privileged command with sudo prefixed when the
// pass is not root; the failure line quotes the argv and the command's
// stream so the report keeps the receipt.
func gvisorPrivRun(ctx context.Context, sudo []string, args ...string) error {
	argv := append(append([]string{}, sudo...), args...)
	out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s failed: %v: %s", strings.Join(argv, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// gvisorPrivWrite lands content at dest on the elevated side: staged
// into the pass's temp dir (plain user-writable writes) and installed
// with sudo when not root. An existing dest keeps its mode — the way
// the shell's sudo tee truncates in place — a new one takes fallback.
func gvisorPrivWrite(ctx context.Context, sudo []string, staging string, dest string, data []byte, fallbackMode os.FileMode) error {
	staged := filepath.Join(staging, "land-"+filepath.Base(dest))
	mode := fallbackMode
	if info, err := os.Stat(dest); err == nil && !info.IsDir() {
		mode = info.Mode().Perm()
	}
	if err := os.WriteFile(staged, data, 0o644); err != nil {
		return err
	}
	return gvisorPrivRun(ctx, sudo, "install", "-m", fmt.Sprintf("%04o", mode), staged, dest)
}

// gvisorFetch downloads url into dest, streaming to disk — curl
// -fsSL -o.
func gvisorFetch(ctx context.Context, url, dest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", res.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(f, res.Body)
	return err
}

// gvisorSHA512 is a file's sha512 hex digest — sha512sum's output shape.
func gvisorSHA512(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha512.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// gvisorUntar extracts a bzip2-compressed tarball into dir — tar -xjf.
// Members outside dir are refused; anything that is not a regular file
// or a directory fails the extract (the fixture's tarballs carry plain
// trees).
func gvisorUntar(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	root := filepath.Clean(dir)
	prefix := root + string(filepath.Separator)
	tr := tar.NewReader(bzip2.NewReader(f))
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		target := filepath.Join(root, hdr.Name)
		if !strings.HasPrefix(target+string(filepath.Separator), prefix) {
			return fmt.Errorf("member %s escapes %s", hdr.Name, dir)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, hdr.FileInfo().Mode()); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, hdr.FileInfo().Mode())
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if closeErr := out.Close(); err == nil {
				err = closeErr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("member %s is not a regular file", hdr.Name)
		}
	}
}

// gvisorMergeDaemonJSON creates or merges the runsc runtime into the
// docker daemon config. The merge writes through json with the
// existing keys preserved (the shell's jq --arg path ... pipeline); an
// already-equal runsc entry means no write and no restart trigger.
// The returned strings are the section's loud lines; a non-empty third
// return carries the reason the pass stopped.
func gvisorMergeDaemonJSON(ctx context.Context, sudo []string, staging, runscBin, daemonJSON string) (lines []string, changed bool, failed string) {
	data, err := os.ReadFile(daemonJSON)
	if os.IsNotExist(err) {
		lines = append(lines, "gvisor: creating "+daemonJSON+" with the runsc runtime")
		if err := gvisorPrivRun(ctx, sudo, "mkdir", "-p", filepath.Dir(daemonJSON)); err != nil {
			return lines, false, "mkdir " + filepath.Dir(daemonJSON) + ": " + err.Error()
		}
		if err := gvisorPrivWrite(ctx, sudo, staging, daemonJSON,
			[]byte(fmt.Sprintf("{\n  \"runtimes\": {\n    \"runsc\": {\n      \"path\": %q\n    }\n  }\n}\n", runscBin)), 0o644); err != nil {
			return lines, false, "creating " + daemonJSON + ": " + err.Error()
		}
		return lines, true, ""
	}
	if err != nil {
		return []string{"gvisor: cannot read " + daemonJSON + ": " + err.Error()}, false,
			"cannot read " + daemonJSON
	}

	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		return []string{"gvisor: " + daemonJSON + " is not valid JSON; fix or remove it, then re-run"}, false,
			"invalid JSON in " + daemonJSON
	}
	runtimes, ok := doc["runtimes"].(map[string]any)
	if !ok {
		return []string{"gvisor: " + daemonJSON + " has no runtimes object to merge the runsc runtime into"}, false,
			"no runtimes object in " + daemonJSON
	}
	entry, ok := runtimes["runsc"].(map[string]any)
	already := ok && len(entry) == 1 && entry["path"] == runscBin
	if already {
		return []string{"gvisor: runsc runtime already registered in " + daemonJSON}, false, ""
	}
	runtimes["runsc"] = map[string]any{"path": runscBin}
	merged, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return []string{"gvisor: rendering the merged " + daemonJSON + " failed: " + err.Error()}, false,
			"rendering the merged " + daemonJSON
	}
	merged = append(merged, '\n')
	if err := gvisorPrivWrite(ctx, sudo, staging, daemonJSON, merged, 0o644); err != nil {
		return []string{"gvisor: writing the merged " + daemonJSON + " failed: " + err.Error()}, false,
			"writing " + daemonJSON
	}
	return []string{"gvisor: registered runsc runtime in " + daemonJSON}, true, ""
}
