package queue

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ts42 = "2026-12-01T10:00:00Z"
const ts43 = "2026-12-01T11:30:00Z"

func TestReviewWatermarkMissing(t *testing.T) {
	if got := reviewWatermark(filepath.Join(t.TempDir(), "review-state.json"), "42"); got != "" {
		t.Errorf("reviewWatermark(missing) = %q, want empty", got)
	}
}

func TestReviewWatermarkFound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-state.json")
	body := "{\n  \"41\": \"" + ts43 + "\",\n  \"42\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reviewWatermark(path, "42"); got != ts42 {
		t.Errorf("reviewWatermark(42) = %q, want %q", got, ts42)
	}
}

func TestReviewWatermarkCorruptOrUntouched(t *testing.T) {
	dir := t.TempDir()
	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("not json at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := reviewWatermark(corrupt, "42"); got != "" {
		t.Errorf("reviewWatermark(corrupt) = %q, want empty", got)
	}
}

func TestReviewAdvanceFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-state.json")
	if err := reviewAdvance(path, "42", ts42); err != nil {
		t.Fatalf("reviewAdvance: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"42\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if string(data) != want {
		t.Errorf("state = %q, want %q", string(data), want)
	}
}

func TestReviewAdvanceInsertsBeforeSentinel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-state.json")
	start := "{\n  \"42\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(path, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reviewAdvance(path, "43", ts43); err != nil {
		t.Fatalf("reviewAdvance: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"42\": \"" + ts42 + "\",\n  \"43\": \"" + ts43 + "\",\n  \"__sentinel__\": null\n}\n"
	if string(data) != want {
		t.Errorf("state = %q, want %q", string(data), want)
	}
}

func TestReviewAdvanceReplacesExisting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-state.json")
	start := "{\n  \"42\": \"" + ts42 + "\",\n  \"43\": \"" + ts43 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(path, []byte(start), 0o600); err != nil {
		t.Fatal(err)
	}
	newer := "2026-12-01T12:45:00Z"
	if err := reviewAdvance(path, "42", newer); err != nil {
		t.Fatalf("reviewAdvance: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"42\": \"" + newer + "\",\n  \"43\": \"" + ts43 + "\",\n  \"__sentinel__\": null\n}\n"
	if string(data) != want {
		t.Errorf("state = %q, want %q", string(data), want)
	}
}

func TestReviewAdvanceCorruptHealsFresh(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review-state.json")
	if err := os.WriteFile(path, []byte("garbage content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := reviewAdvance(path, "42", ts42); err != nil {
		t.Fatalf("reviewAdvance: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"42\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if string(data) != want {
		t.Errorf("state = %q, want healed %q", string(data), want)
	}
}

func TestReviewAdvanceNoScratchLeftBehind(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review-state.json")
	if err := reviewAdvance(path, "42", ts42); err != nil {
		t.Fatalf("reviewAdvance: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp.") || strings.Contains(e.Name(), ".tmp.") {
			t.Errorf("scratch file left behind: %s", e.Name())
		}
	}
}

func TestReviewAdvanceCreateError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(blocker, "review-state.json")
	if err := reviewAdvance(path, "42", ts42); err == nil {
		t.Errorf("reviewAdvance under a file path = nil error, want error")
	}
}

func gcTestEnv(t *testing.T) (*Env, string) {
	t.Helper()
	pathDir := stubPath(t)
	stubGh(t, pathDir)
	e := drainEnv(t, pathDir)
	base := filepath.Dir(pathDir)
	e.ConflictsStateFile = filepath.Join(base, "conflicts-state.json")
	return e, base
}

func fullHeadPage() string {
	rows := make([]string, 0, gcHeadsLimit)
	for i := 1; i <= gcHeadsLimit; i++ {
		rows = append(rows, fmt.Sprintf(`{"number":%d,"headRefOid":"sha%d"}`, i, i))
	}
	return "[" + strings.Join(rows, ",") + "]"
}

func TestGCConflictsClaims(t *testing.T) {
	live := `[{"number":42,"headRefOid":"aaaa"},{"number":43,"headRefOid":"ffff"}]`
	seed := "{\n" +
		"  \"42#:aaaa\": \"aaaa\",\n" +
		"  \"42#:bbbb\": \"bbbb@1\",\n" +
		"  \"43#:ffff\": \"ffff@1\",\n" +
		"  \"43#:eeee\": \"eeee@2!\",\n" +
		"  \"43#:0000\": \"unknown:3\",\n" +
		"  \"7#:dddd\": \"dddd\",\n" +
		"  \"x#:yyy\": \"keep-me\",\n" +
		"  \"junk\": \"v\",\n" +
		"  \"__sentinel__\": null\n}\n"
	dropped := 4
	tests := []struct {
		name   string
		seed   string
		heads  string
		rc     string
		report string
		check  func(t *testing.T, e *Env, base string)
	}{
		{
			name: "drops dead claims, keeps live heads, canonical rewrite",
			seed: seed, heads: live,
			report: fmt.Sprintf("queue: conflicts gc: dropped %d stale claim key(s) — PRs merged or heads moved on\n", dropped),
			check: func(t *testing.T, e *Env, base string) {
				want := "{\n" +
					"  \"42#:aaaa\": \"aaaa\",\n" +
					"  \"43#:ffff\": \"ffff@1\",\n" +
					"  \"junk\": \"v\",\n" +
					"  \"x#:yyy\": \"keep-me\",\n" +
					"  \"__sentinel__\": null\n}\n"
				got, err := os.ReadFile(e.ConflictsStateFile)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != want {
					t.Errorf("ledger after gc =\n%s\nwant\n%s", got, want)
				}
			},
		},
		{
			name:  "nothing dead — no report, file byte-identical",
			seed:  "{\n  \"42#:aaaa\": \"aaaa\",\n  \"__sentinel__\": null\n}\n",
			heads: live,
			check: func(t *testing.T, e *Env, base string) {
				got, err := os.ReadFile(e.ConflictsStateFile)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != "{\n  \"42#:aaaa\": \"aaaa\",\n  \"__sentinel__\": null\n}\n" {
					t.Errorf("untouched ledger mutated:\n%s", got)
				}
			},
		},
		{
			name: "gh error — fail-open, ledger untouched",
			seed: seed, heads: live, rc: "3",
			check: func(t *testing.T, e *Env, base string) {
				got, err := os.ReadFile(e.ConflictsStateFile)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != seed {
					t.Errorf("fail-open ledger mutated:\n%s", got)
				}
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); serr != nil {
					t.Errorf("the gh call was not attempted: %v", serr)
				}
			},
		},
		{
			name:  "no <pr># keys — gh skipped, sentinel only",
			seed:  "{\n  \"__sentinel__\": null\n}\n",
			heads: live,
			check: func(t *testing.T, e *Env, base string) {
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); !os.IsNotExist(serr) {
					t.Errorf("gh was called without any <pr># key to reconcile: %v", serr)
				}
			},
		},
		{
			name:  "missing ledger — no-op",
			heads: live,
			check: func(t *testing.T, e *Env, base string) {
				if _, serr := os.Stat(e.ConflictsStateFile); !os.IsNotExist(serr) {
					t.Errorf("missing ledger was created: %v", serr)
				}
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); !os.IsNotExist(serr) {
					t.Errorf("gh was called on a missing ledger: %v", serr)
				}
			},
		},
		{
			name: "unparseable ledger — no-op",
			seed: "{bad", heads: live,
			check: func(t *testing.T, e *Env, base string) {
				got, err := os.ReadFile(e.ConflictsStateFile)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != "{bad" {
					t.Errorf("unparseable ledger mutated:\n%s", got)
				}
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); !os.IsNotExist(serr) {
					t.Errorf("gh was called on an unparseable ledger: %v", serr)
				}
			},
		},
		{
			name:  "page at the limit may be truncated — fail-open",
			seed:  "{\n  \"7#:dddd\": \"dddd\",\n  \"__sentinel__\": null\n}\n",
			heads: fullHeadPage(),
			check: func(t *testing.T, e *Env, base string) {
				got, err := os.ReadFile(e.ConflictsStateFile)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != "{\n  \"7#:dddd\": \"dddd\",\n  \"__sentinel__\": null\n}\n" {
					t.Errorf("guarded ledger mutated:\n%s", got)
				}
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); serr != nil {
					t.Errorf("the gh call was not attempted: %v", serr)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, base := gcTestEnv(t)
			t.Setenv("GH_STUB_QUEUE_PR_HEADS", tt.heads)
			t.Setenv("GH_STUB_QUEUE_PR_HEADS_LOG", filepath.Join(base, "heads.log"))
			if tt.rc != "" {
				t.Setenv("GH_STUB_QUEUE_PR_HEADS_RC", tt.rc)
			}
			if tt.seed != "" {
				if err := os.WriteFile(e.ConflictsStateFile, []byte(tt.seed), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := gcConflictsClaims(e, e.Repo); got != tt.report {
				t.Errorf("gcConflictsClaims report = %q, want %q", got, tt.report)
			}
			tt.check(t, e, base)
		})
	}
}

// TestGCCIFixClaims pins the CI ledger wiring of the shared gcClaims:
// the CI state file is the one rewritten and the report carries the
// CI-fix gc noun — same retirement rules as the conflicts ledger.
func TestGCCIFixClaims(t *testing.T) {
	live := `[{"number":42,"headRefOid":"aaaa"},{"number":43,"headRefOid":"ffff"}]`
	seed := "{\n" +
		"  \"42#:aaaa\": \"aaaa@1\",\n" +
		"  \"42#:bbbb\": \"bbbb@2!\",\n" +
		"  \"43#:ffff\": \"ffff\",\n" +
		"  \"7#:dddd\": \"dddd\",\n" +
		"  \"__sentinel__\": null\n}\n"
	tests := []struct {
		name   string
		seed   string
		heads  string
		report string
		check  func(t *testing.T, e *Env, base string)
	}{
		{
			name: "drops dead claims, keeps live heads, canonical rewrite",
			seed: seed, heads: live,
			report: "queue: CI-fix gc: dropped 2 stale claim key(s) — PRs merged or heads moved on\n",
			check: func(t *testing.T, e *Env, base string) {
				got, err := os.ReadFile(e.CIStateFile)
				if err != nil {
					t.Fatal(err)
				}
				want := "{\n" +
					"  \"42#:aaaa\": \"aaaa@1\",\n" +
					"  \"43#:ffff\": \"ffff\",\n" +
					"  \"__sentinel__\": null\n}\n"
				if string(got) != want {
					t.Errorf("ledger rewrite:\nwant:\n%s\ngot:\n%s", want, got)
				}
			},
		},
		{
			name:  "missing ledger — no-op",
			heads: live,
			check: func(t *testing.T, e *Env, base string) {
				if _, serr := os.Stat(e.CIStateFile); !os.IsNotExist(serr) {
					t.Errorf("missing ledger was created: %v", serr)
				}
				if _, serr := os.Stat(filepath.Join(base, "heads.log")); !os.IsNotExist(serr) {
					t.Errorf("gh was called on a missing ledger: %v", serr)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, base := gcTestEnv(t)
			e.CIStateFile = filepath.Join(base, "ci-state.json")
			t.Setenv("GH_STUB_QUEUE_PR_HEADS", tt.heads)
			t.Setenv("GH_STUB_QUEUE_PR_HEADS_LOG", filepath.Join(base, "heads.log"))
			if tt.seed != "" {
				if err := os.WriteFile(e.CIStateFile, []byte(tt.seed), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if got := gcCIFixClaims(e, e.Repo); got != tt.report {
				t.Errorf("gcCIFixClaims report = %q, want %q", got, tt.report)
			}
			tt.check(t, e, base)
		})
	}
}

func reviewQueryEnv(t *testing.T) (*Env, string) {
	t.Helper()
	pathDir := stubPath(t)
	stubGh(t, pathDir)
	data := stubGhData(t)
	e := drainEnv(t, pathDir)
	e.BotUser = "mlhamel-openhands-agent[bot]"
	t.Setenv("GH_STUB_PR_BOT_USER", "app/mlhamel-openhands-agent")
	e.ReviewStateFile = filepath.Join(filepath.Dir(pathDir), "review-state.json")
	return e, data
}

func TestPRReviewInputsMergesThreeSources(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "reviews-99",
		`[{"submitted_at":"2026-12-01T12:30:00Z","id":445,"user":{"login":"carol"},"body":"Please also update the docs."}]`)
	writeStubData(t, data, "prcomments-99",
		`[{"created_at":"2026-12-01T10:00:00Z","id":111,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Rename the variable"},{"created_at":"2026-12-01T12:00:00Z","id":444,"user":{"login":"bob"},"path":"src/b.sh","line":5,"body":"First line\nSecond \"quoted\""}]`)
	writeStubData(t, data, "issuecomments-99",
		`[{"created_at":"2026-12-01T10:05:00Z","id":222,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]`)
	got := prReviewInputs(e, "mlhamel/factory", "99")
	want := "2026-12-01T12:30:00Z\treview\t445\tcarol\t\t\tPlease also update the docs.\n" +
		"2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t12\tRename the variable\n" +
		"2026-12-01T12:00:00Z\treview-comment\t444\tbob\tsrc/b.sh\t5\tFirst line\\nSecond \"quoted\"\n" +
		"2026-12-01T10:05:00Z\tconversation\t222\tmlhamel-openhands-agent[bot]\t\t\tThanks for the review!\n"
	if got != want {
		t.Errorf("prReviewInputs(99):\n got %q\nwant %q", got, want)
	}
}

func TestPRReviewInputsEmpty(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "reviews-42", "")
	writeStubData(t, data, "prcomments-42", "")
	writeStubData(t, data, "issuecomments-42", "")
	if got := prReviewInputs(e, "mlhamel/factory", "42"); got != "" {
		t.Errorf("prReviewInputs(empty) = %q, want empty", got)
	}
}

// The jq filters the REST path ran per pull request before #502
// replaced them with one graphql round-trip; kept as the byte-equality
// reference for prReviewInputsErr.
const (
	formerJqReviewRows        = `.[] | [(.submitted_at // ""), "review", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv`
	formerJqReviewCommentRows = `.[] | [(.created_at // ""), "review-comment", (.id|tostring), (.user.login // ""), (.path // ""), ((.line // .original_line // 0)|tostring), (.body // "")] | @tsv`
	formerJqConversationRows  = `.[] | [(.created_at // ""), "conversation", (.id|tostring), (.user.login // ""), "", "", (.body // "")] | @tsv`
)

func TestPRReviewInputsErrMatchesFormerRESTJq(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "reviews-99",
		`[{"submitted_at":"2026-12-01T12:30:00Z","id":445,"user":{"login":"carol"},"body":"Please also update the docs."}]`)
	writeStubData(t, data, "prcomments-99",
		`[{"created_at":"2026-12-01T10:00:00Z","id":111,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Rename the variable"},{"created_at":"2026-12-01T12:00:00Z","id":444,"user":{"login":"bob"},"path":"src/b.sh","line":5,"body":"First line\nSecond \"quoted\""}]`)
	writeStubData(t, data, "issuecomments-99",
		`[{"created_at":"2026-12-01T10:05:00Z","id":222,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]`)
	want := ""
	for _, c := range []struct{ path, jq string }{
		{"repos/mlhamel/factory/pulls/99/reviews", formerJqReviewRows},
		{"repos/mlhamel/factory/pulls/99/comments", formerJqReviewCommentRows},
		{"repos/mlhamel/factory/issues/99/comments", formerJqConversationRows},
	} {
		out, err := GhApp(e, "api", c.path, "--jq", c.jq)
		if err != nil {
			t.Fatalf("%s: %v", c.path, err)
		}
		if out != "" {
			want += out + "\n"
		}
	}
	got, err := prReviewInputsErr(e, "mlhamel/factory", "99")
	if err != nil {
		t.Fatalf("prReviewInputsErr: %v", err)
	}
	if got != want {
		t.Errorf("graphql output differs from the former REST jq stream\n got %q\nwant %q", got, want)
	}
}

func TestPRReviewInputsRawGqlFixture(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "reviewgql-99",
		`{"data":{"repository":{"pullRequest":{`+
			`"reviews":{"nodes":[{"databaseId":445,"submittedAt":"2026-12-01T12:30:00Z","body":"Docs please","author":null}]},`+
			`"reviewThreads":{"nodes": [{"comments":{"nodes":[{"databaseId":111,"createdAt":"2026-12-01T10:00:00Z","body":"Rename","path":"src/a.sh","line":null,"originalLine":7,"author":{"login":"alice"}}]}},`+
			`{"comments":{"nodes":[{"databaseId":112,"createdAt":"2026-12-01T10:01:00Z","body":"Nowhere","path":"src/b.sh","line":null,"originalLine":null,"author":{"login":"bob"}}]}}]},`+
			`"comments":{"nodes":[{"databaseId":222,"createdAt":"2026-12-01T10:05:00Z","body":"Thanks for the review!","author":{"login":"mlhamel-openhands-agent[bot]"}}]}}}}}`)
	got, err := prReviewInputsErr(e, "mlhamel/factory", "99")
	if err != nil {
		t.Fatalf("prReviewInputsErr: %v", err)
	}
	want := "2026-12-01T12:30:00Z\treview\t445\t\t\t\tDocs please\n" +
		"2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t7\tRename\n" +
		"2026-12-01T10:01:00Z\treview-comment\t112\tbob\tsrc/b.sh\t0\tNowhere\n" +
		"2026-12-01T10:05:00Z\tconversation\t222\tmlhamel-openhands-agent[bot]\t\t\tThanks for the review!\n"
	if got != want {
		t.Errorf("prReviewInputsErr(reviewgql-99):\n got %q\nwant %q", got, want)
	}
}

func TestPRReviewInputsErrGraphQLFailure(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "reviewgql-99", `{"errors":[{"message":"Bad credentials"}]}`)
	if _, err := prReviewInputsErr(e, "mlhamel/factory", "99"); err == nil {
		t.Errorf("prReviewInputsErr(graphql errors) = nil error, want error")
	}
}

func TestPRReviewQueryBalanced(t *testing.T) {
	q := prReviewInputsQuery("mlhamel/factory", "7")
	if c := strings.Count(q, "{") - strings.Count(q, "}"); c != 0 {
		t.Fatalf("unbalanced braces (%+d): %s", c, q)
	}
	if c := strings.Count(q, "(") - strings.Count(q, ")"); c != 0 {
		t.Fatalf("unbalanced parens (%+d): %s", c, q)
	}
}

func TestPRReviewQueryNodeBudget(t *testing.T) {
	nodes := prReviewReviews + prReviewThreads*prReviewThreadCmts + prReviewConversation
	if nodes > 500_000 {
		t.Fatalf("graphql traversal requests up to %d nodes, over GitHub's 500000 cap", nodes)
	}
}

func TestReviewFilterHuman(t *testing.T) {
	in := "2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t12\tRename the variable\n" +
		"2026-12-01T10:05:00Z\tconversation\t222\tmlhamel-openhands-agent[bot]\t\t0\tThanks for the review!\n" +
		"\treview\t555\tsomeone\t\t0\tUntimestamped\n" +
		"2026-12-01T10:06:00Z\treview\t555\tmlhamel-openhands-agent[bot]\t\t0\tChanges look good to me.\n"
	want := "2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t12\tRename the variable\n"
	if got := reviewFilterHuman(in, "mlhamel-openhands-agent[bot]"); got != want {
		t.Errorf("reviewFilterHuman:\n got %q\nwant %q", got, want)
	}
}

func TestReviewFilterHumanAuthorFamily(t *testing.T) {
	in := "2026-12-01T10:00:00Z\tconversation\t222\tapp/github-actions\t\t0\tDependabot bump\n" +
		"2026-12-01T10:05:00Z\tconversation\t223\tapp/mlhamel-factory-agent\t\t0\tAnnounce\n" +
		"2026-12-01T10:06:00Z\treview\t224\talice\t\t0\tHuman eyes\n" +
		"2026-12-01T10:07:00Z\tconversation\t225\tmlhamel-factory-agent\t\t0\tBare login\n"
	want := "2026-12-01T10:00:00Z\tconversation\t222\tapp/github-actions\t\t0\tDependabot bump\n" +
		"2026-12-01T10:06:00Z\treview\t224\talice\t\t0\tHuman eyes\n"
	if got := reviewFilterHuman(in, "mlhamel-factory-agent[bot]"); got != want {
		t.Errorf("reviewFilterHuman:\n got %q\nwant %q", got, want)
	}
}

func TestOpenQueuePrsAuthorFamily(t *testing.T) {
	e, _ := reviewQueryEnv(t)
	t.Setenv("GH_STUB_QUEUE_PR_AUTHORS",
		"7\tapp/mlhamel-factory-agent\n"+
			"8\tapp/github-actions\n"+
			"9\tmlhamel-factory-agent[bot]\n"+
			"10\tsomeone\n")
	e.BotUser = "mlhamel-factory-agent[bot]"
	got, err := openQueuePrs(e, "mlhamel/factory")
	if err != nil {
		t.Fatalf("openQueuePrs: %v", err)
	}
	if want := "7\n9"; got != want {
		t.Errorf("openQueuePrs:\n got %q\nwant %q", got, want)
	}
	t.Setenv("GH_STUB_QUEUE_PR_AUTHORS", "8\tapp/github-actions\n10\tsomeone\n")
	if got, err := openQueuePrs(e, "mlhamel/factory"); got != "" || err != nil {
		t.Errorf("openQueuePrs(foreign authors) = (%q, %v), want empty", got, err)
	}
}

func TestReviewFilterHumanNoFields(t *testing.T) {
	in := "2026-12-01T10:00:00Z\treview-comment\t111\talice\tsrc/a.sh\t12\tOnly four… no wait, seven"
	if got := reviewFilterHuman(in, "bot"); !strings.Contains(got, "\t12\tOnly four") {
		t.Errorf("reviewFilterHuman(6 fields) = %q, want the row padded through field 7", got)
	}
}

func TestReviewPendingRows(t *testing.T) {
	in := ts42 + "\treview-comment\t111\talice\t\t12\tA\n" +
		ts43 + "\treview\t445\tcarol\t\t0\tB\n"
	if got := reviewPendingRows(in, ""); got != in {
		t.Errorf("reviewPendingRows(empty wm) = %q, want all rows", got)
	}
	want := ts43 + "\treview\t445\tcarol\t\t0\tB\n"
	if got := reviewPendingRows(in, ts42); got != want {
		t.Errorf("reviewPendingRows(%s) = %q, want %q", ts42, got, want)
	}
	if got := reviewPendingRows(in, ts43); got != "" {
		t.Errorf("reviewPendingRows(%s) = %q, want empty", ts43, got)
	}
}

func TestReviewPending(t *testing.T) {
	e, data := reviewQueryEnv(t)
	writeStubData(t, data, "prcomments-42",
		`[{"created_at":"2026-12-01T10:00:00Z","id":111,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Old"},{"created_at":"2026-12-01T11:00:00Z","id":333,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Add more stuff??"}]`)
	if err := reviewAdvance(e.ReviewStateFile, "42", ts42); err != nil {
		t.Fatal(err)
	}
	want := "2026-12-01T11:00:00Z\treview-comment\t333\talice\tsrc/a.sh\t12\tAdd more stuff??\n"
	if got := reviewPending(e, "mlhamel/factory", "42"); got != want {
		t.Errorf("reviewPending(42):\n got %q\nwant %q", got, want)
	}
}

func TestMaxTSField(t *testing.T) {
	in := ts42 + "\treview\t445\tcarol\n" +
		"\tconversation\t222\tbot\n" +
		"2026-12-01T12:30:00Z\treview-comment\t444\tbob\n" +
		"\n"
	want := "2026-12-01T12:30:00Z"
	if got := maxTsField(in); got != want {
		t.Errorf("maxTsField = %q, want %q", got, want)
	}
	if got := maxTsField(""); got != "" {
		t.Errorf("maxTsField(empty) = %q, want empty", got)
	}
}

func TestTsvUnescape(t *testing.T) {
	cases := []struct{ in, want string }{
		{`First line\nSecond \"quoted\"`, "First line\nSecond \"quoted\""},
		{`a\\nb`, `a\nb`},
		{`col\tsep`, "col\tsep"},
		{`cr\rhere`, "cr\rhere"},
		{`plain`, "plain"},
	}
	for _, c := range cases {
		if got := tsvUnescape(c.in); got != c.want {
			t.Errorf("tsvUnescape(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestReviewEntriesText(t *testing.T) {
	in, err := os.ReadFile("testdata/review-inputs.tsv")
	if err != nil {
		t.Fatal(err)
	}
	want := "[2026-12-01T12:30:00Z] review body id=445 by carol\nPlease also update the docs.\n\n" +
		"[2026-12-01T10:00:00Z] review thread comment id=111 by alice (file src/a.sh:12)\nRename the variable\n\n" +
		"[2026-12-01T12:00:00Z] review thread comment id=444 by bob (file src/b.sh:5)\nFirst line\nSecond \"quoted\"\n\n"
	if got := reviewEntriesText(string(in)); got != want {
		t.Errorf("reviewEntriesText()\n got %q\nwant %q", got, want)
	}
	if got := reviewEntriesText(""); got != "" {
		t.Errorf("reviewEntriesText(empty) = %q, want empty", got)
	}
}

func checkGolden(t *testing.T, got, goldenFile string) {
	t.Helper()
	if *updateGolden {
		if err := os.WriteFile(goldenFile, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated %s from current render", goldenFile)
		return
	}
	want, err := os.ReadFile(goldenFile)
	if err != nil {
		t.Fatal(err)
	}
	golden := string(want)
	if got != golden {
		i := 0
		for i < len(got) && i < len(golden) && got[i] == golden[i] {
			i++
		}
		start := i - 40
		if start < 0 {
			start = 0
		}
		endGot := i + 40
		if endGot > len(got) {
			endGot = len(got)
		}
		endGolden := i + 40
		if endGolden > len(golden) {
			endGolden = len(golden)
		}
		t.Fatalf("%s mismatch at byte %d (%d vs %d bytes total)\nGOT:    %q\nGOLDEN: %q", goldenFile, i, len(got), len(golden), got[start:endGot], golden[start:endGolden])
	}
}

func TestBuildReviewPromptGolden(t *testing.T) {
	in, err := os.ReadFile("testdata/review-inputs.tsv")
	if err != nil {
		t.Fatal(err)
	}
	got := buildReviewPrompt(&Env{Labels: defaultLabels}, "mlhamel/factory", "99", "agent-42", "", reviewEntriesText(string(in)))
	checkGolden(t, got, "testdata/review-prompt.golden")
}

func TestBuildReviewPromptClosingGolden(t *testing.T) {
	in, err := os.ReadFile("testdata/review-inputs.tsv")
	if err != nil {
		t.Fatal(err)
	}
	got := buildReviewPrompt(&Env{Labels: defaultLabels}, "mlhamel/factory", "99", "agent-42", "42", reviewEntriesText(string(in)))
	checkGolden(t, got, "testdata/review-prompt-closing.golden")
}

const reviewHumanPRComment99 = `[{"created_at":"2026-12-01T10:00:00Z","id":111,"user":{"login":"alice"},"path":"src/a.sh","line":12,"body":"Rename the variable"}]`

func reviewRunSetup(t *testing.T) (*Env, string) {
	t.Helper()
	pathDir := stubPath(t)
	stubGh(t, pathDir)
	stubOpencode(t, pathDir)
	stubBin(t, pathDir, "git", gitStubBody)
	data := stubGhData(t)
	t.Setenv("GH_STUB_LOG", filepath.Join(filepath.Dir(pathDir), "gh.log"))
	t.Setenv("GIT_STUB_LOG", filepath.Join(filepath.Dir(pathDir), "git.log"))
	t.Setenv("STUB_OPENCODE_LOG", filepath.Join(filepath.Dir(pathDir), "opencode.log"))
	e := drainEnv(t, pathDir)
	e.BotUser = "mlhamel-openhands-agent[bot]"
	t.Setenv("GH_STUB_PR_BOT_USER", "app/mlhamel-openhands-agent")
	e.ReviewStateFile = filepath.Join(filepath.Dir(pathDir), "review-state.json")
	return e, data
}

func reviewSessionRan(t *testing.T, e *Env) string {
	t.Helper()
	sessionLog, err := envLog(t, "STUB_OPENCODE_LOG")
	if err != nil {
		t.Fatalf("the review session did not run (no opencode log): %v", err)
	}
	if !strings.Contains(sessionLog, "opencode run") {
		t.Fatalf("the review session did not run, opencode log:\n%s", sessionLog)
	}
	return sessionLog
}

func reviewNoSession(t *testing.T, e *Env) {
	t.Helper()
	if data, err := os.ReadFile(filepath.Join(e.LogDir, "opencode.log")); err == nil && strings.Contains(string(data), "opencode run") {
		t.Fatalf("a pass without launchable input must not start a session:\n%s", data)
	}
}

func reviewStateOf(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the review watermark %s: %v", path, err)
	}
	return string(data)
}

func reviewStateAbsent(t *testing.T, path string) {
	t.Helper()
	if data, err := os.ReadFile(path); err == nil {
		t.Fatalf("the review watermark was written: %q", data)
	}
}

func TestReviewPassOnceLaunchesSession(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	// #1064: keep this test's attach on the log-attachment branch by
	// making the review session log non-empty (the empty-log diagnostic
	// branch is exercised by the diagnostic tests), and only here — the
	// harness itself must leave the default empty stub in place.
	t.Setenv("STUB_OPENCODE_ECHO", "review session started")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	writeStubData(t, data, "issuecomments-99",
		`[{"created_at":"2026-12-01T10:05:00Z","id":222,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]`)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if !launched {
		t.Fatalf("reviewPassOnce: launched = false, want true\n%s", out)
	}
	if !containsWholeLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("the pass does not announce the session, got:\n%s", out)
	}
	if !containsFragment(out, "queue: review session for PR #99 — log: ") {
		t.Fatalf("the pass does not name the session log, want fragment %q, got:\n%s", "queue: review session for PR #99 — log: ", out)
	}
	if !containsFragment(out, "session log attached as artifact") {
		t.Fatalf("with a closing issue the session log is uploaded, want fragment %q, got:\n%s", "session log attached as artifact", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gh api graphql", "pullRequest(number: 99) { reviews(last: 50)", "issue artifact create 42"} {
		if !strings.Contains(ghLog, want) {
			t.Errorf("gh log misses %q:\n%s", want, ghLog)
		}
	}
	for _, gone := range []string{"pulls/99/reviews", "pulls/99/comments", "issues/99/comments"} {
		if strings.Contains(ghLog, gone) {
			t.Errorf("gh log still hits the former REST review inputs via %q:\n%s", gone, ghLog)
		}
	}
	sessionLog := reviewSessionRan(t, e)
	for _, want := range []string{
		"review session for pull request #99 in mlhamel/factory",
		"The checkout is on the PR head branch (agent-42)",
		"[2026-12-01T10:00:00Z] review thread comment id=111 by alice (file src/a.sh:12)",
		"Rename the variable",
		"pulls/99/comments/<id>/replies",
		"Never merge the pull request",
		"post ONE summary comment on the PR",
	} {
		if !strings.Contains(sessionLog, want) {
			t.Errorf("the prompt misses %q:\n%s", want, sessionLog)
		}
	}
	if strings.Contains(sessionLog, "Thanks for the review!") {
		t.Errorf("the bot's own conversation comment leaked into the prompt:\n%s", sessionLog)
	}
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T10:00:00Z"`) {
		t.Errorf("the watermark did not advance to ts42:\n%s", got)
	}
	logs, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-review.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 {
		t.Fatalf("want exactly one review session log for the closing issue, got %v", logs)
	}
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	add, remove := strings.Index(gitLog, "worktree add"), strings.Index(gitLog, "worktree remove")
	if add < 0 || remove < 0 || remove < add {
		t.Fatalf("want git to add the head worktree then remove it after the session, got:\n%s", gitLog)
	}
}

// #1064: a review session that fails with an empty log leaves the
// bounded diagnostic bundle on the closing issue (error outcome) and
// the blocked comment cites it.
func TestReviewPassFailureDiagnosticBundle(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	// The session fails hard and writes nothing: default stub (no
	// STUB_OPENCODE_ECHO) plus a non-zero exit.
	t.Setenv("STUB_OPENCODE_RC", "1")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if !launched {
		t.Fatalf("reviewPassOnce: launched = false, want the session to have run:\n%s", out)
	}
	logs, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-review.log"))
	if err != nil {
		t.Fatal(err)
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(logs[0]), "issue-42-"), "-review.log")
	diag, err := os.ReadFile(logs[0] + ".diag.md")
	if err != nil {
		t.Fatalf("the empty review log must leave a diagnostic bundle: %v", err)
	}
	if len(diag) == 0 {
		t.Fatal("the diagnostic bundle must never be a blank attachment")
	}
	for _, frag := range []string{
		"# Agent session diagnostic " + stamp + " (error)",
		"- issue: #42",
		"- outcome: error — this attachment holds the pass diagnostics because the session log carried no output",
		"- session log: " + logs[0] + " — exists but empty (the runner wrote no output)",
		"- launcher outcome: exit 1",
	} {
		if !strings.Contains(string(diag), frag) {
			t.Fatalf("bundle missing %q:\n%s", frag, diag)
		}
	}
	if !containsFragment(out, "session diagnostic attached as artifact 'Agent session diagnostic ") {
		t.Fatalf("want the diagnostic attach line, got:\n%s", out)
	}
	if !strings.Contains(out, " (error)'") {
		t.Fatalf("want the error outcome in the artifact name, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ghLog, "--name Agent session diagnostic ") || !strings.Contains(ghLog, " (error)") {
		t.Fatalf("want the diagnostic attached under the error outcome, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "Session transcript attached as issue artifact 'Agent session diagnostic ") {
		t.Fatalf("want the blocked comment to cite the artifact, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("a failed review session blocks the closing issue, gh log:\n%s", ghLog)
	}
}

// #1064: a review session that never started attaches exactly one
// startup-error diagnostic — it names the launcher error and the
// missing log — and the launch error surfaces to the pass.
func TestReviewPassStartupErrorDiagnostic(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	e.Provider = "bogus"
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err == nil {
		t.Fatalf("want the launch failure to surface:\n%s", out)
	}
	if launched {
		t.Fatalf("a launch failure is not a launched pass:\n%s", out)
	}
	if !strings.Contains(err.Error(), "unknown provider") {
		t.Fatalf("want the provider resolution error, got: %v", err)
	}
	logs, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-review.log"))
	if err != nil || len(logs) != 0 {
		t.Fatalf("the launcher failed before the runner made a log — want no session log, glob: %v %v", logs, err)
	}
	diags, err := filepath.Glob(filepath.Join(e.LogDir, "issue-42-*-review.log.diag.md"))
	if err != nil || len(diags) != 1 {
		t.Fatalf("want exactly one diagnostic bundle, glob: %v %v", diags, err)
	}
	diag, err := os.ReadFile(diags[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(diag) == 0 {
		t.Fatal("the diagnostic bundle must never be a blank attachment")
	}
	stamp := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(diags[0]), "issue-42-"), "-review.log.diag.md")
	for _, frag := range []string{
		"# Agent session diagnostic " + stamp + " (startup-error)",
		"- issue: #42",
		"- outcome: startup-error — this attachment holds the pass diagnostics because the session log carried no output",
		"- session log: " + filepath.Join(e.LogDir, "issue-42-"+stamp+"-review.log") + " — missing (the runner never created it)",
		"unknown provider",
	} {
		if !strings.Contains(string(diag), frag) {
			t.Fatalf("bundle missing %q:\n%s", frag, diag)
		}
	}
	if strings.Contains(string(diag), "- launcher outcome: none") {
		t.Fatalf("a startup failure must carry its launcher error, got the none-fallback:\n%s", diag)
	}
	if !containsFragment(out, "session diagnostic attached as artifact 'Agent session diagnostic ") {
		t.Fatalf("want the diagnostic attach line, got:\n%s", out)
	}
	if !strings.Contains(out, " (startup-error)'") {
		t.Fatalf("want the startup-error outcome in the artifact name, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(ghLog, "issue artifact create"); n != 1 {
		t.Fatalf("a review startup failure attaches exactly one artifact, got %d:\n%s", n, ghLog)
	}
	if !strings.Contains(ghLog, "--name Agent session diagnostic "+stamp+" (startup-error)") {
		t.Fatalf("want the artifact named with the startup-error outcome, gh log:\n%s", ghLog)
	}
}

// #1064: a review pass with no closing issue has no issue to attach
// to — the say stream is its record, the issue queue stays untouched
// by the artifact machinery.
func TestReviewPassWithoutClosingIssueAttachesNothing(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	// No `Closes #N` in the PR body: the review task is PR-only.
	t.Setenv("GH_STUB_PR_BODY", "")
	t.Setenv("STUB_OPENCODE_RC", "1")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if !launched {
		t.Fatalf("reviewPassOnce: launched = false, want the session to have run:\n%s", out)
	}
	if !containsFragment(out, "queue: PR #99 review failed: the review session exited 1") {
		t.Fatalf("want the failure line, got:\n%s", out)
	}
	if strings.Contains(out, "session log attached as artifact") || strings.Contains(out, "session diagnostic attached as artifact") {
		t.Fatalf("a PR-only pass must not attach anything, got:\n%s", out)
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "issue artifact create") {
		t.Fatalf("a PR-only pass must not create an issue artifact, gh log:\n%s", ghLog)
	}
}

func TestReviewPassOnceSeenCommentSkipsSession(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	seed := "{\n  \"99\": \"" + ts42 + "\",\n  \"__sentinel__\": null\n}\n"
	if err := os.WriteFile(e.ReviewStateFile, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("seen input must not launch a session, got out:\n%s", out)
	}
	if out != "" {
		t.Fatalf("a pass over already-seen input is silent, got:\n%s", out)
	}
	reviewNoSession(t, e)
	if got := reviewStateOf(t, e.ReviewStateFile); got != seed {
		t.Fatalf("the watermark moved on a seen input:\n got %q\nwant %q", got, seed)
	}
	if gitLog, err := envLog(t, "GIT_STUB_LOG"); err == nil && strings.Contains(gitLog, "worktree") {
		t.Fatalf("no input means no git touch, got:\n%s", gitLog)
	}
}

func TestReviewPassOnceBotInputIgnored(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "reviews-99",
		`[{"submitted_at":"2026-12-01T10:06:00Z","id":555,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Changes look good to me."}]`)
	writeStubData(t, data, "issuecomments-99",
		`[{"created_at":"2026-12-01T10:05:00Z","id":222,"user":{"login":"mlhamel-openhands-agent[bot]"},"body":"Thanks for the review!"}]`)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("bot-only input must not launch a session, got out:\n%s", out)
	}
	if out != "" {
		t.Fatalf("a pass with no human input leaves no trace, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
}

func TestReviewPassOnceNeedsHumanPrompt(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	writeStubData(t, data, "prcomments-99",
		`[{"created_at":"2026-12-01T11:00:00Z","id":333,"user":{"login":"alice"},"body":"Add more stuff??"}]`)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if !launched {
		t.Fatalf("new human input must launch a session, got out:\n%s", out)
	}
	if !containsWholeLine(out, "queue: review pass: new human review input on PR #99 — launching a review session") {
		t.Fatalf("the pass does not announce the session, got:\n%s", out)
	}
	sessionLog := reviewSessionRan(t, e)
	for _, want := range []string{
		"Add more stuff??",
		"reply in its thread asking for clarification",
		"gh issue edit 42 --repo mlhamel/factory --remove-label agent-done --add-label needs-human",
		"Do not implement a guess, do not silently scope-creep.",
	} {
		if !strings.Contains(sessionLog, want) {
			t.Errorf("the prompt misses %q:\n%s", want, sessionLog)
		}
	}
	ghLog, err := envLog(t, "GH_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ghLog, "--add-label needs-human") {
		t.Fatalf("the drainer must not do the soft needs-human flip — flipping to needs-human is the session's job here, gh log:\n%s", ghLog)
	}
	if !strings.Contains(ghLog, "gh issue edit 42 --repo mlhamel/factory --add-label agent-working") {
		t.Fatalf("the launch no longer swaps the closing issue to agent-working (#406), gh log:\n%s", ghLog)
	}
	if got := reviewStateOf(t, e.ReviewStateFile); !strings.Contains(got, `"99": "2026-12-01T11:00:00Z"`) {
		t.Errorf("the watermark did not advance to the unclear comment:\n%s", got)
	}
}

func TestReviewPassOnceUnstartableCheckout(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_PR_HEAD", "missing-branch")
	t.Setenv("GIT_STUB_WORKTREE_BRANCH_RC", "1")
	t.Setenv("GIT_STUB_WORKTREE_DETACH_RC", "1")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("a launch that fails before the session starts is not consumed, got out:\n%s", out)
	}
	if !containsWholeLine(out, "queue: review: checkout of missing-branch failed — skipping PR #99") {
		t.Fatalf("the failed checkout is not reported, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitLog, "missing-branch") || strings.Contains(gitLog, "worktree remove") {
		t.Fatalf("the launch aborts on the failed worktree add, git log:\n%s", gitLog)
	}
}

func TestReviewPassOnceRefusesDirtyRespondSlot(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	t.Setenv("GH_STUB_PR_HEAD", "feature-x")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	dir := e.respondWorktreePath()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "wip-draft.txt")
	if err := os.WriteFile(marker, []byte("session WIP"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_STUB_STATUS_SLOT", "?? wip-draft.txt")
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("a refused launch is not consumed, got out:\n%s", out)
	}
	if !containsWholeLine(out, "queue: review: slot worktree "+e.respondWorktreePath()+" holds uncommitted work — refusing to wipe it, skipping PR #99") {
		t.Fatalf("the dirty-slot refusal is not reported, got:\n%s", out)
	}
	if !containsFragment(out, "queue: review: uncommitted-work snapshot: ") {
		t.Fatalf("the refusal must name the WIP snapshot, got:\n%s", out)
	}
	if len(wipSnapshots(t, e.LogDir, "")) == 0 {
		t.Fatalf("the uncommitted work must be snapshotted, got:\n%s", out)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the uncommitted work was wiped: %v", err)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(gitLog, "worktree add") {
		t.Fatalf("the dirty worktree must not be re-added or wiped, git log:\n%s", gitLog)
	}
}

func TestReviewLaunchAdvanceFailureSkipsSession(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	blocker := filepath.Join(e.LogDir, "state-dir-blocked")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ReviewStateFile = filepath.Join(blocker, "state.json")
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("a launch whose watermark write fails must not run the session, got out:\n%s", out)
	}
	if !containsWholeLine(out, "queue: review: could not write the watermark for PR #99 — skipping (the records retry next pass)") {
		t.Fatalf("the failed watermark write is not reported, got:\n%s", out)
	}
	if strings.Contains(out, "could not return to master") || strings.Contains(out, "review session for PR #99") {
		t.Fatalf("the checkout still unwinds to master and no session starts, got:\n%s", out)
	}
	reviewNoSession(t, e)
	reviewStateAbsent(t, e.ReviewStateFile)
	gitLog, err := envLog(t, "GIT_STUB_LOG")
	if err != nil {
		t.Fatal(err)
	}
	from, to := strings.Index(gitLog, "worktree add"), strings.Index(gitLog, "worktree remove")
	if from < 0 || to < 0 || to < from {
		t.Fatalf("the head worktree is unwound after the failed advance, git log:\n%s", gitLog)
	}
}

func TestReviewLaunchAdvanceFailurePreservesState(t *testing.T) {
	e, data := reviewRunSetup(t)
	t.Setenv("GH_STUB_PR_NUMBERS", "99")
	stateDir := filepath.Join(e.LogDir, "state-ro")
	if err := os.Mkdir(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seed := "{\n  \"99\": \"2026-11-01T10:00:00Z\",\n  \"__sentinel__\": null\n}\n"
	path := filepath.Join(stateDir, "state.json")
	if err := os.WriteFile(path, []byte(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(stateDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(stateDir, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	e.ReviewStateFile = path
	writeStubData(t, data, "prcomments-99", reviewHumanPRComment99)
	out, launched, err := reviewPassOnce(e, e.Repo, 3600)
	if err != nil {
		t.Fatalf("reviewPassOnce: %v\n%s", err, out)
	}
	if launched {
		t.Fatalf("a launch whose watermark write fails must not run the session, got out:\n%s", out)
	}
	if !containsWholeLine(out, "queue: review: could not write the watermark for PR #99 — skipping (the records retry next pass)") {
		t.Fatalf("the failed watermark write is not reported, got:\n%s", out)
	}
	reviewNoSession(t, e)
	if got := reviewStateOf(t, path); got != seed {
		t.Fatalf("the failed advance must not touch the pre-existing watermark:\n got %q\nwant %q", got, seed)
	}
}
