//go:build !unix

package config

import "os"

// FlockExclusiveNB — targets without Flock (windows) have no advisory
// flock: the acquire path proceeds unlocked. The queue's runtime —
// systemd units, per-slot drainer processes — is a unix setup, so
// fencing stays best-effort there.
func FlockExclusiveNB(f *os.File) error { return nil }
