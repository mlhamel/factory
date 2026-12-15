package main

import (
	"testing"

	"github.com/mlhamel/factory/internal/queue"
)

func TestRunVersionFlagReportsVar(t *testing.T) {
	// Relative to the variable value: the format is fixed, the value
	// is whatever this build carries — unstamped source says `dev`.
	out, errMsg, code := Run([]string{"--version"}, "factory", &queue.Env{})
	want := "factory version " + version + "\n"
	if code != 0 || out != want || errMsg != "" {
		t.Fatalf("--version: want exit 0, stdout %q, empty stderr, got code %d stdout %q stderr %q",
			want, code, out, errMsg)
	}
}

func TestRunVersionFlagFollowsStamp(t *testing.T) {
	// The ldflags -X stamp lands on the var; the printed line follows
	// it — simulate a stamped build by setting the var, then restore.
	defer func(stamped string) { version = stamped }(version)
	version = "v1.2.3"
	out, errMsg, code := Run([]string{"--version"}, "factory", &queue.Env{})
	if code != 0 || out != "factory version v1.2.3\n" || errMsg != "" {
		t.Fatalf("stamped build: want exit 0, stdout \"factory version v1.2.3\\n\", got code %d stdout %q stderr %q",
			code, out, errMsg)
	}
}

func TestVersionDefaultMarksUnstampedBuild(t *testing.T) {
	// Tests are never built with ldflags: the var must be at its
	// default, the unstamped/dev marker.
	if version != "dev" {
		t.Fatalf("unstamped build: want default \"dev\", got %q", version)
	}
}
