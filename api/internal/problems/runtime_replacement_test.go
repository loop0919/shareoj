package problems

import "testing"

// @ADR-0055
func TestReplaceRuntimesVisitsEveryJudgeCode(t *testing.T) {
	g := Generator{Runtime: "old"}
	d := Draft{Checker: &Generator{Runtime: "old"}, Interactor: &Generator{Runtime: "old"}, RunTwice: &Generator{Runtime: "old"}, Scoring: &Scoring{Aggregator: &Generator{Runtime: "old"}}, Generators: &Generators{Input: g, Output: g, Validation: g}}
	replace := func(id string) (string, bool) { return "new", id == "old" }
	got := ReplaceRuntimes(&d, replace)
	want := []string{"checker", "interactor", "runTwice", "aggregator", "validation", "input", "output"}
	if len(got) != len(want) {
		t.Fatal(got)
	}
	for i, name := range want {
		if got[i] != (RuntimeReplacement{Code: name, From: "old", To: "new"}) {
			t.Error(got[i])
		}
	}
	if ReplaceRuntimes(&d, replace) != nil {
		t.Fatal("second replacement")
	}
	if ReplaceRuntimes(&Draft{Generators: &Generators{}}, func(string) (string, bool) { t.Fatal("empty"); return "", false }) != nil {
		t.Fatal("empty")
	}
}
