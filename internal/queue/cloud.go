package queue

import (
	"encoding/json"
	"os"
	"strings"
)

var cloudModelNames = map[string]string{
	"glm-5.3-flash:cloud":            "glm-5.3-flash",
	"glm-5.3:cloud":                  "glm-5.3",
	"glm-5.2:cloud":                  "glm-5.2",
	"inkling-2-small:cloud":          "inkling-2-small",
	"gemma4:cloud":                   "gemma4:31b",
	"deepseek-v4.1-flash:1214-cloud": "deepseek-v4.1-flash:1214",
}

func resolveCloudModel(model string) string {
	provider := ""
	name := model
	if i := strings.Index(model, "/"); i >= 0 {
		provider, name = model[:i], model[i+1:]
	}
	if mapped, ok := cloudModelNames[name]; ok {
		name = mapped
	} else {
		name = strings.TrimSuffix(name, ":cloud")
	}
	if provider != "" {
		return provider + "/" + name
	}
	return name
}

type cloudModelLimit struct {
	Context int `json:"context"`
}

type cloudModelSpec struct {
	Limit cloudModelLimit `json:"limit"`
}

type cloudProviderSpec struct {
	Package  string                    `json:"package"`
	Settings map[string]string         `json:"settings"`
	Models   map[string]cloudModelSpec `json:"models"`
}

type cloudPermissionSpec struct {
	Action   string `json:"action"`
	Resource string `json:"resource"`
	Effect   string `json:"effect"`
}

type cloudConfigSpec struct {
	Schema      string                       `json:"$schema"`
	Model       string                       `json:"model"`
	Providers   map[string]cloudProviderSpec `json:"providers"`
	Permissions []cloudPermissionSpec        `json:"permissions"`
}

func cloudConfigJSON(model string) ([]byte, error) {
	models := make(map[string]cloudModelSpec, len(cloudModelNames))
	for _, name := range cloudModelNames {
		models[name] = cloudModelSpec{Limit: cloudModelLimit{Context: 65536}}
	}
	return json.MarshalIndent(cloudConfigSpec{
		Schema: "https://opencode.ai/config.json",
		Model:  model,
		Providers: map[string]cloudProviderSpec{
			"ollama": {
				Package: "aisdk:@ai-sdk/openai-compatible",
				Settings: map[string]string{
					"baseURL": "https://ollama.com/v1",
					"apiKey":  "{env:OLLAMA_API_KEY}",
				},
				Models: models,
			},
		},
		Permissions: cloudPermissions(),
	}, "", "  ")
}

func cloudPermissions() []cloudPermissionSpec {
	return []cloudPermissionSpec{
		{Action: "shell", Resource: "*", Effect: "allow"},
		{Action: "shell", Resource: "rm *", Effect: "deny"},
		{Action: "shell", Resource: "sudo *", Effect: "deny"},
		{Action: "shell", Resource: "curl * | bash", Effect: "deny"},
		{Action: "shell", Resource: "curl * | sh", Effect: "deny"},
		{Action: "shell", Resource: "wget * | bash", Effect: "deny"},
		{Action: "shell", Resource: "wget * | sh", Effect: "deny"},
		{Action: "shell", Resource: "git push *", Effect: "deny"},
		{Action: "shell", Resource: "eval *", Effect: "deny"},
		{Action: "read", Resource: "~/.ssh/*", Effect: "deny"},
		{Action: "read", Resource: "~/.gnupg/*", Effect: "deny"},
		{Action: "read", Resource: "~/.aws/*", Effect: "deny"},
		{Action: "read", Resource: "~/.config/gh/*", Effect: "deny"},
		{Action: "read", Resource: "~/.config/gcloud/*", Effect: "deny"},
		{Action: "read", Resource: "~/.azure/*", Effect: "deny"},
		{Action: "read", Resource: "~/.kube/*", Effect: "deny"},
		{Action: "read", Resource: "~/.docker/*", Effect: "deny"},
		{Action: "read", Resource: "~/.npmrc", Effect: "deny"},
		{Action: "read", Resource: "~/.netrc", Effect: "deny"},
		{Action: "read", Resource: "*.pem", Effect: "deny"},
		{Action: "read", Resource: "*.key", Effect: "deny"},
		{Action: "read", Resource: "*.env", Effect: "deny"},
		{Action: "read", Resource: "*.env.*", Effect: "deny"},
		{Action: "read", Resource: "*.env.example", Effect: "allow"},
		{Action: "external_directory", Resource: "~/.ssh/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.gnupg/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.aws/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.config/gh/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.config/gcloud/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.azure/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.kube/*", Effect: "deny"},
		{Action: "external_directory", Resource: "~/.docker/*", Effect: "deny"},
	}
}

func cloudSubprocessEnv(content string) []string {
	env := make([]string, 0, len(os.Environ())+1)
	for _, kv := range os.Environ() {
		name := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			name = kv[:i]
		}
		if name == "OPENCODE_CONFIG" || name == "OPENCODE_CONFIG_CONTENT" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "OPENCODE_CONFIG_CONTENT="+content)
}
