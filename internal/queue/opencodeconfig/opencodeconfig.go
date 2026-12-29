// Package opencodeconfig carries the embedded opencode config home
// payload that factory setup materializes into ~/.config/opencode
// (#933): the drain-relevant subset of the checkout's opencode/ tree —
// opencode.json, the agents, the commands and the session-instructions
// file opencode.json points at. Embedding the payload into the binary
// is what lets a checkout-less host (the drainer's binary-only
// installs) materialize the config home with factory setup, and what
// lets a newer binary upgrade it on the next pass. The dev tooling of
// the checkout's config (bin/, lib/, plugins…) deliberately stays out:
// only the paths the drain needs end up managed by the payload.
package opencodeconfig

import (
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

//go:embed all:payload
var payload embed.FS

const payloadRoot = "payload"

// File is one payload-managed path, relative to the opencode config
// home (e.g. "commands/bless.md"), with its exact embedded bytes.
type File struct {
	Path string
	Data []byte
}

// Files returns every payload file with its bytes, sorted by path so
// the write pass and the reports stay deterministic whatever the
// directory listing order is.
func Files() ([]File, error) {
	var files []File
	err := fs.WalkDir(payload, payloadRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		data, rerr := payload.ReadFile(p)
		if rerr != nil {
			return rerr
		}
		files = append(files, File{Path: strings.TrimPrefix(p, payloadRoot+"/"), Data: data})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(a, b File) int { return cmp.Compare(a.Path, b.Path) })
	return files, nil
}

// Digest fingerprints the payload's whole file set: every file
// contributes path + 0x00 + bytes in Files()' sorted order, the
// concatenation is sha256'd, and the digest changes whenever any
// payload byte changes. The callers truncate to their shared
// short-hash width; the full hex keeps the helper convention-free.
func Digest() (string, error) {
	files, err := Files()
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, f := range files {
		h.Write(append([]byte(f.Path), 0))
		h.Write(f.Data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ConfigBytes returns the payload's raw opencode.json bytes — the
// config a session resolves its model from when the launch rode
// neither a provider branch nor OPENCODE_CONFIG_CONTENT (#1198).
func ConfigBytes() ([]byte, error) {
	files, err := Files()
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Path == "opencode.json" {
			return f.Data, nil
		}
	}
	return nil, errors.New("payload opencode.json: not found")
}

// ConfiguredModel returns the "model" value of the payload's
// opencode.json — the default model a session gets when the launcher
// passes no -m. The payload is what a host's config home is
// materialized from, so this is the launch-time default even for a
// checkout-less drainer.
func ConfiguredModel() (string, error) {
	data, err := ConfigBytes()
	if err != nil {
		return "", err
	}
	var cfg struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return "", fmt.Errorf("payload opencode.json: %w", err)
	}
	return cfg.Model, nil
}
