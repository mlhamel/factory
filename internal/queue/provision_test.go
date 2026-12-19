package queue

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	provFakeTarball  = "https://releases.invalid/%s/%s"
	provFakeReleases = "https://releases.invalid"
)

// provAbsent is the sighting of a host without the CLI.
func provAbsent() cliSighting { return cliSighting{} }

// provSighted sights an install at the resolved path: the test's fake
// path is what filepath.Dir compares against binDir, so callers pass
// the same binDir they give the leg.
func provSighted(binDir, name, ver string) cliSighting {
	return cliSighting{path: filepath.Join(binDir, name), ver: ver}
}

// provUnmanaged sights an install the target dir does not own.
func provUnmanaged(dir, ver string) cliSighting {
	return cliSighting{path: filepath.Join(dir, "opencode"), ver: ver}
}

// provFixture packs entries (archive name → content) into a tar.gz in
// memory: the suite's stand-in for a release tarball, hashed in-test
// for the sha256 pin — no network, no real release bytes.
func provFixture(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		content := entries[name]
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     0o755,
			Size:     int64(len(content)),
		}); err != nil {
			t.Fatalf("tarball %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("tarball %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	if err := gw.Close(); err != nil {
		t.Fatalf("close gzip: %v", err)
	}
	return buf.Bytes()
}

// provSha is the sha256 of fixture bytes: the pin an asset carries.
func provSha(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// provTarget builds a cliTarget pinned for this GOARCH. Behavior tests
// use invented versions and digests, never the real pins.
func provTarget(name, ver, floor string, resolve func() cliSighting, tarGz, sha string) cliTarget {
	return cliTarget{
		name:     name,
		version:  ver,
		floor:    floor,
		assets:   map[string]cliAsset{archKey(): {tarGz: tarGz, sha: sha}},
		tarball:  provFakeTarball,
		releases: provFakeReleases,
		resolve:  resolve,
	}
}

// provFetch answers one URL with fixture bytes and counts its calls.
func provFetch(t *testing.T, want map[string][]byte, calls *int) fetcher {
	t.Helper()
	return func(url string) (io.ReadCloser, error) {
		*calls++
		body, ok := want[url]
		if !ok {
			t.Errorf("fetch %q: not in the served map", url)
			return nil, fmt.Errorf("no fixture for %s", url)
		}
		return io.NopCloser(bytes.NewReader(body)), nil
	}
}

// provNeverFetch fails the test if the leg ever downloads — the
// assertion behind "at the pin it is a no-op" and
// "--check downloads nothing".
func provNeverFetch(t *testing.T) fetcher {
	t.Helper()
	return func(url string) (io.ReadCloser, error) {
		t.Errorf("fetch must never run, got %q", url)
		return nil, errors.New("must not fetch")
	}
}

// provFailFetch fails the download with a network-shaped error at the
// right URL — the "cannot reach the release" leg.
func provFailFetch(t *testing.T, wantURL string, calls *int) fetcher {
	t.Helper()
	return func(url string) (io.ReadCloser, error) {
		*calls++
		if url != wantURL {
			t.Errorf("fetch %q, want %q", url, wantURL)
		}
		return nil, errors.New("dial: unreachable")
	}
}

// provBareHome redirects HOME to a fresh dir and returns the install
// target, so the suite never writes a real ~/.local/bin.
func provBareHome(t *testing.T) (home, binDir string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	return home, filepath.Join(home, ".local", "bin")
}

// TestProvisionPinsMatchVersionsEnv pins the Go consts to the
// shell-side pins: versions.env is the single source operators bump,
// this package mirrors it, and the test fails the next suite until
// both copies move together.
func TestProvisionPinsMatchVersionsEnv(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "versions.env"))
	if err != nil {
		t.Fatalf("read versions.env: %v", err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		rest, ok := strings.CutPrefix(line, "export ")
		if !ok {
			continue
		}
		key, rest, ok := strings.Cut(rest, "=")
		if !ok {
			continue
		}
		// export KEY="${KEY:-value}"
		inner, ok := strings.CutPrefix(rest, `"${`)
		if !ok {
			continue
		}
		inner = strings.TrimSuffix(inner, `}"`)
		name, val, ok := strings.Cut(inner, ":-")
		if !ok || name != key {
			continue
		}
		got[key] = val
	}
	pairs := map[string]string{
		"OPENCODE_VERSION":      pinsOpencodeVersion,
		"OPENCODE_SHA256_X64":   pinsOpencodeSha256X64,
		"OPENCODE_SHA256_ARM64": pinsOpencodeSha256Arm,
		"GH_VERSION":            pinsGhVersion,
		"GH_SHA256_AMD64":       pinsGhSha256Amd64,
		"GH_SHA256_ARM64":       pinsGhSha256Arm64,
	}
	for key, want := range pairs {
		if got[key] == "" {
			t.Errorf("versions.env lost the %s pin — re-add it next to the provisioner's consts", key)
			continue
		}
		if got[key] != want {
			t.Errorf("%s drifted: versions.env has %s, the provisioner pins %s — bump both together", key, got[key], want)
		}
	}

	// The stage's targets wire the pins the consts describe: opencode
	// pinned at its own pin, gh at the gh pin with the artifact floor
	// the prereq checks accept.
	targets := provisionTargets()
	if len(targets) != 2 || targets[0].name != "opencode" || targets[1].name != "gh" {
		t.Fatalf("provisionTargets = %+v, want [opencode gh]", targets)
	}
	if targets[0].version != pinsOpencodeVersion || targets[0].floor != pinsOpencodeVersion {
		t.Errorf("opencode target pinned %q (floor %q), want %q at both", targets[0].version, targets[0].floor, pinsOpencodeVersion)
	}
	if targets[1].version != pinsGhVersion || targets[1].floor != ghArtifactMin {
		t.Errorf("gh target pinned %q (floor %q), want pin %q / floor %q", targets[1].version, targets[1].floor, pinsGhVersion, ghArtifactMin)
	}
	for _, tg := range targets {
		for _, arch := range []string{"amd64", "arm64"} {
			asset := tg.assets[arch]
			looksHex := len(asset.sha) == 64 && strings.Trim(asset.sha, "0123456789abcdef") == ""
			if asset.tarGz == "" || !looksHex {
				t.Errorf("target %s: %s asset not pinned with a tarball + 64-hex sha256 (asset %+v)", tg.name, arch, asset)
			}
		}
	}
}

// TestProvisionInstallFresh provisions a host without the CLI: the
// fixture must land in binDir under the redirected HOME with the exact
// downloaded bytes, executable, no temp leftovers — found inside a
// nested layout, since the extraction is layout-agnostic.
func TestProvisionInstallFresh(t *testing.T) {
	_, binDir := provBareHome(t)
	body := provFixture(t, map[string]string{
		"README.md":      "release notes",
		"dist/opencode":  "BINARY-BYTES",
		"share/man/docs": "manual",
	})
	url := fmt.Sprintf(provFakeTarball, "2.6.4", "opencode-2.6.4.tar.gz")
	var calls int
	tg := provTarget("opencode", "2.6.4", "2.6.4", provAbsent, "opencode-2.6.4.tar.gz", provSha(body))
	out := provisionOne(tg, false, binDir, provFetch(t, map[string][]byte{url: body}, &calls))

	if calls != 1 {
		t.Fatalf("fetch ran %d times, want 1", calls)
	}
	if out.stop || out.row.state != setupCreated || !out.installed {
		t.Errorf("outcome = %+v, want created + installed + no stop", out)
	}
	if !strings.Contains(out.line, "installed at ") {
		t.Errorf("line %q must announce the install", out.line)
	}
	installed := filepath.Join(binDir, "opencode")
	data, err := os.ReadFile(installed)
	if err != nil {
		t.Fatalf("read the provisioned binary: %v", err)
	}
	if string(data) != "BINARY-BYTES" {
		t.Errorf("provisioned bytes %q, want BINARY-BYTES (the nested layout must yield the right entry)", data)
	}
	if info, err := os.Stat(installed); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("provisioned binary perm %v (%v), want 0755", info.Mode(), err)
	}
	entries, err := os.ReadDir(binDir)
	if err != nil {
		t.Fatalf("read binDir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("binDir holds %d entries, want only the binary (temp files must not leak)", len(entries))
	}
}

// TestProvisionStageFreshSmoke is the fresh-host contract end to end:
// `factory setup` alone provisions both missing CLIs, one row per
// target keyed by its own name, none of them stopping the pass.
func TestProvisionStageFreshSmoke(t *testing.T) {
	_, binDir := provBareHome(t)
	ocBody := provFixture(t, map[string]string{"dist/opencode": "OPENCODE-BYTES"})
	ghBody := provFixture(t, map[string]string{"gh_1.0.0_linux_amd64/bin/gh": "GH-BYTES"})
	urls := map[string][]byte{
		fmt.Sprintf(provFakeTarball, "2.6.4", "opencode-2.6.4.tar.gz"): ocBody,
		fmt.Sprintf(provFakeTarball, "1.0.0", "gh-1.0.0.tar.gz"):       ghBody,
	}
	var calls int
	targets := []cliTarget{
		provTarget("opencode", "2.6.4", "2.6.4", provAbsent, "opencode-2.6.4.tar.gz", provSha(ocBody)),
		provTarget("gh", "1.0.0", "1.0.0", provAbsent, "gh-1.0.0.tar.gz", provSha(ghBody)),
	}
	line, rows, stop := provisionCLIStage(targets, false, provFetch(t, urls, &calls))
	if stop {
		t.Fatalf("a fresh install must not stop the pass: %s", line)
	}
	if len(rows) != 2 || rows[0].name != "opencode" || rows[1].name != "gh" {
		t.Fatalf("rows = %+v, want one per CLI in the target order", rows)
	}
	for _, row := range rows {
		if row.state != setupCreated {
			t.Errorf("row %s = %s, want created", row.name, row.state)
		}
	}
	for _, name := range []string{"opencode", "gh"} {
		if data, err := os.ReadFile(filepath.Join(binDir, name)); err != nil {
			t.Errorf("%s not provisioned: %v", name, err)
		} else if string(data) != strings.ToUpper(name)+"-BYTES" {
			t.Errorf("%s bytes %q, want %s-BYTES", name, data, strings.ToUpper(name))
		}
	}
	if left, _ := os.ReadDir(binDir); len(left) != 2 {
		t.Errorf("binDir holds %d entries, want exactly the two binaries", len(left))
	}
	if !strings.Contains(line, "gh 1.0.0 installed at ") {
		t.Errorf("stage line %q must announce gh's install", line)
	}
}

// TestProvisionChecksumMismatchLeavesNothing: a download hashing wrong
// must fail loudly with the asset URL, never extract, and leave zero
// files behind.
func TestProvisionChecksumMismatchLeavesNothing(t *testing.T) {
	_, binDir := provBareHome(t)
	body := provFixture(t, map[string]string{"dist/opencode": "BINARY-BYTES"})
	url := fmt.Sprintf(provFakeTarball, "2.6.4", "opencode-2.6.4.tar.gz")
	var calls int
	tg := provTarget("opencode", "2.6.4", "2.6.4", provAbsent, "opencode-2.6.4.tar.gz",
		"0000000000000000000000000000000000000000000000000000000000000000")
	out := provisionOne(tg, false, binDir, provFetch(t, map[string][]byte{url: body}, &calls))
	// A mismatched opencode does not stop the pass: only a gh leg does,
	// since the later stages resolve gh while opencode is first needed
	// at the drain. The report row carries the remedy either way.
	if out.stop || out.row.state != setupActionRequired {
		t.Errorf("outcome = %+v, want action required without stopping the pass", out)
	}
	if !strings.Contains(out.line, "checksum mismatch") || !strings.Contains(out.line, url) {
		t.Errorf("line %q must name the mismatch and the asset URL", out.line)
	}
	if !strings.Contains(out.row.fix, "re-run: factory setup") {
		t.Errorf("fix %q must end in a factory setup re-run", out.row.fix)
	}
	if got, _ := os.ReadDir(binDir); len(got) != 0 {
		t.Errorf("partial install: binDir holds %d entries after a checksum failure", len(got))
	}
}

// TestProvisionFetchErrorLeavesNothingBinEmpty: a download that cannot
// complete installs nothing — and for gh it ends the pass, its fix
// carrying the URL and the pin.
func TestProvisionFetchErrorLeavesNothingBinEmpty(t *testing.T) {
	_, binDir := provBareHome(t)
	url := fmt.Sprintf(provFakeTarball, "2.108.0", "gh-2.108.0.tar.gz")
	var calls int
	tg := provTarget("gh", "2.108.0", ghArtifactMin, provAbsent, "gh-2.108.0.tar.gz", strings.Repeat("b", 64))
	out := provisionOne(tg, false, binDir, provFailFetch(t, url, &calls))
	if !out.stop || out.row.state != setupActionRequired {
		t.Errorf("outcome = %+v, want a hard gh failure stopping the pass", out)
	}
	if !strings.Contains(out.row.fix, url) || !strings.Contains(out.row.fix, strings.Repeat("b", 64)) {
		t.Errorf("fix %q must carry the URL and the sha pin", out.row.fix)
	}
	if _, err := os.Stat(filepath.Join(binDir, "gh")); !os.IsNotExist(err) {
		t.Errorf("failed fetch left %s behind", filepath.Join(binDir, "gh"))
	}
}

// TestProvisionCheckNeverFetchesNorWrites: in --check the stage is a
// report — no download, no mkdir, no binaries — even with every CLI
// absent and the pass stopping on gh.
func TestProvisionCheckNeverFetchesNorWrites(t *testing.T) {
	_, binDir := provBareHome(t)
	targets := []cliTarget{
		provTarget("opencode", "2.6.4", "2.6.4", provAbsent, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64)),
		provTarget("gh", "2.108.0", ghArtifactMin, provAbsent, "gh-2.108.0.tar.gz", strings.Repeat("a", 64)),
	}
	line, rows, stop := provisionCLIStage(targets, true, provNeverFetch(t))
	if !stop {
		t.Errorf("check with gh absent must stop: %s", line)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want one per CLI", rows)
	}
	for _, row := range rows {
		if row.state != setupAbsent || !strings.Contains(row.fix, "run: factory setup") {
			t.Errorf("check row %s = %+v, want absent with the setup remedy", row.name, row)
		}
	}
	if !strings.Contains(line, "opencode absent — would install 2.6.4 into") {
		t.Errorf("line %q must plan opencode's install", line)
	}
	if _, err := os.Stat(binDir); !os.IsNotExist(err) {
		t.Errorf("--check wrote %s: %v", binDir, err)
	}
}

// TestProvisionAtPinKeepsWithoutFetch: an install already at the pin
// is verified with no download, in either mode.
func TestProvisionAtPinKeepsWithoutFetch(t *testing.T) {
	_, binDir := provBareHome(t)
	tg := provTarget("gh", "2.108.0", ghArtifactMin, func() cliSighting {
		return provSighted(binDir, "gh", "2.108.0")
	}, "gh-2.108.0.tar.gz", strings.Repeat("a", 64))
	for _, check := range []bool{false, true} {
		out := provisionOne(tg, check, binDir, provNeverFetch(t))
		if out.row.state != setupVerified || out.stop || out.installed {
			t.Errorf("check=%v outcome = %+v, want verified, no stop, nothing installed", check, out)
		}
	}
}

// TestProvisionManagedNewerKeptWithoutFetch: a managed copy strictly
// newer than the pin stays — the stage never downgrades.
func TestProvisionManagedNewerKeptWithoutFetch(t *testing.T) {
	_, binDir := provBareHome(t)
	tg := provTarget("opencode", "2.6.4", "2.6.4", func() cliSighting {
		return provSighted(binDir, "opencode", "9.9.9")
	}, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64))
	out := provisionOne(tg, false, binDir, provNeverFetch(t))
	if out.row.state != setupVerified || out.stop {
		t.Errorf("outcome = %+v, want the newer managed copy kept", out)
	}
	if !strings.Contains(out.line, "9.9.9") || !strings.Contains(out.line, "2.6.4") {
		t.Errorf("line %q must show both versions", out.line)
	}
}

// TestProvisionManagedUpgrade: a managed copy older than the pin but
// at/above the floor is upgraded in place on a pass, and only planned
// (present, no fix, no stop) in --check.
func TestProvisionManagedUpgrade(t *testing.T) {
	_, binDir := provBareHome(t)
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(binDir, "opencode")
	if err := os.WriteFile(oldPath, []byte("OLD"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := provFixture(t, map[string]string{"dist/opencode": "NEW"})
	url := fmt.Sprintf(provFakeTarball, "2.6.4", "opencode-2.6.4.tar.gz")
	var calls int
	tg := provTarget("opencode", "2.6.4", "2.0.0", func() cliSighting {
		return provSighted(binDir, "opencode", "2.2.0")
	}, "opencode-2.6.4.tar.gz", provSha(body))

	// --check plans the upgrade without downloading and lets the pass
	// read on (the host still serves the floor).
	plan := provisionOne(tg, true, binDir, provNeverFetch(t))
	if plan.row.state != setupPresent || plan.row.fix != "" || plan.stop {
		t.Errorf("check plan = %+v (stop %v), want present with no fix and no stop", plan.row, plan.stop)
	}
	if !strings.Contains(plan.line, "would upgrade") {
		t.Errorf("check line %q must plan the upgrade", plan.line)
	}
	survived, err := os.ReadFile(oldPath)
	if err != nil || string(survived) != "OLD" {
		t.Fatalf("--check must not touch the installed binary: %v", err)
	}

	// The pass itself downloads and swaps the bytes.
	out := provisionOne(tg, false, binDir, provFetch(t, map[string][]byte{url: body}, &calls))
	if out.row.state != setupCreated || out.stop || !out.installed {
		t.Errorf("install outcome = %+v, want created + installed", out)
	}
	if !strings.Contains(out.line, "upgraded 2.2.0 → 2.6.4") {
		t.Errorf("line %q must announce the upgrade", out.line)
	}
	data, err := os.ReadFile(oldPath)
	if err != nil || string(data) != "NEW" {
		t.Errorf("binary after upgrade %q (%v), want NEW", data, err)
	}
}

// TestProvisionManagedBelowFloorCheckStopsGh: a managed gh older than
// the floor cannot serve the pass; --check reports the upgrade it
// would run as action required and stops.
func TestProvisionManagedBelowFloorCheckStopsGh(t *testing.T) {
	_, binDir := provBareHome(t)
	tg := provTarget("gh", "2.108.0", ghArtifactMin, func() cliSighting {
		return provSighted(binDir, "gh", "1.2.3")
	}, "gh-2.108.0.tar.gz", strings.Repeat("a", 64))
	out := provisionOne(tg, true, binDir, provNeverFetch(t))
	if !out.stop || out.row.state != setupActionRequired {
		t.Errorf("outcome = %+v, want a below-floor gh stopping the pass", out)
	}
	if !strings.Contains(out.row.fix, "run: factory setup") {
		t.Errorf("fix %q must hand the remedy over to a real pass", out.row.fix)
	}
	if _, err := os.Stat(filepath.Join(binDir, "gh")); !os.IsNotExist(err) {
		t.Errorf("--check touched %s", filepath.Join(binDir, "gh"))
	}
}

// TestProvisionUnmanagedRefusedBelowFloor: outside the install target
// and older than the floor, the CLI is not ours to touch — the leg
// refuses, fetches nothing, and hands the exact manual command through
// the line and the row fix. Only a refused gh stops the pass.
func TestProvisionUnmanagedRefusedBelowFloor(t *testing.T) {
	body := provFixture(t, map[string]string{"dist/opencode": "BINARY-BYTES"})
	url := fmt.Sprintf(provFakeTarball, "2.6.4", "opencode-2.6.4.tar.gz")
	for _, tc := range []struct {
		desc, name, ver, floor, sha string
		stop                        bool
	}{
		{"gh below the artifact floor", "gh", "2.100.0", ghArtifactMin, strings.Repeat("a", 64), true},
		{"opencode below its pin", "opencode", "1.0.0", "2.6.4", provSha(body), false},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			tg := provTarget(tc.name, "2.6.4", tc.floor, func() cliSighting {
				return provUnmanaged("/opt/bin", tc.ver)
			}, "asset.tar.gz", tc.sha)
			var calls int
			out := provisionOne(tg, false, "/root/.local/bin", provFetch(t, map[string][]byte{url: body}, &calls))
			if out.row.state != setupActionRequired {
				t.Errorf("row = %+v, want a refusal action required", out.row)
			}
			if out.stop != tc.stop {
				t.Errorf("stop = %v, want %v", out.stop, tc.stop)
			}
			if !strings.Contains(out.line, "upgrade it yourself") {
				t.Errorf("line %q must refuse to touch the unmanaged copy", out.line)
			}
			if !strings.Contains(out.row.fix, "re-run: factory setup") {
				t.Errorf("fix %q must end in a factory setup re-run", out.row.fix)
			}
			if calls != 0 {
				t.Errorf("refusal downloaded %d times", calls)
			}
		})
	}
}

// TestProvisionUnmanagedUnknownIsTooOld: a copy the probe cannot read
// reads as too old — the unmanaged copy is refused, not kept.
func TestProvisionUnmanagedUnknownIsTooOld(t *testing.T) {
	tg := provTarget("opencode", "2.6.4", "2.6.4", func() cliSighting {
		return cliSighting{path: "/opt/bin/opencode"}
	}, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64))
	out := provisionOne(tg, false, "/root/.local/bin", provNeverFetch(t))
	if out.row.state != setupActionRequired || out.stop {
		t.Errorf("outcome = %+v, want the unknown-version copy refused (no stop: not gh)", out)
	}
	if !strings.Contains(out.line, "unknown") {
		t.Errorf("line %q must not hide the unreadable version", out.line)
	}
}

// TestProvisionUnmanagedAtFloorKept: an unmanaged copy at exactly the
// floor works as is — kept without a download.
func TestProvisionUnmanagedAtFloorKept(t *testing.T) {
	tg := provTarget("gh", "2.108.0", ghArtifactMin, func() cliSighting {
		return cliSighting{path: "/usr/bin/gh", ver: ghArtifactMin}
	}, "gh-2.108.0.tar.gz", strings.Repeat("a", 64))
	out := provisionOne(tg, false, "/root/.local/bin", provNeverFetch(t))
	if out.row.state != setupVerified || out.stop {
		t.Errorf("outcome = %+v, want the at-floor copy kept", out)
	}
}

// TestProvisionStageStopsForGh: a pass stops on gh's legs only — an
// opencode refusal alone must not end it.
func TestProvisionStageStopsForGh(t *testing.T) {
	_, binDir := provBareHome(t)
	okGh := func() cliSighting { return provSighted(binDir, "gh", "2.108.0") }
	targets := []cliTarget{
		provTarget("opencode", "2.6.4", "2.6.4", func() cliSighting {
			return provUnmanaged("/opt/bin", "1.0.0")
		}, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64)),
		provTarget("gh", "2.108.0", ghArtifactMin, okGh, "gh-2.108.0.tar.gz", strings.Repeat("a", 64)),
	}
	if line, rows, stop := provisionCLIStage(targets, false, provNeverFetch(t)); stop {
		t.Errorf("opencode's refusal alone must not stop the pass: %s (rows %+v)", line, rows)
	}

	// Refused gh: the pass stops.
	targets[0] = provTarget("opencode", "2.6.4", "2.6.4", func() cliSighting {
		return provSighted(binDir, "opencode", "2.6.4")
	}, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64))
	targets[1] = provTarget("gh", "2.108.0", ghArtifactMin, func() cliSighting {
		return provUnmanaged("/opt/bin", "1.2.3")
	}, "gh-2.108.0.tar.gz", strings.Repeat("a", 64))
	if line, rows, stop := provisionCLIStage(targets, false, provNeverFetch(t)); !stop {
		t.Errorf("a refused gh must stop the pass: %s (rows %+v)", line, rows)
	}
}

// TestProvisionStageHomeUnusable: with no readable home the stage
// cannot name an install target at all — one aggregate row, the pass
// stopped, and nothing fetched.
func TestProvisionStageHomeUnusable(t *testing.T) {
	t.Setenv("HOME", "")
	targets := []cliTarget{
		provTarget("opencode", "2.6.4", "2.6.4", provAbsent, "opencode-2.6.4.tar.gz", strings.Repeat("a", 64)),
		provTarget("gh", "2.108.0", ghArtifactMin, provAbsent, "gh-2.108.0.tar.gz", strings.Repeat("a", 64)),
	}
	line, rows, stop := provisionCLIStage(targets, false, provNeverFetch(t))
	if !stop {
		t.Errorf("no usable home must stop the pass: %s", line)
	}
	if len(rows) != 1 || rows[0].name != "clis" || rows[0].state != setupActionRequired {
		t.Errorf("rows = %+v, want one aggregate clis row", rows)
	}
	if !strings.Contains(line, "export HOME") {
		t.Errorf("line %q must tell the operator how to proceed", line)
	}
}

// TestExtractSinglePicksNestedBinary checks the extraction rule in
// isolation: the first regular entry named like the CLI wins, whatever
// the archived layout is; non-matching and hostile entries are skipped.
func TestExtractSinglePicksNestedBinary(t *testing.T) {
	dir := t.TempDir()
	body := provFixture(t, map[string]string{
		"README.md":                   "notes",
		"share/man/docs":              "manual",
		"gh_9.9.9_linux_amd64/bin/gh": "GH-BYTES",
		"evil/../../../payload":       "hostile",
	})
	tarPath := filepath.Join(dir, "fixture.tar.gz")
	if err := os.WriteFile(tarPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := extractSingle(tarPath, "gh")
	if err != nil {
		t.Fatalf("extract: %v", err)
	}
	data, err := os.ReadFile(got)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "GH-BYTES" {
		t.Errorf("extracted %q, want GH-BYTES", data)
	}
	if _, err := os.Stat(filepath.Join(dir, "payload")); !os.IsNotExist(err) {
		t.Error("the hostile archive entry must never be extracted")
	}
}

// TestExtractSingleMissingBinary: a repackaged tarball without a binary
// named like the CLI fails loudly — the pin's extraction needs a re-pin.
func TestExtractSingleMissingBinary(t *testing.T) {
	dir := t.TempDir()
	body := provFixture(t, map[string]string{"README.md": "notes"})
	tarPath := filepath.Join(dir, "fixture.tar.gz")
	if err := os.WriteFile(tarPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := extractSingle(tarPath, "gh"); err == nil || !strings.Contains(err.Error(), "holds no gh binary") {
		t.Errorf("err = %v, want the layout-changed complaint", err)
	}
}

// TestEnsureLocalBinOnPath: the freshly installed target joins this
// pass's PATH exactly once.
func TestEnsureLocalBinOnPath(t *testing.T) {
	binDir := "/fakehome/.local/bin"
	t.Setenv("PATH", "/usr/bin:/bin")
	if !ensureLocalBinOnPath(binDir) {
		t.Error("first call must add binDir")
	}
	if got := os.Getenv("PATH"); !strings.HasPrefix(got, binDir+":") {
		t.Errorf("PATH after the install = %q, want %q first", got, binDir)
	}
	if ensureLocalBinOnPath(binDir) {
		t.Error("binDir is already first — the second call must be a no-op")
	}
}

// TestOpencodeSightingProbes: the sighting reads the first line the
// probe prints and lifts its first x.y.z; unreadable output stays an
// install with an unknown version, and nothing on PATH is an absence.
func TestOpencodeSightingProbes(t *testing.T) {
	writeStub := func(t *testing.T, out string) string {
		t.Helper()
		dir := t.TempDir()
		script := filepath.Join(dir, "opencode")
		// Pure builtins: the child's PATH holds only dir, so cat would
		// exit 127 and print nothing.
		var lines []string
		for _, l := range strings.Split(out, "\n") {
			lines = append(lines, "echo '"+l+"'")
		}
		body := "#!/bin/sh\n" + strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	for _, tc := range []struct {
		desc, out, wantVer string
	}{
		{"plain", "opencode 2.6.4\n", "2.6.4"},
		{"semver buried in the first line", "opencode-1.0.0-beta (build 7)\n", "1.0.0"},
		{"semver only on a later line", "opencode\nbuild 1.2.3\n", ""},
		{"unparseable", "opencode-cli (devel)\n", ""},
		{"empty", "", ""},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			t.Setenv("PATH", writeStub(t, tc.out))
			got := opencodeSighting()
			if tc.wantVer == "" {
				if got.path == "" || got.ver != "" {
					t.Errorf("sighting = %+v, want a path with an unknown version", got)
				}
				return
			}
			if got.path == "" || got.ver != tc.wantVer {
				t.Errorf("sighting = %+v, want a path and %q", got, tc.wantVer)
			}
		})
	}
	t.Run("absent", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir()) // no binaries here
		if got := opencodeSighting(); got != (cliSighting{}) {
			t.Errorf("opencode sighting = %+v, want the zero value", got)
		}
		if got := ghSighting(); got != (cliSighting{}) {
			t.Errorf("gh sighting = %+v, want the zero value", got)
		}
	})
}
