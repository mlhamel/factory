// Guard for #1072: the factory.toml `image` key and the versions.env
// OPENCODE_VERSION pin must move together. The #1053 marker preflight
// pulls the image named by factory.toml and requires it to carry
// /etc/queue-image-build-<pin> whose pin= matches the pin the ref's
// tag carries: a key lagging the published pin pulls an image outside
// the current pin's lineage (base-image.yml publishes only the current
// pin), a key moved ahead of a published pin misses the marker
// outright — either way every drain pass dies until the two agree.
//
// The Renovate custom manager in renovate.json (@opencode/cli) updates
// both files in one bump PR; this test fails when a hand edit moves
// only one.
//
// The factory.toml half of the renovate matchString is mirrored here —
// change the two together. The syntaxes differ per engine: RE2 (this
// file) anchors a line with (?m)^…$; the renovate.json matchString
// anchors on a literal [\\n] newline class for the same effect, an
// anchor every JS regex engine accepts without inline flags (the
// image key never sits on factory.toml's first line, so the
// no-preceding-newline edge cannot apply). The
// TestRenovateOpenCodeManagerCoversFactoryToml guard keeps the manager
// file honest.
package pins

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// factoryImageRe mirrors renovate.json's factory.toml matchString,
// with Go's (?P<>) named-group syntax instead of the (?<>) Renovate
// accepts. Only an uncommented, fully pinned line counts as a tag to
// sync — a commented-out or cleared key is the documented
// make-docker-build fallback, not drift.
var factoryImageRe = regexp.MustCompile(
	`(?m)^image = "(ghcr\.io/mlhamel/factory-session:\d+\.\d+\.\d+)"$`)

// imageKeyRe spots ANY uncommented image key, however malformed: a key
// present but drifted off the pinned line shape must fail loud, not
// slip into the cleared-key skip and unguard the sync.
var imageKeyRe = regexp.MustCompile(`(?m)^\s*image\s*=`)

func TestFactoryImageTagMatchesOpenCodePin(t *testing.T) {
	raw, err := os.ReadFile("factory.toml")
	if err != nil {
		t.Fatalf("read factory.toml: %v", err)
	}
	m := factoryImageRe.FindSubmatch(raw)
	if m == nil {
		if imageKeyRe.Match(raw) {
			t.Errorf("factory.toml's image key is present but not a pinned " +
				"ghcr.io/mlhamel/factory-session:<pin> tag line — restore the " +
				"pinned shape, or comment the key out for the documented " +
				"make-docker-build fallback (#1072)")
			return
		}
		t.Skip("factory.toml has no pinned image key — the pin-derived " +
			"make-docker-build fallback stands (docs/queue-drainer.md)")
	}
	tag := strings.TrimPrefix(string(m[1]), "ghcr.io/mlhamel/factory-session:")
	if tag != OpencodeVersion {
		t.Errorf("factory.toml image tag %s ≠ versions.env OPENCODE_VERSION %s — "+
			"bump both in the same PR: the Renovate custom manager does it "+
			"automatically, and the base-image.yml session image for %s only "+
			"exists once the pin PR merges (#1072)", tag, OpencodeVersion, tag)
	}
}

// The preflight-fatal coupling above rests on the Renovate custom
// manager actually covering factory.toml; if the manager loses the
// file or its factory-session matchString, the next @opencode/cli PR
// re-opens the one-sided bump. Keep the manager's coverage pinned.
func TestRenovateOpenCodeManagerCoversFactoryToml(t *testing.T) {
	raw, err := os.ReadFile("renovate.json")
	if err != nil {
		t.Fatalf("read renovate.json: %v", err)
	}
	var cfg struct {
		CustomManagers []struct {
			DepNameTemplate     string   `json:"depNameTemplate"`
			ManagerFilePatterns []string `json:"managerFilePatterns"`
			MatchStrings        []string `json:"matchStrings"`
		} `json:"customManagers"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode renovate.json: %v", err)
	}
	for _, mgr := range cfg.CustomManagers {
		if mgr.DepNameTemplate != "@opencode/cli" {
			continue
		}
		file := slices.Contains(mgr.ManagerFilePatterns, "/^factory\\.toml$/")
		pattern := slices.ContainsFunc(mgr.MatchStrings,
			func(s string) bool { return strings.Contains(s, "factory-session:(?<currentValue>") })
		if !file || !pattern {
			t.Errorf("renovate.json's @opencode/cli manager lost its "+
				"factory.toml coverage (file pattern: %v, factory-session "+
				"matchString: %v) — the versions.env pin would bump alone "+
				"again (#1072)", file, pattern)
		}
		return
	}
	t.Fatal("renovate.json has no @opencode/cli custom manager")
}
