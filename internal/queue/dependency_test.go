package queue

import (
	"reflect"
	"testing"
)

func TestParseBlockedBy(t *testing.T) {
	cases := []struct {
		name string
		body string
		want []int
	}{
		{"empty", "", nil},
		{"plain mention only", "See #610 for context.", nil},
		{"simple", "Blocked by #610.", []int{610}},
		{"lowercase", "(blocked by #612)", []int{612}},
		{"mid-sentence", "This one is blocked by #613 (needs i18n keys).", []int{613}},
		{"multiple", "Blocked by #612. Blocked by #613, also blocked by #614.", []int{612, 613, 614}},
		{"dedup", "Blocked by #610\n\nStill blocked by #610.", []int{610}},
		{"ascending order", "blocked by #614\nblocked by #612", []int{612, 614}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseBlockedBy(tc.body)
			if len(got) == 0 && len(tc.want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ParseBlockedBy: want %v, got %v", tc.want, got)
			}
		})
	}
}
