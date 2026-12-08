package testgh

import (
	"strings"
	"testing"
)

func TestValidateLabelsFixture(t *testing.T) {
	cases := []struct {
		note    string
		fixture string
		wantErr string
	}{
		{
			note:    "gh view shape",
			fixture: `{"labels":[{"name":"agent-done"}]}`,
			wantErr: "",
		},
		{
			note:    "empty labels array stays valid",
			fixture: `{"labels":[]}`,
			wantErr: "",
		},
		{
			note:    "array-shaped root, the #325 mistake class",
			fixture: `[{"name":"agent-done"}]`,
			wantErr: "the root is not an object",
		},
		{
			note:    "missing labels key",
			fixture: `{"body":"hi"}`,
			wantErr: `"labels" is missing or null`,
		},
		{
			note:    "labels null",
			fixture: `{"labels":null}`,
			wantErr: `"labels" is missing or null`,
		},
		{
			note:    "labels object, not array",
			fixture: `{"labels":{"name":"agent-done"}}`,
			wantErr: `"labels" is not an array`,
		},
		{
			note:    "not JSON",
			fixture: `{`,
			wantErr: "the root is not an object",
		},
	}
	for _, tc := range cases {
		t.Run(tc.note, func(t *testing.T) {
			err := validateLabelsFixture("labels-12", tc.fixture)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("fixture %s should pass, got: %v", tc.fixture, err)
			case tc.wantErr != "" && err == nil:
				t.Fatalf("fixture %s should be rejected, got nil", tc.fixture)
			case tc.wantErr != "":
				if !strings.Contains(err.Error(), "labels-12") {
					t.Errorf("rejection must name the fixture file, got: %v", err)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("rejection %q missing substring %q", err, tc.wantErr)
				}
			}
		})
	}
}
