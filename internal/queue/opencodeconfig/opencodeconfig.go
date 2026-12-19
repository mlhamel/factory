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
	"embed"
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
