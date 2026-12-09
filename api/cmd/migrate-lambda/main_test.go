package main

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"judge/api/internal/database"
)

type recorder struct {
	migrations int
	reports    [][]string
}

func (r *recorder) operations() operations {
	return operations{
		migrate: func(context.Context) error { r.migrations++; return nil },
		judgeCodeRuntimes: func(_ context.Context, runtimes []string) ([]database.JudgeCodeUse, error) {
			r.reports = append(r.reports, runtimes)
			return []database.JudgeCodeUse{{Runtime: "python314", ProblemID: "p", Copy: "published", Code: "checker"}}, nil
		},
	}
}

func decode(t *testing.T, payload string) request {
	t.Helper()
	var in request
	if err := json.Unmarshal([]byte(payload), &in); err != nil {
		t.Fatal(err)
	}
	return in
}

func encode(t *testing.T, out any) string {
	t.Helper()
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Deploy dev invokes the function with {} and expects .migrated == true.
func TestEmptyPayloadMigrates(t *testing.T) {
	var r recorder
	out, err := handle(context.Background(), decode(t, `{}`), r.operations())
	if err != nil {
		t.Fatal(err)
	}
	if got := encode(t, out); got != `{"migrated":true}` || r.migrations != 1 || len(r.reports) != 0 {
		t.Fatalf("out %s, migrations %d, reports %v", got, r.migrations, r.reports)
	}
}

func TestJudgeCodeRuntimesReportDoesNotMigrate(t *testing.T) {
	var r recorder
	out, err := handle(context.Background(), decode(t, `{"report":"judge-code-runtimes","runtimes":["python314","kizu025"]}`), r.operations())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"judgeCodeRuntimes":[{"runtime":"python314","problemId":"p","copy":"published","code":"checker"}]}`
	if got := encode(t, out); got != want || r.migrations != 0 || !reflect.DeepEqual(r.reports, [][]string{{"python314", "kizu025"}}) {
		t.Fatalf("out %s, migrations %d, reports %v", got, r.migrations, r.reports)
	}
}

func TestUnknownReportDoesNothing(t *testing.T) {
	var r recorder
	if _, err := handle(context.Background(), decode(t, `{"report":"everything"}`), r.operations()); err == nil {
		t.Fatal("an unknown report was accepted")
	}
	if r.migrations != 0 || len(r.reports) != 0 {
		t.Fatalf("migrations %d, reports %v", r.migrations, r.reports)
	}
}
