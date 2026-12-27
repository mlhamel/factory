package queue

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func TestResolveCloudModel(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"ollama/glm-5.3-flash:cloud", "ollama/glm-5.3-flash"},
		{"ollama/glm-5.3:cloud", "ollama/glm-5.3"},
		{"ollama/glm-5.2:cloud", "ollama/glm-5.2"},
		{"ollama/inkling-2-small:cloud", "ollama/inkling-2-small"},
		{"ollama/gemma4:cloud", "ollama/gemma4:31b"},
		{"ollama/deepseek-v4.1-flash:1214-cloud", "ollama/deepseek-v4.1-flash:1214"},
		{"gemma4:cloud", "gemma4:31b"},
		{"ollama/unknown:cloud", "ollama/unknown"},
		{"ollama/glm-5.3-flash", "ollama/glm-5.3-flash"},
	}
	for _, c := range cases {
		if got := resolveCloudModel(c.in); got != c.want {
			t.Errorf("resolveCloudModel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCloudConfigJSON(t *testing.T) {
	raw, err := cloudConfigJSON("ollama/glm-5.3-flash")
	if err != nil {
		t.Fatal(err)
	}
	again, err := cloudConfigJSON("ollama/glm-5.3-flash")
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(again) {
		t.Fatal("cloudConfigJSON is not deterministic")
	}
	var spec map[string]any
	if err := json.Unmarshal(raw, &spec); err != nil {
		t.Fatal(err)
	}
	if spec["$schema"] != "https://opencode.ai/config.json" {
		t.Fatalf("$schema = %v", spec["$schema"])
	}
	if spec["model"] != "ollama/glm-5.3-flash" {
		t.Fatalf("model = %v", spec["model"])
	}
	if _, ok := spec["small_model"]; ok {
		t.Fatal("small_model must not leak into the cloud config")
	}
	provider, ok := spec["providers"].(map[string]any)["ollama"].(map[string]any)
	if !ok {
		t.Fatal("providers.ollama missing")
	}
	if provider["package"] != "aisdk:@ai-sdk/openai-compatible" {
		t.Fatalf("package = %v", provider["package"])
	}
	if _, ok := provider["options"]; ok {
		t.Fatal("providers must use v2 settings, not v1 options")
	}
	settings, ok := provider["settings"].(map[string]any)
	if !ok {
		t.Fatal("providers.ollama.settings missing")
	}
	if settings["baseURL"] != "https://ollama.com/v1" || settings["apiKey"] != "{env:OLLAMA_API_KEY}" {
		t.Fatalf("settings = %v", settings)
	}
	models, ok := provider["models"].(map[string]any)
	if !ok || len(models) != len(cloudModelNames) {
		t.Fatalf("models = %v", provider["models"])
	}
	for name, m := range models {
		entry, ok := m.(map[string]any)
		if !ok {
			t.Fatalf("models[%s] = %v", name, m)
		}
		limit := entry["limit"].(map[string]any)["context"]
		if limit != float64(65536) {
			t.Fatalf("models[%s].limit.context = %v", name, limit)
		}
	}
	if models["gemma4:31b"] == nil || models["gemma4:cloud"] != nil {
		t.Fatal("resolved names expected: gemma4:31b present, :cloud suffix absent")
	}
	perms, ok := spec["permissions"].([]any)
	if !ok || len(perms) != len(cloudPermissions()) {
		t.Fatalf("permissions = %v", spec["permissions"])
	}
	var allowShellAll, denyShellRm, allowEnvExample bool
	for _, p := range perms {
		perm, ok := p.(map[string]any)
		if !ok {
			t.Fatalf("permission entry = %v", p)
		}
		if perm["action"] == "shell" && perm["resource"] == "*" && perm["effect"] == "allow" {
			allowShellAll = true
		}
		if perm["action"] == "shell" && perm["resource"] == "rm *" && perm["effect"] == "deny" {
			denyShellRm = true
		}
		if perm["action"] == "read" && perm["resource"] == "*.env.example" && perm["effect"] == "allow" {
			allowEnvExample = true
		}
	}
	if !allowShellAll || !denyShellRm || !allowEnvExample {
		t.Fatalf("permissions shape broken: allowAll=%t denyRm=%t allowEnvExample=%t", allowShellAll, denyShellRm, allowEnvExample)
	}
}

func TestCloudSubprocessEnv(t *testing.T) {
	t.Setenv("OPENCODE_CONFIG", "/host/opencode.json")
	t.Setenv("OPENCODE_CONFIG_CONTENT", "stale")
	t.Setenv("OLLAMA_API_KEY", "probe")
	env := cloudSubprocessEnv("fresh")
	var content []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "OPENCODE_CONFIG=") {
			t.Fatalf("host OPENCODE_CONFIG leaked: %q", kv)
		}
		if kv == "OPENCODE_CONFIG_CONTENT=stale" || kv == "OPENCODE_CONFIG_CONTENT=" {
			t.Fatalf("stale OPENCODE_CONFIG_CONTENT leaked: %q", kv)
		}
		if strings.HasPrefix(kv, "OPENCODE_CONFIG_CONTENT=") {
			content = append(content, kv)
		}
	}
	if len(content) != 1 || content[0] != "OPENCODE_CONFIG_CONTENT=fresh" {
		t.Fatalf("OPENCODE_CONFIG_CONTENT entries = %v", content)
	}
	if !slices.ContainsFunc(env, func(kv string) bool { return kv == "OLLAMA_API_KEY=probe" }) {
		t.Fatal("the subprocess must inherit OLLAMA_API_KEY — the config references it")
	}
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "HOME=") }) {
		t.Fatal("HOME must stay in the subprocess env")
	}
}
