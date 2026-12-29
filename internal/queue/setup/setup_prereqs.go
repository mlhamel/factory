package setup

import (
	"context"
	"github.com/mlhamel/factory/internal/queue"
	"os/exec"
	"strings"
	"time"
)

// prereqInstallCmds is the whole distro remediation table (#936): per
// family, the exact install command per prereq — [0] git, [1] docker —
// with the distro's own package name (docker.io on the apt family,
// moby-engine on dnf, plain docker elsewhere). These commands are the
// one remediation a missing prereq names; setup itself installs
// nothing.
var prereqInstallCmds = map[string][2]string{
	"apt":    {"sudo apt-get install -y git", "sudo apt-get install -y docker.io"},
	"dnf":    {"sudo dnf install -y git", "sudo dnf install -y moby-engine"},
	"yum":    {"sudo yum install -y git", "sudo yum install -y docker"},
	"apk":    {"sudo apk add git", "sudo apk add docker"},
	"pacman": {"sudo pacman -S --noconfirm git", "sudo pacman -S --noconfirm docker"},
}

// prereqFamilyBins maps each distro's identifying helper binaries to
// the remediation family (#936), in probe order: the first binary that
// resolves on PATH names the family. dpkg alone is still the apt
// family — apt-get is that family's frontend and leads the probes.
var prereqFamilyBins = []struct {
	bin, family string
}{
	{"apt-get", "apt"},
	{"dpkg", "apt"},
	{"dnf", "dnf"},
	{"yum", "yum"},
	{"apk", "apk"},
	{"pacman", "pacman"},
}

// hostPackageManager resolves the distro family the remediations speak
// (#936) from that probe order; an empty result means nothing
// resolved: a missing prereq then points at the upstream docs instead
// of naming a package that may not exist.
func hostPackageManager() string {
	for _, probe := range prereqFamilyBins {
		if _, err := exec.LookPath(probe.bin); err == nil {
			return probe.family
		}
	}
	return ""
}

// prereqInstallCmd is the one install command a family offers per
// prereq; an empty family has none.
func prereqInstallCmd(family, prereq string) string {
	if cmds, ok := prereqInstallCmds[family]; ok {
		if prereq == "git" {
			return cmds[0]
		}
		return cmds[1]
	}
	return ""
}

// installOrPointer is the exact-one-remediation shape (#936): the
// family's install command when one resolved, else the plain docs
// pointer — never both, never an invented package name.
func installOrPointer(cmd, docs string) string {
	if cmd == "" {
		return "see " + docs
	}
	return cmd
}

// prereqSetupStage is setup's earliest stage (#936): git and docker —
// the two binaries every later stage silently leans on — are verified
// before any credential or machine-touching step runs. One line and
// one report row per prereq; a missing binary carries its single
// remediation (the host package manager's own install command, or the
// plain upstream-docs pointer), and docker present but daemon-down is
// distinct from docker absent: start and enable, not install. The
// early stop fires on a missing binary only (#936 AC1): docker present
// but unreachable is an action-required row in both modes while the
// pass continues — the sandbox preflight stays the non-fatal authority
// for a down daemon (#646, #746) — and the minimal early report is the
// same wrap the CLI stage builds, exiting 2 like every
// action-required one. A healthy write pass is the no-op it always was
// (no lines, no report rows), while --check always reports both
// prereqs read-only, verified rows when healthy.
func prereqSetupStage(check bool) (string, []setupStep, bool) {
	family := hostPackageManager()
	gitLine, gitStep, gitOK := gitPrereq(family)
	dockerLine, dockerStep, dockerOK, dockerAbsent := dockerPrereq(family)
	if gitOK && dockerOK && !check {
		return "", nil, false
	}
	return "prereqs: " + gitLine + "; " + dockerLine,
		[]setupStep{gitStep, dockerStep},
		!gitOK || dockerAbsent
}

// gitPrereq probes the git binary (#936): LookPath only — no pass
// executes git (queue.RepoSlug works from the env, not a clone), so the
// binary merely has to resolve. A miss carries its one remediation.
func gitPrereq(family string) (string, setupStep, bool) {
	if _, err := exec.LookPath("git"); err == nil {
		return "git ok", setupStep{name: "git", state: setupVerified}, true
	}
	fix := installOrPointer(prereqInstallCmd(family, "git"), "https://git-scm.com")
	return "git: absent — " + fix,
		setupStep{name: "git", state: setupActionRequired, fix: fix}, false
}

// dockerPrereq classifies docker three ways (#936): the binary is gone
// (the family's install command, or the docs pointer), the binary
// answers but the daemon does not (start and enable — on the apk
// family through OpenRC), or the daemon is up and the server version
// joins the line. The probe is the same read-only docker info the
// sandbox preflight runs, capped at the same 30s budget. The trailing
// booleans split the two unhealthy shapes: a missing binary stops the
// pass, a down daemon reports its action item and lets the pass
// continue — the #746 preflight stays the non-fatal authority there.
func dockerPrereq(family string) (string, setupStep, bool, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, stderr, err := queue.DockerRun(ctx, "info", "--format", "version={{.ServerVersion}}")
	switch {
	case err != nil && queue.ExecNotFound(err):
		fix := installOrPointer(prereqInstallCmd(family, "docker"), "https://docs.docker.com/engine/install/")
		return "docker: absent — " + fix,
			setupStep{name: "docker", state: setupActionRequired, fix: fix}, false, true
	case err != nil:
		fix := "start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST"
		if family == "apk" {
			fix = "start the docker daemon (rc-service docker start; rc-update add docker default) or check DOCKER_HOST"
		}
		detail := ""
		if stderr != "" {
			detail = " (" + stderr + ")"
		}
		return "docker: not reachable" + detail + " — " + fix,
			setupStep{name: "docker", state: setupActionRequired, fix: fix}, false, false
	default:
		version, _, _ := strings.Cut(strings.TrimSpace(out), " ")
		version = strings.TrimPrefix(version, "version=")
		if version == "" {
			version = "unknown"
		}
		return "docker ok (server " + version + ")",
			setupStep{name: "docker", state: setupVerified}, true, false
	}
}
