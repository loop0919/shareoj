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

// @ADR-0062
func TestCommunicationLimitsAndStatement(t *testing.T) {
	code := &Generator{Runtime: "python314", Protocol: "communication", Source: "private"}
	d := Draft{TimeLimitMS: "1000", MemoryLimitMB: "256", Interactor: code}
	runtimes := []string{"python314"}
	if !ValidDraft(d, runtimes) {
		t.Fatal("expected a communication interactor")
	}
	var page PublicProblem
	page.SetStatement(d)
	if !page.Communication || !page.Interactive {
		t.Fatal("missing communication indicator")
	}
	d.MemoryLimitMB = "257"
	if ValidDraft(d, runtimes) {
		t.Fatal("accepted over 256 MiB per participant")
	}
	d.MemoryLimitMB = "256"
	d.Interactor, d.Checker = nil, code
	if ValidDraft(d, runtimes) {
		t.Fatal("accepted communication checker")
	}
	d.Checker, d.RunTwice = nil, code
	if ValidDraft(d, runtimes) {
		t.Fatal("accepted communication run-twice")
	}
	page.SetStatement(d)
	if page.Communication {
		t.Fatal("carried communication over to another method")
	}
}
