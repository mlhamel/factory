package setup

import (
	"errors"
	"github.com/mlhamel/factory/internal/queue"
	"strings"
	"testing"
)

// prereqsPath repoints PATH at a fresh empty dir: exec.LookPath
// resolves nothing there, so the prereq probes run from scratch — no
// package manager (family undetected, docs pointers) and both binaries
// absent. Tests drop exactly the stubs a case needs into the dir.
func prereqsPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	return dir
}

// prereqDockerHealthyBody is a docker stub answering the prereq stage's
// info probe with a daemon-server version; other invocations exit 0.
func prereqDockerHealthyBody(version string) string {
	return "#!/bin/sh\ncase $1 in info) echo 'version=" + version + "';; esac\nexit 0\n"
}

// prereqDockerDownBody is a docker stub whose daemon is unreachable:
// the probe exits 1 with the daemon's connect error on stderr, which
// the detail line quotes back.
const prereqDockerDownBody = "#!/bin/sh\necho 'Cannot connect to the Docker daemon at unix:///var/run/docker.sock' >&2\nexit 1\n"

func TestHostPackageManager(t *testing.T) {
	families := []struct {
		bin  string // the manager stub to drop on the path, "" for none
		want string
	}{
		{"", ""},
		{"apt-get", "apt"},
		{"dpkg", "apt"},
		{"dnf", "dnf"},
		{"yum", "yum"},
		{"apk", "apk"},
		{"pacman", "pacman"},
	}
	for _, tc := range families {
		t.Run(tc.bin, func(t *testing.T) {
			dir := prereqsPath(t)
			if tc.bin != "" {
				stubBin(t, dir, tc.bin, "exit 0")
			}
			if got := hostPackageManager(); got != tc.want {
				t.Fatalf("hostPackageManager() = %q, want %q", got, tc.want)
			}
		})
	}
	// The probe list, not the PATH, decides: apt-get sits ahead of dnf
	// in it, so a host with both resolves to the apt family.
	t.Run("apt-get ahead of dnf", func(t *testing.T) {
		dir := prereqsPath(t)
		stubBin(t, dir, "dnf", "exit 0")
		stubBin(t, dir, "apt-get", "exit 0")
		if got := hostPackageManager(); got != "apt" {
			t.Fatalf("hostPackageManager() = %q, want apt (probe-list order)", got)
		}
	})
}

func TestPrereqInstallCmdTable(t *testing.T) {
	// The distro table verbatim (#936): each family names its own
	// package — docker.io on apt, moby-engine on dnf, plain docker
	// elsewhere; git is plain everywhere — and an undetected family
	// names nothing at all.
	cases := []struct {
		family string
		git    string
		docker string
	}{
		{"apt", "sudo apt-get install -y git", "sudo apt-get install -y docker.io"},
		{"dnf", "sudo dnf install -y git", "sudo dnf install -y moby-engine"},
		{"yum", "sudo yum install -y git", "sudo yum install -y docker"},
		{"apk", "sudo apk add git", "sudo apk add docker"},
		{"pacman", "sudo pacman -S --noconfirm git", "sudo pacman -S --noconfirm docker"},
		{"", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.family, func(t *testing.T) {
			if got := prereqInstallCmd(tc.family, "git"); got != tc.git {
				t.Fatalf("prereqInstallCmd(%q, git) = %q, want %q", tc.family, got, tc.git)
			}
			if got := prereqInstallCmd(tc.family, "docker"); got != tc.docker {
				t.Fatalf("prereqInstallCmd(%q, docker) = %q, want %q", tc.family, got, tc.docker)
			}
		})
	}
}

func TestPrereqSetupStageAbsentStopsBothModes(t *testing.T) {
	// #936 AC1/AC2: a host without git, docker or any package manager —
	// the stage stops the pass in write and --check mode alike, each
	// prereq carrying its one remediation as a plain docs pointer.
	prereqsPath(t)
	for _, check := range []bool{false, true} {
		line, steps, stop := prereqSetupStage(check)
		if !stop {
			t.Fatalf("check=%v: want the stage to stop the pass", check)
		}
		for _, want := range []string{
			"git: absent — see https://git-scm.com",
			"docker: absent — see https://docs.docker.com/engine/install/",
		} {
			if !strings.Contains(line, want) {
				t.Fatalf("check=%v: line misses %q:\n%s", check, want, line)
			}
		}
		if len(steps) != 2 {
			t.Fatalf("check=%v: want two steps, got %d (%v)", check, len(steps), steps)
		}
		for i, want := range []string{"git", "docker"} {
			if steps[i].name != want {
				t.Fatalf("check=%v: step %d is %q, want %q", check, i, steps[i].name, want)
			}
			if steps[i].state != setupActionRequired {
				t.Fatalf("check=%v: %s state = %q, want %q", check, want, steps[i].state, setupActionRequired)
			}
			if steps[i].fix == "" {
				t.Fatalf("check=%v: %s carries no fix", check, want)
			}
		}
	}
}

func TestPrereqSetupStageAbsentWithPackageManager(t *testing.T) {
	// An apt-family host gets its own install command, not a docs
	// pointer — the one remediation each missing prereq names.
	dir := prereqsPath(t)
	stubBin(t, dir, "apt-get", "exit 0")
	line, steps, stop := prereqSetupStage(false)
	if !stop {
		t.Fatal("want the stage to stop the pass")
	}
	for _, want := range []string{
		"git: absent — sudo apt-get install -y git",
		"docker: absent — sudo apt-get install -y docker.io",
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("line misses %q:\n%s", want, line)
		}
	}
	for _, step := range steps {
		if step.fix == "" || strings.Contains(step.fix, "http") {
			t.Fatalf("%s fix is not the install command: %q", step.name, step.fix)
		}
	}
}

func TestPrereqSetupStageMissingGitOnly(t *testing.T) {
	// Docker healthy, git gone: the report pairs the one missing row
	// with the verified docker row — the dnf edition of the install fix.
	dir := prereqsPath(t)
	stubBin(t, dir, "dnf", "exit 0")
	stubBin(t, dir, "docker", prereqDockerHealthyBody("29.10.7"))
	line, steps, stop := prereqSetupStage(true)
	if !stop {
		t.Fatal("a missing git must stop the pass")
	}
	if !strings.Contains(line, "git: absent — sudo dnf install -y git") {
		t.Fatalf("line misses the dnf install fix:\n%s", line)
	}
	if !strings.Contains(line, "docker ok (server 29.10.7)") {
		t.Fatalf("line misses the healthy docker verdict:\n%s", line)
	}
	if len(steps) != 2 || steps[0].name != "git" || steps[0].state != setupActionRequired ||
		steps[1].name != "docker" || steps[1].state != setupVerified {
		t.Fatalf("want git action required + docker verified, got %v", steps)
	}
}

func TestPrereqSetupStageMissingDockerOnly(t *testing.T) {
	// Git healthy, docker binary gone on a pacman host: install
	// command only — the start/enable wording is reserved for a present
	// binary with a down daemon (#936 AC3).
	dir := prereqsPath(t)
	stubBin(t, dir, "git", "exit 0")
	stubBin(t, dir, "pacman", "exit 0")
	line, steps, stop := prereqSetupStage(true)
	if !stop {
		t.Fatal("a missing docker must stop the pass")
	}
	if !strings.Contains(line, "docker: absent — sudo pacman -S --noconfirm docker") {
		t.Fatalf("line misses the pacman install fix:\n%s", line)
	}
	if strings.Contains(line, "systemctl") || strings.Contains(line, "not reachable") {
		t.Fatalf("an absent binary must not get daemon wording:\n%s", line)
	}
	if !strings.Contains(line, "git ok") {
		t.Fatalf("line misses the healthy git verdict:\n%s", line)
	}
	if len(steps) != 2 || steps[0].name != "git" || steps[0].state != setupVerified ||
		steps[1].name != "docker" || steps[1].state != setupActionRequired {
		t.Fatalf("want git verified + docker action required, got %v", steps)
	}
}

func TestPrereqSetupStageDaemonDown(t *testing.T) {
	// Docker answers but the daemon does not (#936 AC3): the fix is
	// start and enable, never install — and the probe's stderr joins
	// the line so the reader sees how it failed.
	dir := prereqsPath(t)
	stubBin(t, dir, "docker", prereqDockerDownBody)
	line, step, ok, absent := dockerPrereq("apt")
	if ok {
		t.Fatal("a down daemon is not a healthy prereq")
	}
	if absent {
		t.Fatal("a down daemon is not a missing binary — it reports, it does not stop (#936/#746)")
	}
	wantLine := "docker: not reachable (Cannot connect to the Docker daemon at unix:///var/run/docker.sock) — start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST"
	if line != wantLine {
		t.Fatalf("daemon-down line:\nwant: %s\ngot:  %s", wantLine, line)
	}
	if step.state != setupActionRequired || step.fix != "start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST" {
		t.Fatalf("daemon-down step = %+v", step)
	}
	// The apk family starts the daemon through OpenRC, not systemd.
	_, step, _, _ = dockerPrereq("apk")
	if !strings.Contains(step.fix, "rc-service docker start; rc-update add docker default") {
		t.Fatalf("apk daemon-down fix misses the OpenRC recipe: %q", step.fix)
	}
}

func TestPrereqSetupStageHealthy(t *testing.T) {
	// Both binaries resolve and the daemon answers: a write pass is
	// the no-op it always was — no line, no rows (AC4) — while --check
	// reports both prereqs read-only with verified rows (AC5).
	dir := prereqsPath(t)
	stubBin(t, dir, "git", "exit 0")
	stubBin(t, dir, "docker", prereqDockerHealthyBody("29.10.7"))
	line, steps, stop := prereqSetupStage(false)
	if line != "" || len(steps) != 0 || stop {
		t.Fatalf("healthy write pass must be a no-op, got line %q, %d steps, stop %v", line, len(steps), stop)
	}
	line, steps, stop = prereqSetupStage(true)
	if stop {
		t.Fatal("healthy prereqs must not stop --check")
	}
	if want := "prereqs: git ok; docker ok (server 29.10.7)"; line != want {
		t.Fatalf("healthy check line:\nwant: %s\ngot:  %s", want, line)
	}
	if len(steps) != 2 {
		t.Fatalf("healthy check must carry two verified rows, got %d", len(steps))
	}
	for i, want := range []string{"git", "docker"} {
		if steps[i].name != want || steps[i].state != setupVerified || steps[i].fix != "" {
			t.Fatalf("healthy check row %d = %+v, want %s verified", i, steps[i], want)
		}
	}
}

func TestPrereqSetupStageDaemonUpUnknownVersion(t *testing.T) {
	// A docker that exits 0 with nothing parseable in the info output
	// still counts as healthy — the version degrades to "unknown".
	dir := prereqsPath(t)
	stubBin(t, dir, "git", "exit 0")
	stubBin(t, dir, "docker", "#!/bin/sh\nexit 0\n")
	line, step, ok, _ := dockerPrereq("")
	if !ok {
		t.Fatal("a docker whose info exits 0 is healthy even without a version")
	}
	if want := "docker ok (server unknown)"; line != want {
		t.Fatalf("unknown-version line:\nwant: %s\ngot:  %s", want, line)
	}
	if step.name != "docker" || step.state != setupVerified || step.fix != "" {
		t.Fatalf("unknown-version step = %+v, want docker verified", step)
	}
}

func TestSetupPrereqEarlyStopExits2(t *testing.T) {
	// #936 AC1/AC6: an early-stopped pass surfaces the same
	// ErrSetupAction wrap the CLI exit-2 path builds — report on
	// stdout, wrap on the error — with only the two prereq rows in it.
	prereqsPath(t)
	out, _, err := Setup(&queue.Env{Repo: "mlhamel/factory"}, SetupOptions{})
	if !errors.Is(err, ErrSetupAction) {
		t.Fatalf("early stop must wrap ErrSetupAction, got %v", err)
	}
	for _, want := range []string{
		"git: absent — see https://git-scm.com",
		"docker: absent — see https://docs.docker.com/engine/install/",
		"queue: setup action required (2)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("early report misses %q:\n%s", want, out)
		}
	}
}
