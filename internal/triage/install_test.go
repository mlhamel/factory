package triage

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/testgh"
)

func installEnv(t *testing.T) (*queue.Env, string) {
	t.Helper()
	dir := stubPath(t)
	testgh.StubGh(t, dir)
	tokenPath := filepath.Join(dir, "gh-app-token")
	testgh.StubBin(t, dir, "gh-app-token", tokenStubBody)
	logs := t.TempDir()
	t.Setenv("GH_STUB_LOG", filepath.Join(logs, "gh.log"))
	home := t.TempDir()
	t.Setenv("HOME", home)
	pinXdgEmpty(t)
	t.Setenv("GH_STUB_REPO_VIEW", `{"nameWithOwner":"mlhamel/factory","defaultBranchRef":{"name":"main"}}`)
	t.Setenv("GITHUB_APP_ID", "990123")
	t.Setenv("GITHUB_APP_KEY", "-----BEGIN PRIVATE KEY-----\nSTUB\n-----END PRIVATE KEY-----")
	t.Setenv("OLLAMA_API_KEY", "ollama-key")
	e := &queue.Env{
		Repo:     "mlhamel/factory",
		Slug:     "mlhamel--factory",
		RepoDir:  home,
		LogDir:   home,
		TokenBin: tokenPath,
		Labels:   queue.Labels{Triage: "needs-triage"},
		Model:    "ollama/qwen2.5",
	}
	return e, logs
}

// scrubAmbientGitHubCreds blanks the ambient GitHub-App credentials a
// drainer box exports, so the ambient env cannot leak into the install
// rendering: GH_TOKEN/GITHUB_TOKEN are #682's defensive scrub (nothing in
// this package reads them), and GITHUB_APP_KEY_FILE/GITHUB_APP_CONF
// (#682/#690) feed the appCredentials() fallbacks — fileBody(appKeyFile)
// and confValue(appConf) — exactly while GITHUB_APP_ID is empty, the state
// both tests put themselves in, so the fallbacks resolve the test's own
// files, never the drainer box's.
func scrubAmbientGitHubCreds(t *testing.T) {
	t.Helper()
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GITHUB_APP_KEY_FILE", "")
	t.Setenv("GITHUB_APP_CONF", "")
}

func TestInstallFreshRepo(t *testing.T) {
	e, _ := installEnv(t)

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, want := range []string{
		"triage: install for mlhamel/factory (default branch main)",
		"caller .github/workflows/triage.yml: written on main",
		"secret FACTORY_GITHUB_APP_ID: set",
		"secret FACTORY_GITHUB_APP_KEY: set",
		"secret OLLAMA_API_KEY: set",
		"variable QUEUE_MODEL: set to ollama/qwen2.5",
		"next: gh workflow run triage --repo mlhamel/factory --ref main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "manual steps") {
		t.Errorf("out should have no manual steps on a clean install:\n%s", out)
	}

	log := envLog(t, "GH_STUB_LOG")
	for _, want := range []string{
		"gh repo view mlhamel/factory --json nameWithOwner,defaultBranchRef",
		"gh api repos/mlhamel/factory/contents/.github/workflows/triage.yml -X PUT -f message=",
		"-f branch=main",
		"gh secret set FACTORY_GITHUB_APP_ID --repo mlhamel/factory",
		"gh secret set FACTORY_GITHUB_APP_KEY --repo mlhamel/factory",
		"gh secret set OLLAMA_API_KEY --repo mlhamel/factory",
		"gh variable set QUEUE_MODEL --repo mlhamel/factory --body ollama/qwen2.5",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("gh log missing %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "sha=") {
		t.Errorf("gh log should create, not update (no sha on a fresh repo):\n%s", log)
	}
}

func TestInstallAlreadyCurrent(t *testing.T) {
	e, _ := installEnv(t)
	enc := base64.StdEncoding.EncodeToString(bytes.TrimRight(triageCallerTemplate, "\n"))
	t.Setenv("GH_STUB_CONTENT_JSON", fmt.Sprintf(`{"sha":"sha-1","content":"%s"}`, enc))

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !strings.Contains(out, "caller .github/workflows/triage.yml: already current") {
		t.Errorf("out missing the already-current line:\n%s", out)
	}
	log := envLog(t, "GH_STUB_LOG")
	if strings.Contains(log, "-X PUT") {
		t.Errorf("gh log should not PUT when the caller is current:\n%s", log)
	}
	if !strings.Contains(log, "gh secret set FACTORY_GITHUB_APP_ID") {
		t.Errorf("gh log should still set the secrets:\n%s", log)
	}
}

func TestInstallUpdatesChangedCaller(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GH_STUB_CONTENT_JSON", `{"sha":"sha-old","content":"ZGVhZCBjb2RlCg=="}`)

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if !strings.Contains(out, "caller .github/workflows/triage.yml: written on main") {
		t.Errorf("out missing the written line:\n%s", out)
	}
	log := envLog(t, "GH_STUB_LOG")
	if !strings.Contains(log, "-X PUT -f message=") || !strings.Contains(log, "-f sha=sha-old") {
		t.Errorf("gh log missing the update call:\n%s", log)
	}
}

func TestInstallRefusedCallerGoesManual(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GH_STUB_PUT_RC", "1")

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, want := range []string{
		"caller .github/workflows/triage.yml: refused — see the manual steps",
		"manual steps for mlhamel/factory — the GitHub App token cannot write workflow files or repo secrets:",
		"create .github/workflows/triage.yml on branch main in mlhamel/factory — copy the caller from https://github.com/mlhamel/factory/blob/master/internal/triage/templates/triage-caller.yml",
		"it calls mlhamel/factory/.github/workflows/triage-reusable.yml@master and passes the three secrets below",
		"secret FACTORY_GITHUB_APP_ID: set",
		"then: gh workflow run triage --repo mlhamel/factory --ref main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
}

func TestInstallRefusedSecretGoesManual(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GH_STUB_SECRET_RC", "1")

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, want := range []string{
		"secret FACTORY_GITHUB_APP_ID: refused — see the manual steps",
		`gh secret set FACTORY_GITHUB_APP_ID --repo mlhamel/factory --body "<GITHUB_APP_ID env or ~/.config/openhands/github-app.conf>"`,
		`gh secret set OLLAMA_API_KEY --repo mlhamel/factory --body "<OLLAMA_API_KEY env>"`,
		"caller .github/workflows/triage.yml: written on main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
}

func TestInstallMissingSourcesGoesManual(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_KEY", "")
	t.Setenv("OLLAMA_API_KEY", "")
	scrubAmbientGitHubCreds(t)

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, want := range []string{
		"secret FACTORY_GITHUB_APP_ID: source missing — see the manual steps",
		`gh secret set FACTORY_GITHUB_APP_ID --repo mlhamel/factory --body "<GITHUB_APP_ID env or ~/.config/openhands/github-app.conf>"`,
		`gh secret set FACTORY_GITHUB_APP_KEY --repo mlhamel/factory --body "<GITHUB_APP_KEY env or ~/.config/openhands/github-app.pem>"`,
		`gh secret set OLLAMA_API_KEY --repo mlhamel/factory --body "<OLLAMA_API_KEY env>"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	log := envLog(t, "GH_STUB_LOG")
	if strings.Contains(log, "gh secret set") {
		t.Errorf("gh log should have no secret calls when the sources are missing:\n%s", log)
	}
}

func TestInstallSkipsModelVariableWithoutQueueModel(t *testing.T) {
	e, _ := installEnv(t)
	e.Model = ""

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	for _, want := range []string{
		"variable QUEUE_MODEL: skipped — no QUEUE_MODEL resolved",
		"next: gh workflow run triage --repo mlhamel/factory --ref main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("out missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "manual steps") {
		t.Errorf("a model-less install should not enter the manual steps:\n%s", out)
	}
	log := envLog(t, "GH_STUB_LOG")
	if strings.Contains(log, "gh variable set") {
		t.Errorf("gh log should have no variable call without QUEUE_MODEL:\n%s", log)
	}
}

func TestInstallRejectsUnknownArgs(t *testing.T) {
	e, _ := installEnv(t)

	_, err := Install(e, []string{"--force"})
	if err == nil {
		t.Fatalf("Install: expected an error for the unknown argument")
	}
	if !strings.Contains(err.Error(), "--force") || !strings.Contains(err.Error(), "unknown argument") {
		t.Errorf("err missing the unknown-argument line: %v", err)
	}
}

func TestInstallStopsOnOldGh(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GH_STUB_VERSION", "2.102.0")

	_, err := Install(e, nil)
	if err == nil {
		t.Fatalf("Install: expected a gh prereqs error")
	}
	if !strings.Contains(err.Error(), "gh 2.102.0 is too old") {
		t.Errorf("err missing the version gate: %v", err)
	}
}

func TestInstallStopsWhenRepoUnreachable(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GH_STUB_REPO_RC", "1")

	_, err := Install(e, nil)
	if err == nil {
		t.Fatalf("Install: expected a preflight error")
	}
	if !strings.Contains(err.Error(), "cannot reach mlhamel/factory with the GitHub App token") {
		t.Errorf("err missing the preflight failure: %v", err)
	}
}

func TestCallerTemplateMatchesWorkflow(t *testing.T) {
	const path = "../../.github/workflows/triage.yml"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !bytes.Equal(bytes.TrimRight(data, "\n"), bytes.TrimRight(triageCallerTemplate, "\n")) {
		t.Errorf("%s drifted from internal/triage/templates/triage-caller.yml — install would overwrite it", path)
	}
}

func TestInstallFallsBackToAppFiles(t *testing.T) {
	e, _ := installEnv(t)
	t.Setenv("GITHUB_APP_ID", "")
	t.Setenv("GITHUB_APP_KEY", "")
	scrubAmbientGitHubCreds(t)

	confDir := filepath.Join(e.RepoDir, ".config", "openhands")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}
	conf := filepath.Join(confDir, "github-app.conf")
	if err := os.WriteFile(conf, []byte("GITHUB_APP_ID=\"990123\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	key := filepath.Join(confDir, "github-app.pem")
	pemBody := "-----BEGIN PRIVATE KEY-----\nSTUB\n-----END PRIVATE KEY-----"
	if err := os.WriteFile(key, []byte(pemBody+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out, err := Install(e, nil)
	if err != nil {
		t.Fatalf("Install: %v", err)
	}
	if strings.Contains(out, "source missing") {
		t.Errorf("the openhands files should cover both secrets:\n%s", out)
	}
	log := envLog(t, "GH_STUB_LOG")
	for _, want := range []string{
		"gh secret set FACTORY_GITHUB_APP_ID --repo mlhamel/factory --body 990123",
		"gh secret set FACTORY_GITHUB_APP_KEY --repo mlhamel/factory --body -----BEGIN PRIVATE KEY-----",
	} {
		if !strings.Contains(log, want) {
			t.Errorf("gh log missing %q:\n%s", want, log)
		}
	}
}
