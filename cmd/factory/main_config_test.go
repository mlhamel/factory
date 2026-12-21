package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

func pinConfigEnv(t *testing.T, dir string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, k := range []string{
		"QUEUE_LOG_DIR", "QUEUE_BOT_USER", "QUEUE_REVIEW_STATE_FILE",
		"QUEUE_MAX_PARALLEL", "QUEUE_MODEL", "QUEUE_SIGNALS",
		"QUEUE_CONFLICT_MAX_ATTEMPTS", "QUEUE_TIMEOUT_SECONDS",
		"QUEUE_EGRESS_ALLOW_HOSTS", "QUEUE_DOCKER_IMAGE",
		"QUEUE_DOCKER_SCRIPT", "QUEUE_TIMER_INTERVAL", "QUEUE_PROVIDER", "OPENCODE_VERSION",
	} {
		t.Setenv(k, "")
	}
	t.Setenv("QUEUE_REPO", "mlhamel/factory")
	t.Setenv("QUEUE_REPO_DIR", dir)
	t.Setenv("PATH", t.TempDir())
}

func writeRepoConfig(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "factory.toml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQueueConfigErrGateRefusesEveryVerb(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, "max_parallel = 2\nmax_parallel = 3\n")
	for _, verb := range []string{"status", "run", "list", "config"} {
		t.Run(verb, func(t *testing.T) {
			pinConfigEnv(t, dir)
			_, errMsg, code := Run([]string{verb}, "factory", queue.FromEnv())
			if code != 1 {
				t.Fatalf("a broken factory.toml must refuse every verb, want exit 1, got %d", code)
			}
			if !strings.Contains(errMsg, "factory.toml: line 2") || !strings.Contains(errMsg, "duplicate key") {
				t.Errorf("stderr must name the file, line and problem, got %q", errMsg)
			}
		})
	}
}

func assertCfgRow(t *testing.T, out, key, value, source string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == key && fields[1] == value && fields[2] == source {
			return
		}
	}
	t.Errorf("stdout must show the row %s %s %s:\n%s", key, value, source, out)
}

func TestQueueConfigVerbPrintsEffectiveConfig(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, "max_parallel = 4\nmodel = \"p/m\"\n")
	pinConfigEnv(t, dir)
	out, errMsg, code := Run([]string{"config"}, "factory", queue.FromEnv())
	if code != 0 || errMsg != "" {
		t.Fatalf("want exit 0, got %d stderr %q", code, errMsg)
	}
	header := filepath.Join(dir, "factory.toml") + " (file overrides the defaults; env overrides the file)"
	if !strings.Contains(out, header) {
		t.Errorf("stdout must carry the config header %q:\n%s", header, out)
	}
	assertCfgRow(t, out, "max_parallel", "4", "file")
	assertCfgRow(t, out, "model", "p/m", "file")
}

// cmdWantDefaultEgress is the fence default list expected verbatim in
// the queue config output (#649) — the no-op checkout's effective list.
const cmdWantDefaultEgress = "api.github.com,github.com,proxy.golang.org,sum.golang.org,crates.io,index.crates.io,static.crates.io,static.rust-lang.org,registry.npmjs.org,models.opencode.ai"

func writeDockerEgressFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docker", "egress-allow-hosts.txt"), []byte(
		"# fence defaults (#649)\napi.github.com\ngithub.com\nproxy.golang.org\nsum.golang.org\ncrates.io\nindex.crates.io\nstatic.crates.io\nstatic.rust-lang.org\nregistry.npmjs.org\nmodels.opencode.ai\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestQueueConfigVerbPrintsEgressAllowList(t *testing.T) {
	dir := t.TempDir()
	writeDockerEgressFixture(t, dir)
	writeRepoConfig(t, dir, "egress_allow_hosts = \"host.docker.internal\"\n")
	pinConfigEnv(t, dir)
	t.Setenv("QUEUE_EGRESS_ALLOW_HOSTS", "registry.example.org")
	out, errMsg, code := Run([]string{"config"}, "factory", queue.FromEnv())
	if code != 0 || errMsg != "" {
		t.Fatalf("want exit 0, got %d stderr %q", code, errMsg)
	}
	assertCfgRow(t, out, "egress_allow_hosts", "registry.example.org", "env")
	if !strings.Contains(out, cmdWantDefaultEgress+",registry.example.org default + env\n") {
		t.Errorf("stdout must show the effective allow-list row with env extras:\n%s", out)
	}
}

func TestQueueConfigFlagTargetResolvesFile(t *testing.T) {
	dir := t.TempDir()
	pinConfigEnv(t, dir)
	other := t.TempDir()
	writeRepoConfig(t, other, "max_parallel = 9\n")
	out, errMsg, code := Run([]string{"config", "--repo", "x/y", "--dir", other}, "factory", queue.FromEnv())
	if code != 0 || errMsg != "" {
		t.Fatalf("want exit 0, got %d stderr %q", code, errMsg)
	}
	if !strings.Contains(out, filepath.Join(other, "factory.toml")) {
		t.Errorf("stdout must name the flag target's config file:\n%s", out)
	}
	assertCfgRow(t, out, "max_parallel", "9", "file")
}

func TestSetupGateRefusesBrokenConfig(t *testing.T) {
	dir := t.TempDir()
	writeRepoConfig(t, dir, "model = gpt-5\n")
	pinConfigEnv(t, dir)
	_, errMsg, code := Run([]string{"setup"}, "factory", queue.FromEnv())
	if code != 1 {
		t.Fatalf("setup must refuse a broken factory.toml, want exit 1, got %d", code)
	}
	if !strings.Contains(errMsg, "factory.toml: line 1") {
		t.Errorf("stderr must name the failing line, got %q", errMsg)
	}
}
