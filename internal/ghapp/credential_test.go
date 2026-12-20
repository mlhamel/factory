// Credential-mode tests: both protocol dialects (the field form
// `host=`/`path=` and the legacy `url=` line), the host gates, the
// path→repo derivation (query/#/.git stripping and the leading-slash
// quirk kept for script parity), the exact credential output, the
// silent store/erase no-ops, help/unknown actions and the gate firing
// before every credential action.
package ghapp

import (
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// credStdin wires a credential session with the given protocol payload
// on stdin.
func credStdin(t *testing.T, s *stubAPI, stdin string, args ...string) (string, string, int) {
	t.Helper()
	opts := appOpts(t, s, nil)
	opts.Stdin = strings.NewReader(stdin)
	if len(args) == 0 {
		args = []string{"credential", "get"}
	}
	return Run(args, opts)
}

func TestCredentialGetFieldForm(t *testing.T) {
	// The dialect git >= 2.46 sends on its first 401: no url=.
	s := newStubAPI(t, `[{"id":73,"account":{"login":"octo"}}]`)
	out, errMsg, code := credStdin(t, s, "protocol=https\nhost=github.com\npath=octo/hello.git\n")
	if code != 0 || errMsg != "" {
		t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
	}
	if want := "username=x-access-token\npassword=tok-1\n"; out != want {
		t.Fatalf("credential output:\nwant: %q\ngot:  %q", want, out)
	}
	if n := s.count("GET /repos/octo/hello"); n != 1 {
		t.Fatalf("repo verify calls: want 1, got %d (calls %v)", n, s.calls)
	}
	if s.lastIss != "1234" {
		t.Fatalf("mint JWT iss: want 1234, got %q", s.lastIss)
	}
}

func TestCredentialGetLegacyURL(t *testing.T) {
	for _, tc := range []struct {
		name   string
		url    string
		verify string // /repos path the mint should verify; "" = installation-wide
	}{
		{name: "scheme", url: "url=https://github.com/octo/hello.git", verify: "GET /repos/octo/hello"},
		{name: "no scheme", url: "url=github.com/octo/hello", verify: "GET /repos/octo/hello"},
		{name: "deep path", url: "url=https://github.com/octo/hello/extra/deep", verify: "GET /repos/octo/hello"},
		{name: "host only", url: "url=https://github.com/", verify: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newStubAPI(t, `[{"id":73,"account":{"login":"octo"}}]`)
			out, errMsg, code := credStdin(t, s, tc.url+"\n")
			if code != 0 || errMsg != "" {
				t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
			}
			if want := "username=x-access-token\npassword=tok-1\n"; out != want {
				t.Fatalf("credential output:\nwant: %q\ngot:  %q", want, out)
			}
			if tc.verify != "" && s.count(tc.verify) != 1 {
				t.Fatalf("repo verify calls: want %q once, got calls %v", tc.verify, s.calls)
			}
			if tc.verify == "" && s.count("GET /repos/") != 0 {
				t.Fatalf("host-only minted repo-scoped: calls %v", s.calls)
			}
		})
	}
}

func TestCredentialLastFieldWins(t *testing.T) {
	t.Run("host beats url", func(t *testing.T) {
		// url fills host only when no host= line exists; the field
		// form always wins once present.
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		out, errMsg, code := credStdin(t, s, "url=https://gitlab.com/octo/hello\nhost=github.com\n")
		if code != 0 || errMsg != "" {
			t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
		}
		if want := "username=x-access-token\npassword=tok-1\n"; out != want {
			t.Fatalf("credential output:\nwant: %q\ngot:  %q", want, out)
		}
		// Neither the gitlab.com url nor any path survived: the mint
		// is installation-wide.
		if s.count("GET /repos/") != 0 || s.count("GET /app/installations") != 1 {
			t.Fatalf("host-over-url mint shape: calls %v", s.calls)
		}
	})
	t.Run("last path and last host", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"c"}}]`)
		out, errMsg, code := credStdin(t, s, "host=gitlab.com\nhost=github.com\npath=zzz/none\npath=c/d\n")
		if code != 0 || errMsg != "" {
			t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
		}
		if s.count("GET /repos/c/d") != 1 {
			t.Fatalf("last-path repo not used: calls %v", s.calls)
		}
		_ = out
	})
}

func TestCredentialHostGate(t *testing.T) {
	nonhost := map[string]string{
		"empty stdin":  "",
		"path only":    "path=octo/hello\n",
		"other host":   "host=gitlab.com\npath=octo/hello\n",
		"case matters": "host=GitHub.com\npath=octo/hello\n",
		// The script has no ssh form: no `://`, so the first `/` cuts
		// mid-host.
		"ssh form": "url=git@github.com:octo/repo.git\n",
	}
	for name, stdin := range nonhost {
		t.Run(name, func(t *testing.T) {
			s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
			out, errMsg, code := credStdin(t, s, stdin)
			if code != 1 {
				t.Fatalf("exit code: want 1, got %d", code)
			}
			if out != "" {
				t.Fatalf("stdout: want empty, got %q", out)
			}
			var want string
			switch name {
			case "empty stdin", "path only":
				want = "ghapp: ERROR: credential get: no host= or url= on stdin\n"
			case "other host":
				want = "ghapp: ERROR: credential get: unsupported host 'gitlab.com' (only github.com)\n"
			case "case matters":
				want = "ghapp: ERROR: credential get: unsupported host 'GitHub.com' (only github.com)\n"
			case "ssh form":
				want = "ghapp: ERROR: credential get: unsupported host 'git@github.com:octo' (only github.com)\n"
			}
			if errMsg != want {
				t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
			}
			if len(s.calls) != 0 || s.mints != 0 {
				t.Fatalf("gated run still hit the API: calls %v mints %d", s.calls, s.mints)
			}
		})
	}
}

func TestCredentialRepoDerivation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stdin  string
		verify string // /repos path expected; "" = installation-wide
		insts  string // stub installations; "" = one "octo" installation —
		// matches the owner of every derived repo here except the
		// "four fields" row, whose owner is "a".
	}{
		{name: "plain", stdin: "host=github.com\npath=octo/hello\n", verify: "GET /repos/octo/hello"},
		{name: "dot git", stdin: "host=github.com\npath=octo/hello.git\n", verify: "GET /repos/octo/hello"},
		{name: "extra fields", stdin: "host=github.com\npath=octo/hello/extra\n", verify: "GET /repos/octo/hello"},
		// The bash `cut -d/ -f1-2` keeps a leading empty field: the
		// repo is "/octo" — same quirk, kept for parity. The owner
		// filter then sees "" and falls through to auto-pick, so any
		// single installation mints.
		{name: "leading slash", stdin: "host=github.com\npath=/octo/web\n", verify: "GET /repos//octo"},
		{name: "query", stdin: "host=github.com\npath=octo/hello?ref=main\n", verify: "GET /repos/octo/hello"},
		{name: "query after dot git", stdin: "host=github.com\npath=octo/hello.git?ref=main\n", verify: "GET /repos/octo/hello"},
		{name: "fragment", stdin: "host=github.com\npath=octo/hello#L1\n", verify: "GET /repos/octo/hello"},
		{name: "no slash", stdin: "host=github.com\npath=octo\n", verify: ""},
		{name: "no path", stdin: "host=github.com\n", verify: ""},
		{name: "four fields", stdin: "host=github.com\npath=a/b/c/d\n", verify: "GET /repos/a/b",
			insts: `[{"id":73,"account":{"login":"a"}}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			insts := tc.insts
			if insts == "" {
				insts = `[{"id":73,"account":{"login":"octo"}}]`
			}
			s := newStubAPI(t, insts)
			out, errMsg, code := credStdin(t, s, tc.stdin)
			if code != 0 || errMsg != "" {
				t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
			}
			if want := "username=x-access-token\npassword=tok-1\n"; out != want {
				t.Fatalf("credential output:\nwant: %q\ngot:  %q", want, out)
			}
			if tc.verify != "" {
				if s.count(tc.verify) != 1 {
					t.Fatalf("repo verify: want %q once, got calls %v", tc.verify, s.calls)
				}
			} else if s.count("GET /repos/") != 0 || s.count("GET /app/installations") != 1 {
				t.Fatalf("installation-wide mint shape: calls %v", s.calls)
			}
		})
	}
}

func TestCredentialRepoUnreachable(t *testing.T) {
	// The repo-scoped mint verifies against /repos/<repo>; a miss maps
	// to the grant hint, same as token mode.
	s := newStubAPI(t, `[{"id":73,"account":{"login":"aaa"}}]`)
	s.repos["/repos/aaa/bbb"] = http.StatusNotFound
	out, errMsg, code := credStdin(t, s, "host=github.com\npath=aaa/bbb\n")
	if code != 1 {
		t.Fatalf("exit code: want 1, got %d", code)
	}
	if out != "" {
		t.Fatalf("stdout: want empty, got %q", out)
	}
	want := "ghapp: ERROR: token cannot reach aaa/bbb (grant repository access to the App, or check OWNER/NAME)\n"
	if errMsg != want {
		t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
	}
}

func TestCredentialStoreEraseNoOps(t *testing.T) {
	for _, action := range []string{"store", "erase"} {
		t.Run(action, func(t *testing.T) {
			s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
			out, errMsg, code := Run([]string{"credential", action}, appOpts(t, s, nil))
			if code != 0 || errMsg != "" || out != "" {
				t.Fatalf("%s: code %d, stderr %q, stdout %q", action, code, errMsg, out)
			}
			if len(s.calls) != 0 || s.mints != 0 {
				t.Fatalf("%s minted or called the API: calls %v mints %d", action, s.calls, s.mints)
			}
		})
	}
}

func TestCredentialWritesNothing(t *testing.T) {
	s := newStubAPI(t, `[{"id":73,"account":{"login":"octo"}}]`)
	opts := appOpts(t, s, nil)
	opts.Stdin = strings.NewReader("host=github.com\npath=octo/hello\n")
	out, errMsg, code := Run([]string{"credential", "get"}, opts)
	if code != 0 || errMsg != "" || out == "" {
		t.Fatalf("credential get: code %d, stderr %q", code, errMsg)
	}
	// The home dir the helper could have scribbled in stays empty.
	entries := []string{}
	err := filepath.WalkDir(opts.Home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path != opts.Home {
			entries = append(entries, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("credential get wrote files: %v", entries)
	}
}

func TestCredentialHelpAndUnknown(t *testing.T) {
	credUsageLine := "usage: factory ghapp credential <get|store|erase> (credential protocol on stdin)\n"
	t.Run("help", func(t *testing.T) {
		s := newStubAPI(t, `[]`)
		out, errMsg, code := Run([]string{"credential", "help"}, appOpts(t, s, nil))
		if code != 0 || errMsg != "" {
			t.Fatalf("help: code %d, stderr %q", code, errMsg)
		}
		if out != credUsageLine {
			t.Fatalf("help usage:\nwant: %q\ngot:  %q", credUsageLine, out)
		}
		if len(s.calls) != 0 {
			t.Fatalf("help hit the API: %v", s.calls)
		}
	})
	t.Run("unknown action", func(t *testing.T) {
		s := newStubAPI(t, `[]`)
		out, errMsg, code := Run([]string{"credential", "init"}, appOpts(t, s, nil))
		if code != 1 || out != "" {
			t.Fatalf("unknown: code %d, stdout %q", code, out)
		}
		want := "ghapp: ERROR: credential: unknown action 'init' (get|store|erase)\n"
		if errMsg != want {
			t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
		}
	})
	t.Run("no action", func(t *testing.T) {
		s := newStubAPI(t, `[]`)
		_, errMsg, code := Run([]string{"credential"}, appOpts(t, s, nil))
		if code != 1 {
			t.Fatalf("exit code: want 1, got %d", code)
		}
		want := "ghapp: ERROR: credential: unknown action '' (get|store|erase)\n"
		if errMsg != want {
			t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
		}
	})
	t.Run("extra args ignored for get", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"octo"}}]`)
		out, errMsg, code := credStdin(t, s, "host=github.com\npath=octo/hello\n", "credential", "get", "--verbose")
		if code != 0 || errMsg != "" || out == "" {
			t.Fatalf("get with extras: code %d, stderr %q, stdout %q", code, errMsg, out)
		}
	})
}

func TestCredentialGateFirst(t *testing.T) {
	// store/erase are no-ops and help prints usage — but only after the
	// config gate passes; a bad config dies exactly like jwt/token do.
	for _, args := range [][]string{
		{"credential", "get"},
		{"credential", "store"},
		{"credential", "erase"},
		{"credential", "help"},
	} {
		t.Run(args[1], func(t *testing.T) {
			s := newStubAPI(t, `[]`)
			opts := Options{
				Environ: envWith(nil), // no app id anywhere, empty home
				Home:    t.TempDir(),
				Stdin:   strings.NewReader("host=github.com\n"),
			}
			out, errMsg, code := Run(args, opts)
			if code != 1 || out != "" {
				t.Fatalf("gated credential: code %d, stdout %q", code, out)
			}
			want := "ghapp: ERROR: GITHUB_APP_ID is not set (and no --app-id given, and neither GITHUB_APP_CONF nor ~/.config/openhands/github-app.conf supplies it)\n"
			if errMsg != want {
				t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
			}
			if len(s.calls) != 0 {
				t.Fatalf("gate did not fire first: %v", s.calls)
			}
		})
	}
}

func TestCredentialDropsUnterminatedTail(t *testing.T) {
	// bash's `while IFS= read -r` loop never runs for a final line
	// without its newline: it never becomes a line at all.
	t.Run("unterminated host line is lost", func(t *testing.T) {
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		_, errMsg, code := credStdin(t, s, "path=octo/hello\nhost=github.com")
		if code != 1 {
			t.Fatalf("exit code: want 1, got %d", code)
		}
		if want := "ghapp: ERROR: credential get: no host= or url= on stdin\n"; errMsg != want {
			t.Fatalf("stderr:\nwant: %q\ngot:  %q", want, errMsg)
		}
		if len(s.calls) != 0 {
			t.Fatalf("no API call expected: %v", s.calls)
		}
	})
	t.Run("unterminated path line is lost", func(t *testing.T) {
		// Without the path no repo is derivable, so the run mints
		// installation-wide and the bare-token /repos verify never
		// fires.
		s := newStubAPI(t, `[{"id":73,"account":{"login":"solo"}}]`)
		out, errMsg, code := credStdin(t, s, "host=github.com\npath=octo/hello")
		if code != 0 || errMsg != "" {
			t.Fatalf("credential run: code %d, stderr %q", code, errMsg)
		}
		if out != "username=x-access-token\npassword=tok-1\n" {
			t.Fatalf("stdout: got %q", out)
		}
		if n := s.count("GET /repos/"); n != 0 {
			t.Fatalf("repos verify calls: want 0, got %d", n)
		}
	})
}
