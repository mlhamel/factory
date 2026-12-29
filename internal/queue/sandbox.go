package queue

// Sandbox preflight (#646): `factory sandbox check` verifies the
// docker/gvisor sandbox prerequisites before any sandboxed session runs —
// daemon reachability, the session-run script, the session image
// (together with its base image unless a configured registry ref replaces
// the local tag pair) at the versions.env OPENCODE_VERSION pin, the
// QUEUE_SANDBOX knob value, the runtime registration (runsc under gvisor)
// and python3 for the fence
// egress proxy. A drain pass with QUEUE_SANDBOX set runs the same checks
// before claiming, so a broken sandbox aborts the pass with the report
// logged instead of claiming into sessions that die seconds into docker
// setup. The #699 empty-knob host mode has no docker sessions, so it runs
// none of that docker stack — the daemon, knob-value and python3 checks
// still report, the rest print a host-mode "not needed" line (#720). --live
// goes one step further and probes the real fence: a temp
// --internal network, an egress-proxy.py bound to its gateway, and a
// trivial container whose curls must show example.com blocked at the
// fence, api.github.com tunneled through the proxy, and the
// host.docker.internal model gateway still reachable directly.

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// sandboxKnobFileKeys are the knobs a `sandbox check` backfills from the
// drainer EnvironmentFile: from a shell the process env often lacks what
// systemd feeds the drain pass, and the check must test what the drainer
// will actually see. The same keys envFileKnobs carries.
var sandboxKnobFileKeys = []string{
	"QUEUE_SANDBOX",
	"QUEUE_DOCKER_SCRIPT",
	"QUEUE_DOCKER_IMAGE",
	"QUEUE_DOCKER_RUNTIME",
}

// sandboxKnobs is the resolved QUEUE_SANDBOX / QUEUE_DOCKER_* set the
// preflight tests: the drain pass holds these in its environment (systemd
// EnvironmentFile), while a shell `sandbox check` may only have them in
// the env file — resolveSandboxKnobs fills the gap.
type sandboxKnobs struct {
	sandbox string
	script  string
	image   string
	runtime string
}

// resolveSandboxKnobs reads QUEUE_SANDBOX and the QUEUE_DOCKER_* knobs
// with the process env winning and each knob it leaves unset backfilled
// from the installed drainer EnvironmentFile
// (<UnitDir>/opencode-queue@<slug>.env) — the same file systemd feeds the
// drain pass, so the report from a shell matches what the next pass runs
// under. On that drainer env the env-file read is a no-op. The image
// knob has one more layer behind the env file (#722): the repo's
// factory.toml image key, already folded into e.DockerImage (env beats
// file), fills the image knob when neither the process env nor the env
// file names one — the same precedence the run walks.
func resolveSandboxKnobs(e *Env) sandboxKnobs {
	fileVals := envFileKnobValues(filepath.Join(e.UnitDir, instanceEnvName(e)), sandboxKnobFileKeys)
	pick := func(key, proc string) string {
		if v := strings.TrimSpace(proc); v != "" {
			return v
		}
		return fileVals[key]
	}
	knobs := sandboxKnobs{
		sandbox: pick("QUEUE_SANDBOX", os.Getenv("QUEUE_SANDBOX")),
		script:  pick("QUEUE_DOCKER_SCRIPT", os.Getenv("QUEUE_DOCKER_SCRIPT")),
		image:   pick("QUEUE_DOCKER_IMAGE", os.Getenv("QUEUE_DOCKER_IMAGE")),
		runtime: pick("QUEUE_DOCKER_RUNTIME", os.Getenv("QUEUE_DOCKER_RUNTIME")),
	}
	if knobs.image == "" {
		knobs.image = strings.TrimSpace(e.DockerImage)
	}
	return knobs
}

// envFileKnobValues parses KEY=value lines and keeps the first value for
// each requested key. Comment and blank lines are skipped — the format
// writeEnvFile writes and systemd's EnvironmentFile reads.
func envFileKnobValues(path string, keys []string) map[string]string {
	vals := map[string]string{}
	data, err := os.ReadFile(path)
	if err != nil {
		return vals
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if _, seen := vals[key]; !seen && slices.Contains(keys, key) {
			vals[key] = strings.TrimSpace(value)
		}
	}
	return vals
}

// sandboxReport accumulates the check lines: one ok line per passing
// check, one FAIL line plus one indented fix per failing one, and warn
// lines for loud, non-gating posture notes.
type sandboxReport struct {
	lines []string
	ran   int
	fails int
}

func (r *sandboxReport) header(s string) { r.lines = append(r.lines, s) }

func (r *sandboxReport) ok(s string) {
	r.ran++
	r.lines = append(r.lines, "ok:   "+s)
}

// fail records a failed check and prints its exact fix under it, one line
// per `\n`-separated fix line — the issue's contract: every failure names
// the check and the exact fix.
func (r *sandboxReport) fail(name, detail, fix string) {
	r.ran++
	r.fails++
	r.lines = append(r.lines, "FAIL: "+name+": "+detail)
	for _, line := range strings.Split(fix, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		r.lines = append(r.lines, "      fix: "+strings.TrimSpace(line))
	}
}

// warn records a check that ran, failed nothing, and must still be
// loud: the drain proceeds (the summary and the die key on fails only)
// but the posture the line names must not be read as verified. It
// counts as a ran check so the "n of m checks failed" denominator
// stays honest.
func (r *sandboxReport) warn(s string) {
	r.ran++
	r.lines = append(r.lines, "warn: "+s)
}

func (r *sandboxReport) String() string {
	return strings.Join(r.lines, "\n") + "\n"
}

// dockerRun runs one docker CLI call and returns stdout plus trimmed
// stderr; docker errors land on stderr, so callers quote it directly.
func dockerRun(ctx context.Context, args ...string) (string, string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	return stdout.String(), strings.TrimSpace(stderr.String()), err
}

func execNotFound(err error) bool {
	var execErr *exec.Error
	return errors.As(err, &execErr)
}

// versionsEnvOpenCodeRe matches the ${OPENCODE_VERSION:-x.y.z} default
// assignment versions.env carries; a pre-set OPENCODE_VERSION env var wins
// over it — the same keep-pre-set rule the sourced file itself follows.
var versionsEnvOpenCodeRe = regexp.MustCompile(`\$\{OPENCODE_VERSION:-([^}"]+)\}`)

// sandboxImagePin resolves the image tag pin the session-run script will
// actually run with: a pre-set OPENCODE_VERSION wins, else the
// versions.env beside the script (its ../versions.env — under a
// QUEUE_DOCKER_SCRIPT override that is the override's checkout, exactly
// what sandboxScriptFor's own sourcing reads).
func sandboxImagePin(scriptPath string) (string, error) {
	if v := strings.TrimSpace(os.Getenv("OPENCODE_VERSION")); v != "" {
		return v, nil
	}
	versionsPath := filepath.Join(filepath.Dir(scriptPath), "..", "versions.env")
	data, err := os.ReadFile(versionsPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", versionsPath, err)
	}
	m := versionsEnvOpenCodeRe.FindSubmatch(data)
	if m == nil {
		return "", fmt.Errorf("no ${OPENCODE_VERSION:-x.y.z} default in %s", versionsPath)
	}
	return string(m[1]), nil
}

// SandboxCheck runs the full sandbox preflight and returns the report
// text plus a DieError when any check failed. The CLI prints the report
// on stdout and the error on stderr (exit 1); a drain pass says the
// report into its log and aborts claiming on the error.
func SandboxCheck(e *Env, live bool) (string, error) {
	return sandboxCheck(e, live, true)
}

// sandboxCheck is SandboxCheck's core, with pullMissing deciding what a
// locally absent image is worth: the pullers (the run preflight,
// `factory sandbox check`, a write-mode setup pass) run the #723
// host-side pull before the pass claims, while setup's --check reports
// the would-pull instead — a docker pull writes the image store, and a
// check-mode pass writes nothing (#746 review).
func sandboxCheck(e *Env, live, pullMissing bool) (string, error) {
	k := resolveSandboxKnobs(e)
	r := &sandboxReport{}
	head := "sandbox preflight (QUEUE_SANDBOX=" + k.sandbox
	if live {
		head += ", --live"
	}
	r.header(head + ")")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// One docker info serves the daemon check and the runtime registry
	// the runsc check reads — the exact registry `docker run --runtime`
	// consults.
	var runtimes []string
	dockerOK := false
	out, stderr, err := dockerRun(ctx, "info", "--format",
		"version={{.ServerVersion}} runtimes={{range $name, $_ := .Runtimes}}{{$name}} {{end}}")
	switch {
	case err != nil && execNotFound(err):
		r.fail("docker daemon reachable", "docker not on PATH",
			"install docker (docs/queue-docker.md)")
	case err != nil:
		r.fail("docker daemon reachable", stderr,
			"start the docker daemon (sudo systemctl start docker) or check DOCKER_HOST")
	default:
		version, runtimesLine, _ := strings.Cut(strings.TrimSpace(out), " runtimes=")
		runtimes = strings.Fields(runtimesLine)
		dockerOK = true
		r.ok("docker daemon reachable (server " + strings.TrimPrefix(version, "version=") + ")")
	}

	// The empty knob is host mode (#699): sessions run on the host and
	// never fork session-run.sh, so none of the docker-session
	// infrastructure is in play. The drain pass skips the whole preflight
	// for this knob (claimDrainTasks); the check mirrors that (#720) and
	// reports host mode instead of demanding the script host sessions
	// would never run.
	var scriptPath string
	if k.sandbox == "" {
		r.ok("session-run script not needed (host mode: no docker sessions, so no script, images or egress fence to check)")
	} else {
		p, scriptErr := sandboxDockerScript(e, k.sandbox, k.script)
		if scriptErr != nil {
			r.fail("session-run script available", strings.TrimPrefix(scriptErr.Error(), "queue: "),
				"restore docker/session-run.sh in the queue checkout or point QUEUE_DOCKER_SCRIPT at an executable copy")
		} else {
			r.ok("session-run script available (" + p + ")")
			scriptPath = p
		}
	}

	// The image checks only mean something once the script is resolved:
	// the pin comes from the versions.env beside whichever script runs,
	// and without a runnable script there are no docker sessions anyway.
	if scriptPath != "" {
		sandboxCheckImages(e, k, scriptPath, dockerOK, ctx, r, pullMissing)
	}

	knobErr := sandboxValidate(k.sandbox)
	switch {
	case knobErr != nil:
		r.fail("QUEUE_SANDBOX knob value", strings.TrimPrefix(knobErr.Error(), "queue: "),
			"set QUEUE_SANDBOX to empty, docker or gvisor in the environment or "+instanceEnvName(e))
	case k.sandbox == "":
		r.ok("QUEUE_SANDBOX knob value (empty — sessions run on the host; set docker or gvisor to sandbox them)")
	default:
		r.ok("QUEUE_SANDBOX knob value: " + k.sandbox)
	}

	// Under gvisor the run needs the runsc runtime; an explicit
	// QUEUE_DOCKER_RUNTIME wins over the injected default (the same
	// precedence sessionRunDocker applies), so the check follows the
	// effective value.
	effectiveRuntime := k.runtime
	if effectiveRuntime == "" && k.sandbox == "gvisor" {
		effectiveRuntime = "runsc"
	}
	// Host mode never sits a session container down, so the runtime
	// registry is beside the point (#720).
	if k.sandbox != "" {
		runscFix := ""
		if effectiveRuntime == "runsc" {
			runscFix = sandboxRunscFixText(e, k)
		}
		sandboxCheckRuntime(effectiveRuntime, runtimes, dockerOK, runscFix, r)
	}

	// #805 — on a WSL2 host the posture must be loud: docker sandbox is
	// the supported route, gvisor is stated only once its proof landed,
	// and an unset knob is a host-mode warning, never a silent downgrade.
	sandboxPostureWSL2(k, effectiveRuntime, knobErr, dockerOK, live, r)

	if p, err := exec.LookPath("python3"); err != nil {
		r.fail("python3 on the host", "not on PATH",
			"install python3 (e.g. sudo apt-get install python3) — the fence egress proxy needs it")
	} else {
		r.ok("python3 on the host (" + p + ")")
	}

	// #860 — provider-scoped fencing, rendered only when a provider is
	// selected (an unset provider keeps the pre-#860 behavior: no row,
	// nothing carved). The launcher's resolveProviderKey gates the key
	// exactly as the launch will — unknown provider, shaped-out key or
	// missing key fail closed here too, just earlier; ollama on a local
	// model genuinely needs no key. Container sessions additionally get
	// the carve rows; host-mode sessions inherit the host env, so the
	// -e carve and the fence host have nothing to check there.
	if prov := strings.ToLower(strings.TrimSpace(e.Provider)); prov != "" {
		res, keyErr := resolveProviderKey(prov, e.Model)
		switch {
		case keyErr != nil:
			r.fail("provider fence carve ("+prov+")", keyErr.Error(),
				"set QUEUE_PROVIDER to "+strings.Join(providerNames, ", ")+
					"; supply the key via its env var or the factory key store (factory setup)")
		case k.sandbox == "":
			r.ok("provider fence carve not needed (host mode: " + prov +
				" sessions inherit the host env — no -e carve or fence host applies)")
		default:
			keyDesc := "the " + res.EnvVar + " env var carries the key"
			if res.Source == "file" {
				keyDesc = "the key store at " + res.KeyPath + " holds the key"
			} else if res.Source == "" {
				keyDesc = "no key to carve (ollama local model — the session needs none)"
			}
			if host := providerEgressHost(prov); host == "" {
				r.ok("provider fence carve: no extra fence host (" + prov +
					"'s API is the local gateway — direct via NO_PROXY, never through the allow-list); " + keyDesc)
			} else {
				r.ok("provider fence carve: " + host + " rides the fence allow-list; " + keyDesc)
			}
		}
	}

	if live {
		// The fence stands around docker sessions; host mode has no
		// fence to probe (#720).
		if k.sandbox == "" {
			r.ok("fence live probe not needed (host mode: no egress fence without docker sessions)")
		} else {
			sandboxLiveProbe(e, k, effectiveRuntime, scriptPath, dockerOK, r)
		}
	}

	if r.fails > 0 {
		return r.String(), DieError{msg: fmt.Sprintf("sandbox preflight failed: %d of %d checks failed", r.fails, r.ran)}
	}
	return r.String(), nil
}

// sandboxPullTimeout bounds one host-side pull of a missing image: a
// fresh multi-GB session image can take minutes, far past the 30s
// preflight context, so each pull runs on its own timeout. The drain
// pass sitting on the pull is the design (#723): pull before claiming,
// once, and the image stays cached on the daemon for the sessions.
var sandboxPullTimeout = 10 * time.Minute

// sandboxPullImage pulls one image on the host — docker pull, never
// inside the session, so the egress fence never sees registry traffic.
// It returns a single report line: docker prints multi-line progress
// and errors on stderr, and a report check is one line, so a pull
// failure flattens. A timeout kills the exec (the report then names the
// deadline) because a context deadline kills the process, not the error.
func sandboxPullImage(tag string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), sandboxPullTimeout)
	defer cancel()
	_, stderr, err := dockerRun(ctx, "pull", tag)
	if err == nil {
		return "", true
	}
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Sprintf("absent locally; docker pull %s did not finish in %s — pre-pull the image host-side, then rerun", tag, sandboxPullTimeout), false
	}
	detail := strings.ReplaceAll(strings.TrimSpace(stderr), "\n", "; ")
	if detail == "" {
		detail = err.Error()
	}
	return fmt.Sprintf("absent locally; docker pull %s failed: %s", tag, detail), false
}

// sandboxImageRefPin derives the pin an image ref's tag carries (#1053):
// the tag is the pin the image was built at — factory-queue-factory:9.9.9
// pins 9.9.9 — so the marker to expect in the image is
// /etc/queue-image-build-<tag>. A digest ref (img@sha256:…) carries no
// tag and a port inside a path (localhost:5000/img) is not one: both
// return "". A bare name:port has no slash, so its colon segment is read
// as the tag it is to docker — `docker build -t localhost:5000` is a
// valid tag ref — and the pin is that port-looking segment.
func sandboxImageRefPin(ref string) string {
	if strings.Contains(ref, "@") {
		return ""
	}
	slash := strings.LastIndex(ref, "/")
	colon := strings.LastIndex(ref, ":")
	if colon > slash {
		return ref[colon+1:]
	}
	return ""
}

// sandboxMarkerLineRe matches the one-line recipe the image recipes
// bake in (docker/base.Dockerfile and the docker/projects ones):
// printf 'pin=%s sha=%s built=%s\n' OPENCODE_VERSION GIT_SHA BUILD_DATE.
var sandboxMarkerLineRe = regexp.MustCompile(`^pin=(\S+)\s+sha=(\S+)\s+built=(\S+)\s*$`)

// sandboxReadImageMarker reads /etc/queue-image-build-<pin> out of the
// local image without running it: docker create (it only creates —
// nothing starts), docker cp … - streams the file through stdout as a
// tar, and docker rm runs in defer so no probe container outlives the
// check (#1053). The caller only asks after `docker image inspect`
// proved the tag local and the pull step settled, so create can never
// pull behind the check's back and the no-mutation rule stays intact.
func sandboxReadImageMarker(ctx context.Context, tag, pin string) (string, error) {
	name := fmt.Sprintf("queue-preflight-marker-%d-%d", os.Getpid(), time.Now().UnixNano())
	if _, stderr, err := dockerRun(ctx, "create", "--name", name, tag); err != nil {
		return "", fmt.Errorf("docker create %s: %s", tag, stderr)
	}
	defer dockerRun(ctx, "rm", name)
	out, stderr, err := dockerRun(ctx, "cp", name+":/etc/queue-image-build-"+pin, "-")
	if err != nil {
		return "", fmt.Errorf("docker cp: %s — the marker is absent", stderr)
	}
	tr := tar.NewReader(bytes.NewReader([]byte(out)))
	hdr, err := tr.Next()
	if err != nil {
		return "", fmt.Errorf("the docker cp stream carries no marker file: %v", err)
	}
	if hdr.Typeflag != tar.TypeReg {
		return "", fmt.Errorf("the marker entry %s is not a regular file", hdr.Name)
	}
	data, err := io.ReadAll(tr)
	if err != nil {
		return "", fmt.Errorf("reading the marker out of the docker cp stream: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if m := sandboxMarkerLineRe.FindStringSubmatch(line); m != nil {
			return line, nil
		}
	}
	return "", fmt.Errorf("no parsable pin= sha= built= line in %q", strings.TrimSpace(string(data)))
}

// sandboxImageMarkerFix is the one remediation every marker failure
// names (#1053): rebuild at the expected pin, or move to a tag whose
// build matches it, or refresh the host slot to pick the rebuild up.
// The rebuild lead is repo-aware (#1098): only a repo dir that
// implements the factory recipe — versions.env at the root AND
// docker/build.sh, the files make docker-build consumes — keeps the
// rebuild hint. A CI-published queue image's repo carries neither file,
// so make docker-build there names a recipe that does not exist, and
// the FAIL leads with the tag-key / host-slot hints instead: the
// executable alternatives for an image no repo-side command rebuilds.
func sandboxImageMarkerFix(e *Env) string {
	if sandboxRepoHasBuildRecipe(e.RepoDir) {
		return "run make docker-build in " + e.RepoDir + " to rebuild the image at the expected pin\n" +
			"or bump the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) to a tag built at its pin\n" +
			"or refresh the host slot (factory clean --apply, then setup) to re-pull the rebuilt image"
	}
	return "bump the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) to a tag built at its pin\n" +
		"or refresh the host slot (factory clean --apply, then setup) to re-pull the rebuilt image"
}

// sandboxRepoHasBuildRecipe reports whether the repo dir implements the
// factory image recipe the make docker-build hint names (#1098):
// versions.env at the root and docker/build.sh beside it. Two local file
// stats — no docker call, no network. Both files together are the
// signal: either alone is half a kitchen, and a false "yes" would print
// the unexecutable advice again, so a dir missing either gets the
// tag-key / host-slot remediation.
func sandboxRepoHasBuildRecipe(repoDir string) bool {
	if repoDir == "" {
		return false
	}
	_, err := os.Stat(filepath.Join(repoDir, "versions.env"))
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(repoDir, "docker", "build.sh"))
	return err == nil
}

// sandboxCheckImageMarker is the per-image half of the tag gate: after
// presence settled (present, or pulled in by the #723 host-side pull),
// the image must carry /etc/queue-image-build-<pin> with a parsable
// pin=sha=built= recipe line whose pin is the tag's pin — a stale
// rebuilt-but-not-repulled image aborts the claim here instead of
// running sessions against mismatched image and script pins (#1053).
// The provenance prints once per image on pass: pin, sha and built
// straight out of the marker, nothing compared against the calendar.
func sandboxCheckImageMarker(e *Env, ctx context.Context, r *sandboxReport, tag string) {
	fix := sandboxImageMarkerFix(e)
	pin := sandboxImageRefPin(tag)
	if pin == "" {
		r.fail("build marker "+tag,
			fmt.Sprintf("%s is a digest or no-tag ref — no pin derivable, /etc/queue-image-build-<pin> cannot even be named", tag), fix)
		return
	}
	path := "/etc/queue-image-build-" + pin
	line, err := sandboxReadImageMarker(ctx, tag, pin)
	if err != nil {
		r.fail("build marker "+tag,
			fmt.Sprintf("%s unreadable or unparsable in %s: %v", path, tag, err), fix)
		return
	}
	m := sandboxMarkerLineRe.FindStringSubmatch(line)
	if m == nil || m[1] != pin {
		shown := line
		if m != nil {
			shown = "pin=" + m[1]
		}
		r.fail("build marker "+tag,
			fmt.Sprintf("%s: marker %s but the tag pins %s", path, shown, pin), fix)
		return
	}
	r.ok(fmt.Sprintf("build marker %s: %s", tag, line))
}

// sandboxCheckImages verifies the session image (plus the base image for
// the default tag) the run will use, at the versions.env pin:
// QUEUE_DOCKER_IMAGE (or the factory.toml image key, #722) overrides the
// session tag (the same precedence session-run.sh applies), the default
// is the literal factory-queue-factory:<pin> layer the script names, and
// factory-queue-base:<pin> is its FROM. A missing image is pulled on the
// host before the pass claims (#723); only an image that stays absent
// fails the #646 check. The local layer tags (#639) keep their
// make docker-build fix — no registry carries them, so their pull
// attempt merely proves it — while a configured registry ref names the
// publish-or-fix-key outcome a claim would otherwise hit mid-session.
// A configured ref is self-contained: its FROM parent was baked in at
// publish time (the <repo>-session layer on ghcr, the recipe
// docs/queue-drainer.md documents), so the local base tag — the
// build-time ancestor of the make docker-build chain — drops out of the
// checks and never gates the claim.
// Once an image is confirmed local (#1053), its build marker
// /etc/queue-image-build-<pin> must exist, parse pin=/sha=/built= and
// carry the tag's pin — staleness gates the claim with the same
// make-docker-build remediation, and setup --check still pulls nothing
// because the marker read only ever touches a local image.
func sandboxCheckImages(e *Env, k sandboxKnobs, scriptPath string, dockerOK bool, ctx context.Context, r *sandboxReport, pullMissing bool) {
	pin, pinErr := sandboxImagePin(scriptPath)
	if pinErr != nil {
		r.fail("image pin resolvable", pinErr.Error(),
			"export OPENCODE_VERSION=x.y.z or restore the ${OPENCODE_VERSION:-x.y.z} default in the versions.env beside the session-run script")
		return
	}
	r.ok(fmt.Sprintf("image pin resolvable (OPENCODE_VERSION=%s)", pin))

	sessionTag := "factory-queue-factory:" + pin
	if k.image != "" {
		sessionTag = k.image
	}
	localFix := "run make docker-build in " + e.RepoDir + " — the local layer tag is not in any registry"
	checks := []struct{ name, tag, fix string }{
		{"session image " + sessionTag, sessionTag, localFix},
	}
	// The base image gate belongs to the default local tag pair only: a
	// configured registry ref carries its own FROM parent, baked in at
	// publish time, so the local base tag neither gates the claim nor
	// gets pulled.
	if k.image == "" {
		baseTag := "factory-queue-base:" + pin
		checks = append(checks, struct{ name, tag, fix string }{
			name: "base image " + baseTag,
			tag:  baseTag,
			fix:  localFix,
		})
	}
	for _, check := range checks {
		if !dockerOK {
			r.fail(check.name, "docker daemon unreachable — cannot verify", "")
			continue
		}
		_, _, err := dockerRun(ctx, "image", "inspect", check.tag)
		if err == nil {
			r.ok(check.name + " present")
			sandboxCheckImageMarker(e, ctx, r, check.tag)
			continue
		}
		detail, pulled := "", false
		if pullMissing {
			detail, pulled = sandboxPullImage(check.tag)
			if pulled {
				r.ok(check.name + " present (pulled — was missing)")
				sandboxCheckImageMarker(e, ctx, r, check.tag)
				continue
			}
		} else {
			detail = fmt.Sprintf("absent locally — setup --check pulls nothing; a full setup would docker pull %s host-side (#723)", check.tag)
		}
		if check.tag == k.image {
			r.fail(check.name, detail,
				"publish the image or fix the image key (QUEUE_DOCKER_IMAGE / factory.toml image, #722) — the #646 preflight refuses to claim while the session image is missing")
			continue
		}
		r.fail(check.name, detail, check.fix)
	}
}

// runscPinMissing is the recipe placeholder for an unresolved pin —
// the install preflight has no versions.env in scope — never a version
// literal that could go stale next to versions.env (#935).
const runscPinMissing = "<RUNSC_VERSION-pin-from-versions.env>"

// sandboxRunscFix renders the manual root-side recipe quoted from
// docs/queue-docker.md, "Prereq: the daemon must know the runtime", with
// the release pin interpolated: versions.env is the single source of the
// runsc pins, so this text carries no version of its own (#935).
func sandboxRunscFix(pin string) string {
	return `needs root on the docker host:
curl -L -o /tmp/gvisor.tar.bz2 ` + runscReleaseURL(pin) + `
tar -xjf /tmp/gvisor.tar.bz2 -C /tmp/gvisor/
mv /tmp/gvisor/runsc /tmp/gvisor/containerd-shim-runsc-v1 /usr/local/bin/
# /etc/docker/daemon.json (create or merge):
{ "runtimes": { "runsc": { "path": "/usr/local/bin/runsc" } } }
systemctl restart docker — drain first: production containers run on this daemon
see docs/queue-docker.md, "Prereq: the daemon must know the runtime"`
}

// sandboxRunscFixText renders the recipe for the sandbox check: the pin
// versions.env beside the session-run script resolves to, or the
// placeholder when it doesn't carry the pair.
func sandboxRunscFixText(e *Env, k sandboxKnobs) string {
	if pins, err := sandboxRunscPins(e, k); err == nil {
		return sandboxRunscFix(pins.Version)
	}
	return sandboxRunscFix(runscPinMissing)
}

func sandboxCheckRuntime(effectiveRuntime string, runtimes []string, dockerOK bool, runscFix string, r *sandboxReport) {
	switch {
	case effectiveRuntime == "":
		// Daemon-default runtime: nothing to verify.
	case !dockerOK:
		r.fail("runtime "+effectiveRuntime+" registered", "docker daemon unreachable — cannot verify", "")
	case slices.Contains(runtimes, effectiveRuntime):
		r.ok(fmt.Sprintf("runtime %s registered (%s)", effectiveRuntime, strings.Join(runtimes, ", ")))
	default:
		detail := fmt.Sprintf("docker daemon runtimes: %s", strings.Join(runtimes, ", "))
		fix := "install and register the " + effectiveRuntime + " runtime in /etc/docker/daemon.json, then systemctl restart docker (drain first: production containers run on this daemon)"
		if effectiveRuntime == "runsc" {
			detail += " (no runsc)"
			fix = runscFix
		}
		r.fail("runtime "+effectiveRuntime+" registered", detail, fix)
	}
}

// wsl2SandboxMetaRead is the posture's WSL2-detection probe — the same
// two /proc identity files the #803 setup preflight reads. It is a
// package var so the tests inject the host's identity without /proc.
var wsl2SandboxMetaRead = readWSL2Meta

// sandboxWSL2Unproven is the loud line the posture prints while the
// gVisor verdict under the WSL2 kernel is unproven: the posture it
// states is docker sandbox, and gvisor appears only inside the proof
// instruction, never as a state.
const sandboxWSL2Unproven = "sandbox posture on WSL2: docker sandbox (QUEUE_SANDBOX=gvisor is unproven " +
	"on this WSL2 kernel — state gvisor only after the proof lands: " +
	"docker run --runtime=runsc --rm hello-world; prove it with sandbox check --live; docs/queue-docker.md#wsl2)"

// sandboxPostureWSL2 is the #805 posture rule applied on a WSL2 host:
// docker sandbox is the supported route (a plain Linux dockerd inside
// the WSL2 VM takes a custom OCI runtime; Docker Desktop's managed
// engine cannot, docs/windows-hyperv.md), gvisor is stated only after
// its proof landed — docker run --runtime=runsc --rm hello-world, the
// #805 manual command, run for the operator under the --live check —
// and an unset knob is a loud host-mode warning. A native host prints
// none of this and gains no report rows. Nothing here gates the drain
// pass (warns count as ran-but-not-failed checks) except the proof
// itself: a registered runsc that cannot run a container is a broken
// sandbox, not a quieter posture.
func sandboxPostureWSL2(k sandboxKnobs, effectiveRuntime string, knobErr error, dockerOK, live bool, r *sandboxReport) {
	if knobErr != nil {
		return // the invalid-knob row above already names the fix
	}
	osrel, version := wsl2SandboxMetaRead()
	if !isWSL2Meta(osrel, version) {
		return // native host: the Linux path reports the posture as before
	}
	switch {
	case k.sandbox == "":
		r.warn("sandbox posture on WSL2: host mode — no container isolation " +
			"(sessions run straight on the WSL2 VM; set QUEUE_SANDBOX=docker — docs/queue-docker.md#wsl2)")
	case !dockerOK:
		return // the daemon FAIL above is the posture blocker
	case k.sandbox == "docker":
		r.ok("sandbox posture on WSL2: docker sandbox (supported route: docker-ce inside the distro — " +
			"Docker Desktop's engine cannot host a custom OCI runtime; docs/queue-docker.md#wsl2)")
	case !live || r.fails > 0:
		// Unproven: a non-live pass cannot run the proof, and an earlier
		// failure (typically runsc unregistered) makes the proof pointless —
		// the unproven line keeps the posture stated while those fail rows
		// carry their own fixes.
		r.warn(sandboxWSL2Unproven)
	default:
		// The #805 proof, run for the operator: the exact manual command,
		// judged only on the container running and exiting — the fence
		// probe below is the separate egress question.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, stderr, err := dockerRun(ctx, "run", "--runtime="+effectiveRuntime, "--rm", "hello-world")
		if err != nil {
			r.fail("sandbox posture on WSL2: gvisor proof", stderr,
				"prove it by hand: docker run --runtime=runsc --rm hello-world (install steps: docs/windows-hyperv.md, section 6, or docker/gvisor.sh)\n"+
					"until the proof passes, run sessions under docker: QUEUE_SANDBOX=docker (docs/queue-docker.md#wsl2)")
			return
		}
		r.ok(fmt.Sprintf("sandbox posture on WSL2: gvisor (proven — the %s container hello-world ran and exited on this WSL2 kernel)", effectiveRuntime))
	}
}

// sandboxLiveProbe is the --live fence probe: it builds the same
// per-session fence docker/session-run.sh builds — an --internal network
// whose gateway is the single egress point with a python3 CONNECT
// allow-list proxy bound to it — runs a trivial container through it and
// asserts the fence semantics: example.com must be blocked at the fence,
// api.github.com must tunnel through the proxy, and the
// host.docker.internal model gateway must stay reachable directly
// (NO_PROXY keeps it off the proxy). A real pull/run can far outrun the
// checks' 30s budget, so the probe carries its own fresh 2m context —
// a child deadline can never extend its parent's.
func sandboxLiveProbe(e *Env, k sandboxKnobs, effectiveRuntime, scriptPath string, dockerOK bool, r *sandboxReport) {
	name := "fence live probe"
	if !dockerOK {
		r.fail(name, "docker daemon unreachable — cannot probe", "")
		return
	}
	if scriptPath == "" {
		r.fail(name, "no session-run script to derive the egress proxy from", "")
		return
	}
	pin, pinErr := sandboxImagePin(scriptPath)
	if pinErr != nil {
		r.fail(name, "no image pin to probe with: "+pinErr.Error(), "")
		return
	}
	image := "factory-queue-factory:" + pin
	if k.image != "" {
		image = k.image
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	net := fmt.Sprintf("factory-preflight-%d-%d", time.Now().Unix(), os.Getpid())
	if _, stderr, err := dockerRun(ctx, "network", "create", "--internal", net); err != nil {
		r.fail(name, "network create failed: "+stderr, "free docker bridge space or check the daemon")
		return
	}
	// Registered first so cleanup runs it last: the proxy is killed
	// before its network disappears underneath it.
	defer dockerRun(context.Background(), "network", "rm", net)

	portFile, err := os.CreateTemp("", "factory-preflight-port-")
	if err != nil {
		r.fail(name, "temp port file: "+err.Error(), "")
		return
	}
	portPath := portFile.Name()
	portFile.Close()
	defer os.Remove(portPath)

	out, stderr, err := dockerRun(ctx, "network", "inspect", "-f", "{{range .IPAM.Config}}{{.Gateway}}{{end}}", net)
	gw := strings.TrimSpace(out)
	if err != nil || gw == "" {
		r.fail(name, "fence network has no gateway (inspect: "+stderr+")", "")
		return
	}

	var perr bytes.Buffer
	proxy := exec.Command("python3", filepath.Join(e.RepoDir, "docker", "egress-proxy.py"),
		"--bind", gw, "--port-file", portPath, "--allow", "api.github.com")
	proxy.Stderr = &perr
	proxy.Stdout = io.Discard
	if err := proxy.Start(); err != nil {
		r.fail(name, "start egress proxy: "+err.Error(), "the fence needs python3 and docker/egress-proxy.py beside the session-run script")
		return
	}
	proxyDone := make(chan error, 1)
	go func() { proxyDone <- proxy.Wait() }()
	defer func() {
		_ = proxy.Process.Kill()
		select {
		case <-proxyDone:
		case <-time.After(2 * time.Second):
		}
	}()

	port := ""
	for i := 0; i < 100; i++ {
		if data, readErr := os.ReadFile(portPath); readErr == nil && strings.TrimSpace(string(data)) != "" {
			port = strings.TrimSpace(string(data))
			break
		}
		select {
		case <-proxyDone:
			r.fail(name, "egress proxy exited before listening: "+strings.TrimSpace(perr.String()),
				"run docker/egress-proxy.py --bind <gw> --port-file <pf> --allow api.github.com by hand for the error")
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	if port == "" {
		r.fail(name, "egress proxy never published a port",
			"run docker/egress-proxy.py --bind <gw> --port-file <pf> --allow api.github.com by hand for the error")
		return
	}

	// Mirror session-run.sh's fence env exactly: HTTPS_PROXY points at
	// the host-gateway alias, NO_PROXY keeps the model gateway off the
	// tunnel — direct traffic to host.docker.internal must survive the
	// fence since the sessions depend on it.
	probe := "c1=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 https://example.com 2>/dev/null); " +
		"echo \"example=$c1\"; " +
		"c2=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 10 https://api.github.com 2>/dev/null); " +
		"echo \"github=$c2\"; " +
		"c3=$(curl -sS -o /dev/null -w '%{http_code}' --max-time 6 http://host.docker.internal:11434/ 2>/dev/null); " +
		"echo \"ollama=$c3 rc=$?\""
	args := []string{
		"run", "--rm", "--network", net,
		"--add-host", "host.docker.internal:" + gw,
		"-e", "HTTPS_PROXY=http://host.docker.internal:" + port,
		"-e", "https_proxy=http://host.docker.internal:" + port,
		"-e", "NO_PROXY=host.docker.internal,localhost,127.0.0.1",
		"-e", "no_proxy=host.docker.internal,localhost,127.0.0.1",
	}
	if effectiveRuntime != "" {
		args = append(args, "--runtime", effectiveRuntime)
	}
	args = append(args, image, "sh", "-c", probe)
	out, stderr, err = dockerRun(ctx, args...)
	if err != nil {
		r.fail(name, "probe container failed: "+stderr, "docker run the session image with the same fence env by hand to debug")
		return
	}

	c1, c2, c3, rc3 := "", "", "", ""
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "example":
			c1 = value
		case "github":
			c2 = value
		case "ollama":
			c3, rc3, _ = strings.Cut(value, " rc=")
		}
	}

	// 2xx/3xx anywhere means the fence leaked; 403 or 000 (curl rc 56 on
	// a proxy DENIED, drop at the network) both mean blocked.
	httpPass := func(code string) bool {
		return strings.HasPrefix(code, "2") || strings.HasPrefix(code, "3")
	}
	var problems []string
	if httpPass(c1) {
		problems = append(problems, "example.com answered "+c1+" through the fence — egress is NOT default-deny")
	}
	if !httpPass(c2) {
		problems = append(problems,
			fmt.Sprintf("api.github.com did not answer through the proxy (curl %s) — the tunnel host is not allowed or the proxy env is missing", orDash(c2)))
	}
	// Direct model-gateway route: rc 0 means any HTTP answer, rc 7 means
	// connection refused (route open, Ollama just not running here).
	// Anything else — above all rc 28, a timeout — means the fence is
	// eating the host.docker.internal traffic the sessions need.
	if rc3 != "0" && rc3 != "7" {
		problems = append(problems,
			fmt.Sprintf("model gateway host.docker.internal:11434 not reachable directly (curl rc %s, code %s) — the fence must leave the host gateway open (NO_PROXY)", orDash(rc3), orDash(c3)))
	}
	if len(problems) > 0 {
		r.fail(name, strings.Join(problems, "; "), "compare the fence setup against docker/session-run.sh (fence network, gateway alias, HTTPS_PROXY/NO_PROXY env)")
		return
	}
	detail := fmt.Sprintf("example.com blocked (%s), api.github.com tunneled (%s), model gateway direct (code %s, rc %s)", orDash(c1), orDash(c2), orDash(c3), orDash(rc3))
	if rc3 == "7" {
		detail += " — route open, Ollama not answering on this host"
	}
	r.ok(fmt.Sprintf("%s — %s", name, detail))
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// The defs below are #1184 carve-backs: the setup pass moved to
// internal/queue/setup (the gvisor stage among it) still needs them, but
// the staying sandbox check resolves pins, prints the recipe URL and
// reads WSL2 metadata itself (wsl2SandboxMetaRead's seam), so the defs
// stay here; the exported forms are the setup package's access surface.

// RunscReleaseURLTemplate is the gvisor release download location; %s is
// the RUNSC_VERSION pin. A var so the sha512/download tests point it at
// an httptest server — production keeps the release host. gvisor.sh
// builds the same URL (its GVISOR_URL).
var RunscReleaseURLTemplate = "https://storage.googleapis.com/gvisor/releases/release/%s/x86_64/gvisor.tar.bz2"

// runscReleaseURL is the tarball URL for a pin.
func runscReleaseURL(pin string) string {
	return fmt.Sprintf(RunscReleaseURLTemplate, pin)
}

// RunscReleaseURL exposes runscReleaseURL to the setup package.
func RunscReleaseURL(pin string) string { return runscReleaseURL(pin) }

// VersionsEnvRunscVersionRe / VersionsEnvRunscSha512Re match the
// ${RUNSC_VERSION:-...} / ${RUNSC_SHA512:-...} default assignments
// versions.env carries; a pre-set RUNSC_* env var wins over them — the
// same keep-pre-set rule the sourced file itself follows.
var (
	VersionsEnvRunscVersionRe = regexp.MustCompile(`\$\{RUNSC_VERSION:-([^}"]+)\}`)
	VersionsEnvRunscSha512Re  = regexp.MustCompile(`\$\{RUNSC_SHA512:-([^}"]+)\}`)
)

// RunscPins is the resolved gvisor install pair: the release version to
// fetch and the sha512 to verify its tarball against.
type RunscPins struct {
	Version string
	Sha512  string
}

// sandboxRunscPins resolves the RUNSC_VERSION / RUNSC_SHA512 pair the
// stage installs with: a pre-set env var wins, else the assignments
// versions.env beside the session-run script's checkout make — the same
// file the image pin comes from and gvisor.sh sources.
func sandboxRunscPins(e *Env, k sandboxKnobs) (RunscPins, error) {
	var pins RunscPins
	script, err := sandboxDockerScript(e, k.sandbox, k.script)
	if err != nil {
		return pins, err
	}
	versionsPath := filepath.Join(filepath.Dir(script), "..", "versions.env")
	data, err := os.ReadFile(versionsPath)
	if err != nil {
		return pins, fmt.Errorf("read %s: %w", versionsPath, err)
	}
	pins.Version = strings.TrimSpace(os.Getenv("RUNSC_VERSION"))
	if pins.Version == "" {
		m := VersionsEnvRunscVersionRe.FindSubmatch(data)
		if m == nil {
			return pins, fmt.Errorf("no ${RUNSC_VERSION:-x} default in %s", versionsPath)
		}
		pins.Version = strings.TrimSpace(string(m[1]))
	}
	pins.Sha512 = strings.TrimSpace(os.Getenv("RUNSC_SHA512"))
	if pins.Sha512 == "" {
		m := VersionsEnvRunscSha512Re.FindSubmatch(data)
		if m == nil {
			return pins, fmt.Errorf("no ${RUNSC_SHA512:-x} default in %s", versionsPath)
		}
		pins.Sha512 = strings.TrimSpace(string(m[1]))
	}
	return pins, nil
}

// SandboxRunscPins exposes sandboxRunscPins to the setup package.
func SandboxRunscPins(e *Env, k sandboxKnobs) (RunscPins, error) {
	return sandboxRunscPins(e, k)
}

// wslOsreleasePath / wslVersionPath name the two /proc files a WSL
// kernel names itself in — the #803 setup preflight and the staying
// posture check both read them.
const (
	wslOsreleasePath = "/proc/sys/kernel/osrelease"
	wslVersionPath   = "/proc/version"
)

// readWSL2Meta reads the two /proc files a WSL kernel names itself in,
// best-effort: unreadable or missing reads stay empty and leave the
// not-WSL2 verdict to whatever metadata did land.
func readWSL2Meta() (osrel, version string) {
	if data, err := os.ReadFile(wslOsreleasePath); err == nil {
		osrel = strings.TrimSpace(string(data))
	}
	if data, err := os.ReadFile(wslVersionPath); err == nil {
		version = strings.TrimSpace(string(data))
	}
	return osrel, version
}

// ReadWSL2Meta exposes readWSL2Meta to the setup package's preflight.
func ReadWSL2Meta() (string, string) { return readWSL2Meta() }

// isWSL2Meta reports whether kernel metadata names a WSL host — the
// release strings carry "microsoft" or "WSL" on WSL1 and WSL2 alike,
// case-insensitively, and neither marker occurs on a native kernel.
func isWSL2Meta(meta ...string) bool {
	low := strings.ToLower(strings.Join(meta, "\n"))
	return strings.Contains(low, "microsoft") || strings.Contains(low, "wsl")
}

// IsWSL2Meta exposes isWSL2Meta to the setup package.
func IsWSL2Meta(meta ...string) bool { return isWSL2Meta(meta...) }
