// The `factory ghapp` verb: dispatch wiring and the exact shapes the
// binary shows. internal/ghapp carries the full mode contract; here we
// pin what the cmd layer adds — the invoked-name label on the usage
// lines, env flowing into the package, and error passthrough (issue
// #889).
package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

func TestGhappUsageCarriesInvokedName(t *testing.T) {
	out, errMsg, code := Run([]string{"ghapp", "-h"}, "factory", &queue.Env{})
	if code != 0 || errMsg != "" {
		t.Fatalf("usage: code %d, stderr %q", code, errMsg)
	}
	want := "usage: factory ghapp <jwt|token|credential|gh> [--repo OWNER/NAME] [--installation-id ID] [--app-id ID]\n" +
		"  credential expects the git credential protocol on stdin (action as $1).\n"
	if out != want {
		t.Fatalf("usage:\nwant: %q\ngot:  %q", want, out)
	}
}

func TestGhappUnknownModePassthrough(t *testing.T) {
	out, errMsg, code := Run([]string{"ghapp", "nope"}, "factory", &queue.Env{})
	if code != 1 || out != "" {
		t.Fatalf("unknown mode: code %d, stdout %q", code, out)
	}
	want := "ghapp: ERROR: unknown mode: nope (jwt|token|credential|gh)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestGhappJWTFromProcessEnv(t *testing.T) {
	// End-to-end through dispatch: the helper config comes from the
	// process environment (the package Options default), the JWT is
	// signed offline — no API stub needed.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "app.pem")
	der := x509.MarshalPKCS1PrivateKey(key)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_APP_ID", "9876")
	t.Setenv("GITHUB_APP_KEY_FILE", path)
	out, errMsg, code := Run([]string{"ghapp", "jwt"}, "factory", &queue.Env{})
	if code != 0 || errMsg != "" {
		t.Fatalf("jwt: code %d, stderr %q", code, errMsg)
	}
	tok := strings.TrimSuffix(out, "\n")
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt shape: want 3 segments, got %d (%q)", len(parts), tok)
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatalf("jwt header: %v", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Typ string `json:"typ"`
	}
	if err := json.Unmarshal(header, &hdr); err != nil {
		t.Fatalf("jwt header %s: %v", header, err)
	}
	if hdr.Alg != "RS256" || hdr.Typ != "JWT" {
		t.Fatalf("jwt header: got %+v", hdr)
	}
}
