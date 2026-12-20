package queue

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Host-CLI provisioning stage (#934): `factory setup` provisions the two
// CLIs the drain path requires — opencode and gh — at the versions.env
// pins, replacing the unverified `curl … | bash` leg setup-wsl2.sh ran.
// Every download is checksum-verified against a pin before it is
// extracted, and nothing is installed with elevated rights (the target
// is ~/.local/bin).
//
// The pins below mirror versions.env (that file comments the provenance
// of every sha256, sourced from the releases' GitHub-computed digest
// fields). They are duplicated in Go on purpose: a binary-only host
// never reads versions.env from disk, so these constants are the only
// guarantee the provisioner has; TestProvisionPinsMatchVersionsEnv pins
// the two copies together. Bump the pins in versions.env first, then
// here — the sync test fails the next `go test ./internal/queue` until
// both move.
const (
	pinsOpencodeVersion   = "2.6.5"
	pinsOpencodeSha256X64 = "cf5c94301005eb2691aa526a1fb5f2295ad87cea960b8c10af1efa3e0857c668"
	pinsOpencodeSha256Arm = "4e0eff937a94ea45a354ad91b8de361893e339b6dd8ee75551f2f4ced71bcb00"
	pinsGhVersion         = "2.108.0"
	pinsGhSha256Amd64     = "09e70fd99387e52be0194131aafbac111d3404970ccc0a936f77654bba5f691e"
	pinsGhSha256Arm64     = "46bb1b078dc84ce817b6a14dc1eeb3e1d7c7e6c16f61a84b73ed8a2f4466df02"

	pinsOpencodeReleases = "https://github.com/anomalyco/opencode/releases"
	pinsGhReleases       = "https://github.com/cli/cli/releases"
	pinsOpencodeTarball  = "https://github.com/anomalyco/opencode/releases/download/v%s/%s"
	pinsGhTarball        = "https://github.com/cli/cli/releases/download/v%s/%s"
)

// cliAsset is one pinned release tarball: the asset name inside the
// release and the sha256 its bytes must hash to before extraction.
type cliAsset struct {
	tarGz string
	sha   string
}

// cliSighting is what the host says about one CLI's current install:
// the resolved PATH entry (empty means absent) and the version it
// reports (empty with a path means an unparseable install).
type cliSighting struct {
	path string
	ver  string
}

// cliTarget pins one CLI: the version to install, the oldest version
// the drain path accepts from an unmanaged copy (the pin itself for
// opencode, the gh artifact minimum for gh), the pinned download per
// linux GOARCH, and how to see the CLI as the drain path will resolve
// it. resolve is a hook so tests can inject sightings without a real
// probe.
type cliTarget struct {
	name     string
	version  string
	floor    string
	assets   map[string]cliAsset // GOARCH → asset (linux only, #713 scope)
	tarball  string              // https… template taking (version, asset)
	releases string              // human-facing releases page for manual fixes
	resolve  func() cliSighting
}

// provisionTargets is the pinned inventory the stage provisions, in the
// order the pass reports them: opencode first, gh second — the later
// setup stages (the gh prereq check, the App stage) only need gh.
func provisionTargets() []cliTarget {
	return []cliTarget{
		{
			name:    "opencode",
			version: pinsOpencodeVersion,
			floor:   pinsOpencodeVersion,
			assets: map[string]cliAsset{
				"amd64": {tarGz: "opencode-linux-x64.tar.gz", sha: pinsOpencodeSha256X64},
				"arm64": {tarGz: "opencode-linux-arm64.tar.gz", sha: pinsOpencodeSha256Arm},
			},
			tarball:  pinsOpencodeTarball,
			releases: pinsOpencodeReleases,
			resolve:  opencodeSighting,
		},
		{
			name:    "gh",
			version: pinsGhVersion,
			floor:   ghArtifactMin,
			assets: map[string]cliAsset{
				"amd64": {tarGz: "gh_" + pinsGhVersion + "_linux_amd64.tar.gz", sha: pinsGhSha256Amd64},
				"arm64": {tarGz: "gh_" + pinsGhVersion + "_linux_arm64.tar.gz", sha: pinsGhSha256Arm64},
			},
			tarball:  pinsGhTarball,
			releases: pinsGhReleases,
			resolve:  ghSighting,
		},
	}
}

// semverRe is opencode's version probe: the first x.y.z on the first
// `opencode --version` line, the convention setup-wsl2.sh:150 used.
var semverRe = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)

// opencodeSighting resolves opencode the way the drain path will and
// reads the version the probe reports. An unparseable probe reads as an
// unknown version, not an absence — the install is there, just
// unverifiable.
func opencodeSighting() cliSighting {
	p := resolvePath("opencode")
	if p == "" {
		return cliSighting{}
	}
	out, _ := runOutEnv(os.Environ(), "opencode", "--version")
	first, _, _ := strings.Cut(out, "\n")
	return cliSighting{path: p, ver: semverRe.FindString(strings.TrimSpace(first))}
}

// ghSighting mirrors it for gh: ghVersion is the version reader the
// prereq checks already use, and it returns "" when gh is absent or
// reports nothing parseable.
func ghSighting() cliSighting {
	p := resolvePath("gh")
	if p == "" {
		return cliSighting{}
	}
	return cliSighting{path: p, ver: ghVersion()}
}

// resolvePath resolves a CLI name through PATH the way the drain path
// will, empty when the binary is not there.
func resolvePath(name string) string {
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return p
}

// fetcher downloads one URL and returns a stream of its bytes; the
// default transport is plain HTTP(S) against the pinned release URL,
// tests swap in a stub so a suite never touches the network.
type fetcher func(url string) (io.ReadCloser, error)

func httpFetch(url string) (io.ReadCloser, error) {
	resp, err := http.Get(url)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return resp.Body, nil
}

// localBinDir is the sudo-less install target: $HOME/.local/bin, the
// place the old setup-wsl2.sh leg already left binaries.
func localBinDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("cannot locate the home directory (HOME unset)")
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// cliOutcome is what one target's leg produced: its piece of the stage
// detail line, the report row keyed by the CLI's own name, and whether
// the pass must not continue past the CLIs. Only a gh leg stops: the
// later stages (the gh prereq check, the App stage) resolve gh, while
// nothing after the CLIs needs opencode until the first drain.
type cliOutcome struct {
	line string
	row  setupStep
	stop bool
	// installed marks a pass that put a fresh binary into binDir: the
	// stage only then makes sure PATH can resolve what it just placed.
	installed bool
}

// provisionCLIStage is the first setup stage (#934): on a fresh host
// there is no gh yet, so every later stage — the gh prereq check, the
// GitHub App stage, the label work — depends on this one having run.
// It prints one detail line and one report row per CLI, and stop marks
// a pass that must not continue past the CLIs: a hard gh install
// failure, a refused unmanaged copy, or — in --check, which never
// downloads or writes — a gh this pass cannot use. In --check the
// stage is report-only: it reports what the pass would do per CLI.
func provisionCLIStage(targets []cliTarget, check bool, fetch fetcher) (string, []setupStep, bool) {
	binDir, err := localBinDir()
	if err != nil {
		line := "clis: " + err.Error() + " — export HOME, then re-run: factory setup"
		return line, []setupStep{
			{name: "clis", state: setupActionRequired, fix: "export HOME to the user's home, then re-run: factory setup"},
		}, true
	}
	var (
		parts     []string
		rows      []setupStep
		stop      bool
		pathFixed bool
	)
	for _, t := range targets {
		out := provisionOne(t, check, binDir, fetch)
		parts = append(parts, out.line)
		rows = append(rows, out.row)
		stop = stop || out.stop
		if out.installed && !pathFixed {
			// The pass (and every probe below) must resolve a CLI it
			// just put in binDir even when PATH predates the install.
			if ensureLocalBinOnPath(binDir) {
				parts = append(parts, "note: added "+binDir+" to this pass's PATH — add it to your shell PATH for future runs")
			}
			pathFixed = true
		}
	}
	return "clis: " + strings.Join(parts, "; "), rows, stop
}

// provisionOne classifies one target's current sighting and produces
// its leg of the stage. The report row is derived explicitly here per
// target — never by matching the joined detail line — so a wording
// change cannot reflow the verdicts.
func provisionOne(t cliTarget, check bool, binDir string, fetch fetcher) cliOutcome {
	s := t.resolve()
	here := s.path != "" && filepath.Dir(s.path) == binDir
	pinnable := runtime.GOOS == "linux" && t.assets[archKey()].tarGz != ""
	switch {
	case s.path == "": // absent: install, or plan the install
		if check {
			if !pinnable {
				return cliOutcome{
					line: fmt.Sprintf("%s absent on %s/%s — no pinned download, install it from %s", t.name, runtime.GOOS, archKey(), t.releases),
					row:  setupStep{name: t.name, state: setupActionRequired, fix: fmt.Sprintf("install %s from %s, then re-run: factory setup", t.name, t.releases)},
					stop: t.name == "gh",
				}
			}
			return cliOutcome{
				line: t.name + " absent — would install " + t.version + " into " + binDir,
				row:  setupStep{name: t.name, state: setupAbsent, fix: "install the pinned " + t.version + " — run: factory setup"},
				stop: t.name == "gh",
			}
		}
		msg, fix, failed := provisionInstall(t, "", binDir, fetch)
		row := setupStep{name: t.name, state: setupCreated}
		if failed {
			row = setupStep{name: t.name, state: setupActionRequired, fix: fix}
		}
		return cliOutcome{line: msg, row: row, stop: failed && t.name == "gh", installed: !failed}

	case s.ver == t.version: // at the pin: nothing to do, either mode
		return cliOutcome{
			line: t.name + " " + s.ver + " at " + s.path + " — ok",
			row:  setupStep{name: t.name, state: setupVerified},
		}

	case here && versionBefore(t.version, s.ver): // managed strictly newer than the pin: keep, never downgrade
		return cliOutcome{
			line: t.name + " " + s.ver + " at " + s.path + " is newer than the pinned " + t.version + " — keeping it",
			row:  setupStep{name: t.name, state: setupVerified},
		}

	case here: // managed copy not at the pin: upgrade in place, or plan the upgrade
		from := orUnknown(s.ver)
		if check {
			row := setupStep{name: t.name, state: setupActionRequired,
				fix: "upgrade " + from + " → " + t.version + " — run: factory setup"}
			if !versionBefore(s.ver, t.floor) {
				// At/above the accepted floor: the host works as is, the
				// pin is only a plan — the pass may continue past this.
				row.state = setupPresent
				row.fix = ""
				return cliOutcome{
					line: t.name + " " + from + " at " + s.path + " — would upgrade to the pinned " + t.version,
					row:  row,
				}
			}
			return cliOutcome{
				line: t.name + " " + from + " at " + s.path + " is older than the " + t.floor + " floor — would upgrade to the pinned " + t.version,
				row:  row,
				stop: t.name == "gh",
			}
		}
		msg, fix, failed := provisionInstall(t, s.ver, binDir, fetch)
		row := setupStep{name: t.name, state: setupCreated}
		if failed {
			row = setupStep{name: t.name, state: setupActionRequired, fix: fix}
		}
		return cliOutcome{line: msg, row: row, stop: failed && t.name == "gh", installed: !failed}

	case !versionBefore(s.ver, t.floor): // unmanaged at/above the floor: keep, never touch
		return cliOutcome{
			line: fmt.Sprintf("%s %s at %s — outside %s and at/above the %s floor, kept", t.name, orUnknown(s.ver), s.path, binDir, t.floor),
			row:  setupStep{name: t.name, state: setupVerified},
		}

	default: // unmanaged copy below the floor: refuse, never touch a binary we do not own
		asset := t.assets[archKey()]
		tarURL := fmt.Sprintf(t.tarball, t.version, asset.tarGz)
		from := orUnknown(s.ver)
		return cliOutcome{
			line: fmt.Sprintf("%s %s at %s is older than the %s floor and outside %s — upgrade it yourself, or download %s (sha256 %s), put its %s binary in %s",
				t.name, from, s.path, t.floor, binDir, tarURL, asset.sha, t.name, binDir),
			row: setupStep{name: t.name, state: setupActionRequired,
				fix: fmt.Sprintf("install the pinned %s into %s (download %s, sha256 %s), then re-run: factory setup", t.version, binDir, tarURL, asset.sha)},
			stop: t.name == "gh",
		}
	}
}

// archKey is the GOARCH the pinned downloads are keyed by; the stage
// provisions for the machine it runs on.
func archKey() string { return runtime.GOARCH }

func orUnknown(ver string) string {
	if ver == "" {
		return "unknown"
	}
	return ver
}

// provisionInstall downloads the pinned release tarball, verifies its
// sha256 against the pin while the bytes stream to a temp file on the
// target filesystem, and only then renames the extracted binary into
// place — a checksum failure leaves nothing behind, and a matching
// download never sits half-installed. The extraction rule is
// layout-agnostic: the first regular entry whose base name is the CLI
// name, so a repackaged tarball layout keeps working until the pin
// itself can be re-pinned (the pin's tests pin the layout).
//
// On failure it returns (finding, row-fix, true); on success (line,
// "", false).
func provisionInstall(t cliTarget, fromVer, binDir string, fetch fetcher) (string, string, bool) {
	if fetch == nil {
		fetch = httpFetch
	}
	if runtime.GOOS != "linux" || t.assets[archKey()].tarGz == "" {
		return fmt.Sprintf("%s: cannot provision on %s/%s — no pinned download; install %s from %s",
				t.name, runtime.GOOS, archKey(), t.name, t.releases),
			fmt.Sprintf("install %s on this %s/%s host by hand (see the clis finding), then re-run: factory setup", t.name, runtime.GOOS, archKey()),
			true
	}
	asset := t.assets[archKey()]
	url := fmt.Sprintf(t.tarball, t.version, asset.tarGz)
	body, err := fetch(url)
	if err != nil {
		return fmt.Sprintf("%s: download of %s failed (%v), nothing was installed", t.name, url, err),
			fmt.Sprintf("download %s manually, verify its sha256 is %s, and put the binary in %s, then re-run: factory setup", url, asset.sha, binDir),
			true
	}
	defer body.Close()

	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return fmt.Sprintf("%s: cannot create %s (%v)", t.name, binDir, err),
			fmt.Sprintf("make %s writable (see the clis finding), then re-run: factory setup", binDir),
			true
	}
	tmp, err := os.CreateTemp(binDir, ".provision-"+t.name+"-*")
	if err != nil {
		return fmt.Sprintf("%s: cannot write a temp file in %s (%v)", t.name, binDir, err),
			fmt.Sprintf("free up space in %s (see the clis finding), then re-run: factory setup", binDir),
			true
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed into place

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), body); err != nil {
		tmp.Close()
		return fmt.Sprintf("%s: reading %s failed (%v), nothing was installed", t.name, url, err),
			fmt.Sprintf("download %s manually, verify its sha256 is %s, and put the binary in %s, then re-run: factory setup", url, asset.sha, binDir),
			true
	}
	if err := tmp.Close(); err != nil {
		return fmt.Sprintf("%s: cannot store the download in %s (%v)", t.name, binDir, err),
			fmt.Sprintf("free up space in %s (see the clis finding), then re-run: factory setup", binDir),
			true
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); got != asset.sha {
		return fmt.Sprintf("%s: checksum mismatch for %s: expected %s, got %s — nothing was installed; download the tarball manually, verify the sha256 against the pin, and put its %s binary in %s",
				t.name, url, asset.sha, got, t.name, binDir),
			fmt.Sprintf("download %s by hand, verify its sha256 is %s, put the binary in %s, then re-run: factory setup", url, asset.sha, binDir),
			true
	}
	bin, err := extractSingle(tmpName, t.name)
	if err != nil {
		return fmt.Sprintf("%s: %v", t.name, err),
			fmt.Sprintf("extract the %s binary from %s by hand (its sha256 verified against the pin), put it in %s, then re-run: factory setup", t.name, url, binDir),
			true
	}
	if err := os.Chmod(bin, 0o755); err != nil {
		return fmt.Sprintf("%s: cannot chmod the extracted binary (%v)", t.name, err),
			fmt.Sprintf("extract the %s binary from %s by hand, put it in %s, then re-run: factory setup", t.name, url, binDir),
			true
	}
	if err := os.Rename(bin, filepath.Join(binDir, t.name)); err != nil {
		return fmt.Sprintf("%s: cannot move the extracted binary into %s (%v)", t.name, binDir, err),
			fmt.Sprintf("move the extracted %s binary into %s by hand, then re-run: factory setup", t.name, binDir),
			true
	}
	if fromVer != "" {
		return t.name + " upgraded " + fromVer + " → " + t.version + " at " + binDir, "", false
	}
	return t.name + " " + t.version + " installed at " + binDir, "", false
}

// extractSingle reads the (already checksum-verified) tar.gz and
// returns the path of the first regular entry whose base name is want,
// extracted next to the tarball. Entries are never written at their
// archived name, so a hostile path inside the tarball cannot escape
// the temp dir.
func extractSingle(tarball, want string) (string, error) {
	gz, err := os.Open(tarball)
	if err != nil {
		return "", fmt.Errorf("cannot reopen the verified download %s (%v)", tarball, err)
	}
	defer gz.Close()
	zr, err := gzip.NewReader(gz)
	if err != nil {
		return "", fmt.Errorf("cannot gunzip the verified download %s (%v)", tarball, err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return "", fmt.Errorf("the tarball holds no %s binary — its layout changed; re-pin the stage's extraction", want)
		}
		if err != nil {
			return "", fmt.Errorf("cannot read the tarball (%v)", err)
		}
		if hdr.Typeflag != tar.TypeReg || filepath.Base(hdr.Name) != want {
			continue
		}
		out, err := os.CreateTemp(filepath.Dir(tarball), ".extract-"+want+"-*")
		if err != nil {
			return "", fmt.Errorf("cannot write the extracted %s (%v)", want, err)
		}
		name := out.Name()
		if _, err := io.Copy(out, tr); err != nil {
			out.Close()
			os.Remove(name)
			return "", fmt.Errorf("cannot extract %s from the tarball (%v)", hdr.Name, err)
		}
		out.Close()
		return name, nil
	}
}

// ensureLocalBinOnPath puts the install target on this pass's PATH when
// it was not there yet — without it, a pass whose PATH predates the
// install (or a fresh host with no ~/.local/bin entry) could not
// resolve the gh the later stages spawn. It reports whether it changed
// the env, so the caller prints the shell-PATH note exactly once.
func ensureLocalBinOnPath(binDir string) bool {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == binDir {
			return false
		}
	}
	_ = os.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return true
}
