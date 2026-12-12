package problems

type RuntimeReplacement struct {
	Code string `json:"code"`
	From string `json:"from"`
	To   string `json:"to"`
}

// ReplaceRuntimes visits only code fields that are actually present in the draft.
func ReplaceRuntimes(d *Draft, replace func(string) (string, bool)) []RuntimeReplacement {
	var changes []RuntimeReplacement
	visit := func(name string, code *Generator) {
		if code == nil || code.Runtime == "" {
			return
		}
		if next, ok := replace(code.Runtime); ok {
			changes = append(changes, RuntimeReplacement{Code: name, From: code.Runtime, To: next})
			code.Runtime = next
		}
	}
	visit("checker", d.Checker)
	visit("interactor", d.Interactor)
	visit("runTwice", d.RunTwice)
	if d.Scoring != nil {
		visit("aggregator", d.Scoring.Aggregator)
	}
	if g := d.Generators; g != nil {
		visit("validation", &g.Validation)
		visit("input", &g.Input)
		visit("output", &g.Output)
	}
	return changes
}
