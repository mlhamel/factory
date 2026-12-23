package pins

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	digest := strings.Repeat("a", 64)
	pins, err := Parse("# header\n\nexport FIRST=\"${FIRST:-1.2.3}\"\n" +
		"export DIGEST=\"${DIGEST:-" + digest + "}\"\n")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if pins["FIRST"] != "1.2.3" || pins["DIGEST"] != digest {
		t.Errorf("Parse = %v, want FIRST 1.2.3 + DIGEST a 64-char pin", pins)
	}
	if v, ok := pins["MISSING"]; ok || v != "" {
		t.Errorf("Parse invented MISSING = %q", v)
	}
}

func TestParseRejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		line string
	}{
		{"no export", `OPENCODE_VERSION="2.6.6"`},
		{"not quoted", `export OPENCODE_VERSION=2.6.6`},
		{"plain value", `export OPENCODE_VERSION="2.6.6"`},
		{"no fallback", `export OPENCODE_VERSION="${OPENCODE_VERSION}"`},
		{"cross default", `export A="${B:-1.0}"`},
		{"empty default", `export A="${A:-}"`},
		{"unclosed", `export A="${A:-1.0"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Parse(tc.line); err == nil {
				t.Fatalf("Parse(%q) accepted, want a rejection", tc.line)
			}
		})
	}
}

func TestEmbeddedPins(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		hex   bool
	}{
		{"OPENCODE_VERSION", OpencodeVersion, false},
		{"OPENCODE_SHA256_X64", OpencodeSha256X64, true},
		{"OPENCODE_SHA256_ARM64", OpencodeSha256Arm, true},
		{"GH_VERSION", GhVersion, false},
		{"GH_SHA256_AMD64", GhSha256Amd64, true},
		{"GH_SHA256_ARM64", GhSha256Arm64, true},
		{"MODEL_DEFAULT", ModelDefault, false},
	} {
		if tc.value == "" {
			t.Errorf("%s resolved empty — versions.env lost it or the key was renamed", tc.name)
			continue
		}
		if tc.hex && (len(tc.value) != 64 || strings.Trim(tc.value, "0123456789abcdef") != "") {
			t.Errorf("%s = %q, want a 64-hex digest", tc.name, tc.value)
		}
	}
}
