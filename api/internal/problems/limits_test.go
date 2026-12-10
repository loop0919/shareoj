package problems

import "testing"

// @ADR-0053
func TestValidDraftLimitRanges(t *testing.T) {
	base := Draft{TimeLimitMS: "1000", MemoryLimitMB: "256"}
	for _, tc := range []struct {
		time, memory string
		valid        bool
	}{
		{"4", "256", false},
		{"5", "256", true},
		{"7", "256", false},
		{"95", "256", true},
		{"150", "256", true},
		{"5000", "256", true},
		{"5005", "256", false},
		{"1000", "0", false},
		{"1000", "1", true},
		{"1000", "63", true},
		{"1000", "222", true},
		{"1000", "512", true},
		{"1000", "513", false},
	} {
		d := base
		d.TimeLimitMS, d.MemoryLimitMB = tc.time, tc.memory
		if got := ValidDraft(d, nil); got != tc.valid {
			t.Errorf("%s ms, %s MiB: got %v", tc.time, tc.memory, got)
		}
	}
}
