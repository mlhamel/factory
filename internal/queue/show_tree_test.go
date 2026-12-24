package queue

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func treeTestEnv(t *testing.T, tokenPath string) *Env {
	t.Helper()
	return &Env{Repo: "mlhamel/factory", Slug: "mlhamel--factory", LogDir: t.TempDir(), TokenBin: tokenPath, Labels: defaultLabels}
}

func treeInvocations(t *testing.T) string {
	t.Helper()
	log, err := os.ReadFile(os.Getenv("GH_STUB_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	return string(log)
}

type labelFixture struct {
	Name string `json:"name"`
}

// treeIssueFixture is the JSON shape of one gqltree-<N> fixture: one
// complete graphql alias value — the issue fields the wave query
// selects plus the nested one-level subIssues page.
type treeIssueFixture struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	State     string `json:"state"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	Labels    struct {
		Nodes []labelFixture `json:"nodes"`
	} `json:"labels"`
	SubIssues struct {
		TotalCount int                `json:"totalCount"`
		Nodes      []treeIssueFixture `json:"nodes"`
	} `json:"subIssues"`
}

func treeFixtureIssue(number int, title, state, body string, names []string, children ...treeIssueFixture) treeIssueFixture {
	iss := treeIssueFixture{Number: number, Title: title, State: state, Body: body, CreatedAt: "2026-12-01T10:00:00Z"}
	for _, name := range names {
		iss.Labels.Nodes = append(iss.Labels.Nodes, labelFixture{Name: name})
	}
	iss.SubIssues.TotalCount = len(children)
	iss.SubIssues.Nodes = children
	return iss
}

func writeTreeFixture(t *testing.T, data string, iss treeIssueFixture) {
	t.Helper()
	b, err := json.Marshal(iss)
	if err != nil {
		t.Fatal(err)
	}
	writeStubData(t, data, "gqltree-"+strconv.Itoa(iss.Number), string(b))
}

func TestShowTreeFullGraph(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	// Root #100 has three children (fixture order: 130, 120, 110) —
	// 130 is blocked by 120, 120 by 110, 110 unblocked; render order
	// must be the dependency order 110, 120, 130. #110 carries two
	// children; #112 is closed (its subtree done), #111 open.
	writeTreeFixture(t, data, treeFixtureIssue(100, "Root epic", "OPEN", "Parent of the wave trio.",
		[]string{"agent-working", "backend"},
		treeFixtureIssue(130, "Wave C", "OPEN", "blocked by #120", nil),
		treeFixtureIssue(120, "Wave B", "OPEN", "blocked by #110", nil),
		treeFixtureIssue(110, "Wave A", "OPEN", "First wave.", []string{"agent-ready"},
			treeFixtureIssue(111, "Child one", "OPEN", "", nil),
			treeFixtureIssue(112, "Child two", "CLOSED", "", []string{"needs-human"}),
		),
	))
	writeTreeFixture(t, data, treeFixtureIssue(130, "Wave C", "OPEN", "blocked by #120", nil))
	writeTreeFixture(t, data, treeFixtureIssue(120, "Wave B", "OPEN", "blocked by #110", nil))
	writeTreeFixture(t, data, treeFixtureIssue(110, "Wave A", "OPEN", "First wave.", []string{"agent-ready"},
		treeFixtureIssue(111, "Child one", "OPEN", "", nil),
		treeFixtureIssue(112, "Child two", "CLOSED", "", []string{"needs-human"}),
	))
	writeTreeFixture(t, data, treeFixtureIssue(111, "Child one", "OPEN", "", nil))
	writeTreeFixture(t, data, treeFixtureIssue(112, "Child two", "CLOSED", "", []string{"needs-human"}))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "100"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #100 (mlhamel/factory) sub-issue tree\n" +
		"#100 Root epic (open) [agent-working] · children 0/3 closed\n" +
		"├─ #110 Wave A (open) [agent-ready] · children 1/2 closed\n" +
		"│  ├─ #111 Child one (open)\n" +
		"│  └─ #112 Child two (closed) [needs-human] · done\n" +
		"├─ #120 Wave B (open) · blocked by #110\n" +
		"└─ #130 Wave C (open) · blocked by #120\n"
	if out != want {
		t.Fatalf("tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}

	invocations := treeInvocations(t)
	// Three wave documents: root, then children, then grandchildren.
	assertShowGraphqlCount(t, invocations, 3)
	assertShowNoRest(t, invocations)
	for _, alias := range []string{"i130: issue(number: 130)", "i120: issue(number: 120)", "i110: issue(number: 110)"} {
		if !strings.Contains(invocations, alias) {
			t.Fatalf("wave 2 document missing %q; log:\n%s", alias, invocations)
		}
	}
	if !strings.Contains(invocations, "subIssues(first: 50)") {
		t.Fatalf("wave document missing the subIssues page bound; log:\n%s", invocations)
	}
}

func TestShowTreeSiblingOrder(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	// Creation order 121, 122; 121 is blocked by 122 — 122 renders first.
	writeTreeFixture(t, data, treeFixtureIssue(200, "Epic", "OPEN", "", nil,
		treeFixtureIssue(121, "Waiting on its sibling", "OPEN", "blocked by #122", nil),
		treeFixtureIssue(122, "Unblocked", "OPEN", "", nil),
	))
	writeTreeFixture(t, data, treeFixtureIssue(121, "Waiting on its sibling", "OPEN", "blocked by #122", nil))
	writeTreeFixture(t, data, treeFixtureIssue(122, "Unblocked", "OPEN", "", nil))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"200", "--tree"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #200 (mlhamel/factory) sub-issue tree\n" +
		"#200 Epic (open) · children 0/2 closed\n" +
		"├─ #122 Unblocked (open)\n" +
		"└─ #121 Waiting on its sibling (open) · blocked by #122\n"
	if out != want {
		t.Fatalf("tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 2)
}

func TestShowTreeNoChildren(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeTreeFixture(t, data, treeFixtureIssue(140, "Solo issue", "OPEN", "", nil))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "140"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #140 (mlhamel/factory) sub-issue tree\n" +
		"#140 Solo issue (open)\n"
	if out != want {
		t.Fatalf("tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 1)
}

func TestShowTreeDone(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	// Fully closed root #150: every line down to the leaves is done.
	writeTreeFixture(t, data, treeFixtureIssue(150, "Closed epic", "CLOSED", "", nil,
		treeFixtureIssue(151, "First", "CLOSED", "", nil),
		treeFixtureIssue(152, "Second", "CLOSED", "", nil,
			treeFixtureIssue(153, "Grandchild", "CLOSED", "", nil),
		),
	))
	writeTreeFixture(t, data, treeFixtureIssue(151, "First", "CLOSED", "", nil))
	writeTreeFixture(t, data, treeFixtureIssue(152, "Second", "CLOSED", "", nil,
		treeFixtureIssue(153, "Grandchild", "CLOSED", "", nil),
	))
	writeTreeFixture(t, data, treeFixtureIssue(153, "Grandchild", "CLOSED", "", nil))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "150"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #150 (mlhamel/factory) sub-issue tree\n" +
		"#150 Closed epic (closed) · children 2/2 closed · done\n" +
		"├─ #151 First (closed) · done\n" +
		"└─ #152 Second (closed) · children 1/1 closed · done\n" +
		"   └─ #153 Grandchild (closed) · done\n"
	if out != want {
		t.Fatalf("tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 3)

	// A partially closed subtree stays undisturbed: #161 done, #162 open,
	// the parent gets the progress segment but no done marker.
	writeTreeFixture(t, data, treeFixtureIssue(160, "Half", "OPEN", "", nil,
		treeFixtureIssue(161, "Done child", "CLOSED", "", nil),
		treeFixtureIssue(162, "Open child", "OPEN", "", nil),
	))
	writeTreeFixture(t, data, treeFixtureIssue(161, "Done child", "CLOSED", "", nil))
	writeTreeFixture(t, data, treeFixtureIssue(162, "Open child", "OPEN", "", nil))
	out, err = Show(treeTestEnv(t, tokenPath), []string{"--tree", "160"})
	if err != nil {
		t.Fatal(err)
	}
	want = "factory show #160 (mlhamel/factory) sub-issue tree\n" +
		"#160 Half (open) · children 1/2 closed\n" +
		"├─ #161 Done child (closed) · done\n" +
		"└─ #162 Open child (open)\n"
	if out != want {
		t.Fatalf("partial tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
}

func TestShowTreeTitleTruncation(t *testing.T) {
	if got := truncateTitle(strings.Repeat("x", 60)); got != strings.Repeat("x", 48)+"…" {
		t.Fatalf("truncation at %d runes: got %q", treeTitleRunes, got)
	}
	if got := truncateTitle("  spaced title  "); got != "spaced title" {
		t.Fatalf("trim: got %q", got)
	}
	if got := truncateTitle(""); got != "" {
		t.Fatalf("empty: got %q", got)
	}
}

func TestShowTreeArgParsing(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"not a number", []string{"--tree", "abc"}},
		{"two positionals", []string{"--tree", "100", "2"}},
		{"flag alone", []string{"--tree"}},
		{"no args", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := stubPath(t)
			stubGh(t, bin)
			tokenPath := stubToken(t, bin)
			stubGhData(t)
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			e := treeTestEnv(t, tokenPath)
			out, err := Show(e, tc.args)
			if out != "" {
				t.Fatalf("stdout: want empty, got %q", out)
			}
			if err == nil || err.Error() != "show: expected an issue number\nusage: factory show <issue-number> [--tree] [--raw]" {
				t.Fatalf("want ArgError \"show: expected an issue number\", got %v", err)
			}
		})
	}
}

func TestShowTreeDegrades(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{"graphql errors[]", "GH_STUB_GQL_ERRORS", "graphql: boom", "issue #100 tree is not fetchable: graphql errors[]: graphql: boom"},
		{"gh refusal", "GH_STUB_GQL_RC", "3", "issue #100 tree is not fetchable"},
		{"missing fixture", "", "", "issue #100 tree is not fetchable: issue #100 missing from the tree response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin := stubPath(t)
			stubGh(t, bin)
			tokenPath := stubToken(t, bin)
			stubGhData(t)
			if tc.key != "" {
				t.Setenv(tc.key, tc.value)
			}
			t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
			out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "100"})
			if out != "" {
				t.Fatalf("stdout: want empty, got %q", out)
			}
			if err == nil {
				t.Fatal("want a DieError")
			}
			if !strings.HasPrefix(err.Error(), tc.want) {
				t.Fatalf("error:\nwant prefix: %q\ngot:  %q", tc.want, err.Error())
			}
			assertShowGraphqlCount(t, treeInvocations(t), 1)
		})
	}
}

// #1109 state 3 on the tree: an open gate node wears the brique
// "gate · waiting on owner" segment — the owner's wait — and the
// human-verification label stays out of the [labels] bracket, which
// carries agent-state labels only.
func TestShowTreeGateWaitingOnOwner(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	// A childless gate node: wave one fetches the root and traversal
	// finds no new issues — a single graphql call.
	writeTreeFixture(t, data, treeFixtureIssue(300, "Owner gate", "OPEN", "Parked for the owner.",
		[]string{"human-verification"}))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "300"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #300 (mlhamel/factory) sub-issue tree\n" +
		"#300 Owner gate (open) · gate · waiting on owner\n"
	if out != want {
		t.Fatalf("gate tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	if strings.Contains(out, "armed") {
		t.Fatalf("gate node must never carry the drainable armed machinery; out:\n%s", out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 1)
}

// #1042: an open parent carrying the tracker label renders the
// [tracker] marker alone — no agent-state bracket beside it, even when
// state labels survive on the node.
func TestShowTreeTracker(t *testing.T) {
	bin := stubPath(t)
	stubGh(t, bin)
	tokenPath := stubToken(t, bin)
	data := stubGhData(t)

	writeTreeFixture(t, data, treeFixtureIssue(200, "Tracked epic", "OPEN", "Tracks the waves.",
		[]string{"tracker", "agent-ready"},
		treeFixtureIssue(201, "Wave A", "OPEN", "", nil),
	))
	writeTreeFixture(t, data, treeFixtureIssue(201, "Wave A", "OPEN", "", nil))

	t.Setenv("GH_STUB_LOG", filepath.Join(t.TempDir(), "invocations.log"))
	out, err := Show(treeTestEnv(t, tokenPath), []string{"--tree", "200"})
	if err != nil {
		t.Fatal(err)
	}
	want := "factory show #200 (mlhamel/factory) sub-issue tree\n" +
		"#200 Tracked epic (open) [tracker] · children 0/1 closed · waiting on children\n" +
		"└─ #201 Wave A (open)\n"
	if out != want {
		t.Fatalf("tracker tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 2)

	// AC2 boundary: a CLOSED parent still renders through the ordinary
	// label scan — its closed rendering is byte-identical to pre-#1042.
	writeTreeFixture(t, data, treeFixtureIssue(210, "Landed epic", "CLOSED", "", []string{"tracker", "agent-working"},
		treeFixtureIssue(211, "Wave B", "CLOSED", "", []string{"agent-done"}),
	))
	writeTreeFixture(t, data, treeFixtureIssue(211, "Wave B", "CLOSED", "", []string{"agent-done"}))
	out, err = Show(treeTestEnv(t, tokenPath), []string{"--tree", "210"})
	if err != nil {
		t.Fatal(err)
	}
	want = "factory show #210 (mlhamel/factory) sub-issue tree\n" +
		"#210 Landed epic (closed) [agent-working] · children 1/1 closed · done\n" +
		"└─ #211 Wave B (closed) [agent-done] · done\n"
	if out != want {
		t.Fatalf("closed tracker tree render:\nwant:\n%s\ngot:\n%s", want, out)
	}
	assertShowGraphqlCount(t, treeInvocations(t), 4)
}
