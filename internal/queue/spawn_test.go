package queue

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func stubSystemdRun(t *testing.T, dir string) string {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "systemd-run.log")
	stubBin(t, dir, "systemd-run", "if [ -n \"$SYSTEMD_RUN_LOG\" ]; then printf '%s\\n' \"$*\" >> \"$SYSTEMD_RUN_LOG\"; fi")
	t.Setenv("SYSTEMD_RUN_LOG", logPath)
	return logPath
}

func spawnEnv(t *testing.T) *Env {
	t.Helper()
	return &Env{Repo: "mlhamel/factory", RepoDir: t.TempDir(), Slug: "mlhamel--factory",
		UnitDir: unitsDir(t), LogDir: t.TempDir()}
}

func unitsDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "units")
}

func spawnRunLog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) == 0 || lines[len(lines)-1] == "" {
		t.Fatalf("systemd-run stub logged nothing (%s)", path)
	}
	return strings.Fields(lines[len(lines)-1])
}

func spawnUnitArg(t *testing.T, args []string) string {
	t.Helper()
	for _, a := range args {
		if strings.HasPrefix(a, "--unit=") {
			return a
		}
	}
	t.Fatalf("no --unit= in systemd-run args: %v", args)
	return ""
}

func TestSpawnDispatchesPassUnit(t *testing.T) {
	bin := stubPath(t)
	log := stubSystemdRun(t, bin)
	e := spawnEnv(t)
	wantEnvFile := "--property=EnvironmentFile=-" + filepath.Join(e.UnitDir, instanceEnvName(e))
	self, err := selfBinary()
	if err != nil {
		t.Fatal(err)
	}

	out, err := Spawn(e)
	if err != nil {
		t.Fatal(err)
	}

	args := spawnRunLog(t, log)
	unitArg := spawnUnitArg(t, args)
	if !regexp.MustCompile(`^--unit=opencode-queue-pass-mlhamel--factory-\d+\.service$`).MatchString(unitArg) {
		t.Fatalf("transient name is not the per-tick pass unit: %q", unitArg)
	}
	if len(args) != 8 || args[0] != "--user" || args[1] != unitArg || !contains(args, "--same-dir") ||
		!contains(args, "--collect") || !contains(args, wantEnvFile) {
		t.Fatalf("systemd-run args: want [--user --unit=<unit> --same-dir --collect %s <self> queue run], got %v", wantEnvFile, args)
	}
	if args[5] != self || args[6] != "queue" || args[7] != "run" {
		t.Fatalf("systemd-run command: want <%s> queue run tail, got %v", self, args)
	}
	unit := strings.TrimPrefix(unitArg, "--unit=")
	if want := "queue: pass dispatched to " + unit + " — follow it: journalctl --user -u " + unit + " -f\n"; out != want {
		t.Fatalf("output:\nwant: %q\ngot:  %q", want, out)
	}
}

func contains(hay []string, needle string) bool {
	for _, s := range hay {
		if s == needle {
			return true
		}
	}
	return false
}

func TestSpawnUnitNameUniquePerCall(t *testing.T) {
	bin := stubPath(t)
	log := stubSystemdRun(t, bin)
	e := spawnEnv(t)
	if _, err := Spawn(e); err != nil {
		t.Fatal(err)
	}
	first := strings.TrimPrefix(spawnUnitArg(t, spawnRunLog(t, log)), "--unit=")
	second := ""
	for attempt := 0; attempt < 5; attempt++ {
		if _, err := Spawn(e); err != nil {
			t.Fatal(err)
		}
		second = strings.TrimPrefix(spawnUnitArg(t, spawnRunLog(t, log)), "--unit=")
		if second != first {
			break
		}
	}
	if second == first {
		t.Fatalf("two spawns in a row share the unit name %q — simultaneous ticks would collide", first)
	}
}

func TestSpawnSlugFallsBackToRepo(t *testing.T) {
	bin := stubPath(t)
	log := stubSystemdRun(t, bin)
	e := spawnEnv(t)
	e.Slug = ""

	if _, err := Spawn(e); err != nil {
		t.Fatal(err)
	}
	unitArg := spawnUnitArg(t, spawnRunLog(t, log))
	if !strings.HasPrefix(unitArg, "--unit=opencode-queue-pass-mlhamel--factory-") {
		t.Fatalf("spawn without Slug must derive the pass prefix from QUEUE_REPO, got %q", unitArg)
	}
}

func TestSpawnWithoutSystemdRunFails(t *testing.T) {
	stubPath(t)
	if _, err := Spawn(spawnEnv(t)); err == nil {
		t.Fatal("spawn without systemd-run must fail")
	} else if !strings.Contains(err.Error(), "systemd-run not found") {
		t.Fatalf("error must name systemd-run: %v", err)
	}
}

func TestActivePassUnitsParsesListUnits(t *testing.T) {
	bin := stubPath(t)
	stubBin(t, bin, "systemctl", "printf '%s' \"$SYSTEMCTL_STUB_UNITS\"")
	t.Setenv("SYSTEMCTL_STUB_UNITS",
		"opencode-queue-pass-mlhamel--factory-1001.service active running\n"+
			"  opencode-queue-pass-mlhamel--factory-1002.service active waiting\n"+
			"opencode-queue@mlhamel--factory.service active waiting\n"+
			"opencode-queue-pass-other-1003.service active running\n")
	e := spawnEnv(t)

	units, err := activePassUnits(e)
	if err != nil {
		t.Fatal(err)
	}
	if len(units) != 2 || units[0] != "opencode-queue-pass-mlhamel--factory-1001.service" ||
		units[1] != "opencode-queue-pass-mlhamel--factory-1002.service" {
		t.Fatalf("want this repo's two pass units, got %v", units)
	}
}
