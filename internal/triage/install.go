package triage

import (
	"bytes"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mlhamel/factory/internal/queue"
	"github.com/mlhamel/factory/internal/theme"
)

//go:embed templates/triage-caller.yml
var triageCallerTemplate []byte

const callerPath = ".github/workflows/triage.yml"

const callerMessage = "factory triage install: add the triage workflow caller"

const callerUpstream = "https://github.com/mlhamel/factory/blob/master/internal/triage/templates/triage-caller.yml"

func Install(e *queue.Env, rest []string) (string, error) {
	for _, a := range rest {
		return "", queue.ArgError("triage", fmt.Sprintf("triage install: unknown argument %q", a))
	}
	repo, ok := queue.RepoSlug(e)
	if !ok {
		return "", queue.Die("cannot determine the repo — pass --repo owner/repo")
	}
	if err := queue.CheckGhPrereqs(e, "triage install needs"); err != nil {
		return "", err
	}
	slug, branch, err := preflight(e, repo)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	say := func(s string) {
		b.WriteString(s)
		if e.Progress != nil {
			_, _ = io.WriteString(e.Progress, s)
		}
	}
	var manual []string
	appID, appKey := appCredentials()
	say(theme.Dim(e.HUD, fmt.Sprintf("triage: install for %s (default branch %s)", slug, branch)) + "\n")
	seedCaller(e, slug, branch, say, &manual)
	seedSecret(e, slug, say, &manual, "FACTORY_GITHUB_APP_ID", "GITHUB_APP_ID env or ~/.config/openhands/github-app.conf", appID)
	seedSecret(e, slug, say, &manual, "FACTORY_GITHUB_APP_KEY", "GITHUB_APP_KEY env or ~/.config/openhands/github-app.pem", appKey)
	seedSecret(e, slug, say, &manual, "OLLAMA_API_KEY", "OLLAMA_API_KEY env", os.Getenv("OLLAMA_API_KEY"))
	seedModel(e, slug, say, &manual)
	if len(manual) == 0 {
		say(theme.Dim(e.HUD, fmt.Sprintf("next: gh workflow run triage --repo %s --ref %s", slug, branch)) + "\n")
		return b.String(), nil
	}
	say("\n" + theme.Dim(e.HUD, fmt.Sprintf("manual steps for %s — the GitHub App token cannot write workflow files or repo secrets:", slug)) + "\n")
	for _, step := range manual {
		say(theme.Dim(e.HUD, "  "+step) + "\n")
	}
	say(theme.Dim(e.HUD, fmt.Sprintf("then: gh workflow run triage --repo %s --ref %s", slug, branch)) + "\n")
	return b.String(), nil
}

func preflight(e *queue.Env, repo string) (string, string, error) {
	out, err := queue.GhApp(e, "repo", "view", "--repo", repo, "--json", "nameWithOwner,defaultBranchRef")
	if err != nil {
		return "", "", fmt.Errorf("cannot reach %s with the GitHub App token — check the app installation for this repo: %w", repo, err)
	}
	var body struct {
		NameWithOwner    string `json:"nameWithOwner"`
		DefaultBranchRef struct {
			Name string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &body); err != nil || body.DefaultBranchRef.Name == "" {
		return "", "", fmt.Errorf("cannot read the default branch of %s — unexpected gh output %q", repo, out)
	}
	if body.NameWithOwner != "" {
		repo = body.NameWithOwner
	}
	return repo, body.DefaultBranchRef.Name, nil
}

func fetchCaller(e *queue.Env, repo string) (sha string, body []byte, found bool, err error) {
	out, err := queue.GhApp(e, "api", "repos/"+repo+"/contents/"+callerPath)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return "", nil, false, nil
		}
		return "", nil, false, err
	}
	var file struct {
		Sha     string `json:"sha"`
		Content string `json:"content"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &file); err != nil || file.Sha == "" {
		return "", nil, false, fmt.Errorf("unexpected gh api output for %s: %q", callerPath, out)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(file.Content, "\n", ""))
	if err != nil {
		return "", nil, false, fmt.Errorf("cannot decode the %s contents: %w", callerPath, err)
	}
	return file.Sha, raw, true, nil
}

func seedCaller(e *queue.Env, repo, branch string, say func(string), manual *[]string) {
	sha, current, found, err := fetchCaller(e, repo)
	if err != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("caller %s: unreadable — see the manual steps", callerPath)) + "\n")
		*manual = append(*manual, "inspect "+callerPath+" on "+repo+" (gh api could not read it: "+err.Error()+")")
		*manual = append(*manual, callerManualStep(repo, branch))
		return
	}
	if found && bytes.Equal(bytes.TrimRight(current, "\n"), bytes.TrimRight(triageCallerTemplate, "\n")) {
		say(theme.Done(e.HUD, fmt.Sprintf("caller %s: already current", callerPath)) + "\n")
		return
	}
	args := []string{
		"api", "repos/" + repo + "/contents/" + callerPath, "-X", "PUT",
		"-f", "message=" + callerMessage,
		"-f", "content=" + base64.StdEncoding.EncodeToString(triageCallerTemplate),
		"-f", "branch=" + branch,
	}
	if found {
		args = append(args, "-f", "sha="+sha)
	}
	if _, err := queue.GhApp(e, args...); err != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("caller %s: refused — see the manual steps", callerPath)) + "\n")
		*manual = append(*manual, callerManualStep(repo, branch))
		return
	}
	say(theme.Done(e.HUD, fmt.Sprintf("caller %s: written on %s", callerPath, branch)) + "\n")
}

func callerManualStep(repo, branch string) string {
	return fmt.Sprintf("create %s on branch %s in %s — copy the caller from %s, it calls mlhamel/factory/.github/workflows/triage-reusable.yml@master and passes the three secrets below", callerPath, branch, repo, callerUpstream)
}

func seedSecret(e *queue.Env, repo string, say func(string), manual *[]string, name, source, value string) {
	value = strings.TrimSpace(value)
	if value == "" {
		say(theme.Blocked(e.HUD, fmt.Sprintf("secret %s: source missing — see the manual steps", name)) + "\n")
		*manual = append(*manual, "gh secret set "+name+" --repo "+repo+" --body \"<"+source+">\"")
		return
	}
	if _, err := queue.GhApp(e, "secret", "set", name, "--repo", repo, "--body", value); err != nil {
		say(theme.Blocked(e.HUD, fmt.Sprintf("secret %s: refused — see the manual steps", name)) + "\n")
		*manual = append(*manual, "gh secret set "+name+" --repo "+repo+" --body \"<"+source+">\"")
		return
	}
	say(theme.Done(e.HUD, fmt.Sprintf("secret %s: set", name)) + "\n")
}

func seedModel(e *queue.Env, repo string, say func(string), manual *[]string) {
	if e.Model == "" {
		say(theme.Dim(e.HUD, "variable QUEUE_MODEL: skipped — no QUEUE_MODEL resolved, the reusable falls back to the opencode default") + "\n")
		return
	}
	if _, err := queue.GhApp(e, "variable", "set", "QUEUE_MODEL", "--repo", repo, "--body", e.Model); err != nil {
		say(theme.Blocked(e.HUD, "variable QUEUE_MODEL: refused — see the manual steps") + "\n")
		*manual = append(*manual, "gh variable set QUEUE_MODEL --repo "+repo+" --body \"<QUEUE_MODEL env>\"")
		return
	}
	say(theme.Done(e.HUD, "variable QUEUE_MODEL: set to "+e.Model) + "\n")
}

func appConf() string {
	if v := os.Getenv("GITHUB_APP_CONF"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "openhands", "github-app.conf")
}

func appKeyFile() string {
	if v := os.Getenv("GITHUB_APP_KEY_FILE"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "openhands", "github-app.pem")
}

func appCredentials() (id, key string) {
	id = strings.TrimSpace(os.Getenv("GITHUB_APP_ID"))
	if id == "" {
		id = confValue(appConf())
	}
	key = strings.TrimSpace(os.Getenv("GITHUB_APP_KEY"))
	if key == "" {
		key = fileBody(appKeyFile())
	}
	return id, key
}

func confValue(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "GITHUB_APP_ID="); ok {
			return strings.Trim(strings.TrimSpace(v), "\"'")
		}
	}
	return ""
}

func fileBody(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}
