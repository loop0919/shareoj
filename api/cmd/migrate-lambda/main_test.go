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

// @ADR-0055
func TestRuntimeMaintenanceOperations(t *testing.T) {
	var r recorder
	ops := r.operations()
	ops.judgeCodeSources = func(_ context.Context, ids []string) ([]database.JudgeCodeSource, error) {
		if !reflect.DeepEqual(ids, []string{"cpp17"}) {
			t.Fatal(ids)
		}
		return []database.JudgeCodeSource{}, nil
	}
	ops.notifyRuntimeReplacement = func(_ context.Context, actor string, ids []string) (int, error) {
		if actor != "operator" || !reflect.DeepEqual(ids, []string{"p"}) {
			t.Fatal(actor, ids)
		}
		return 1, nil
	}
	for payload, want := range map[string]string{
		`{"report":"judge-code-sources","runtimes":["cpp17"]}`:                           `{"judgeCodeSources":[]}`,
		`{"operation":"notify-runtime-replacement","actor":"operator","problems":["p"]}`: `{"notified":1}`,
	} {
		out, err := handle(context.Background(), decode(t, payload), ops)
		if err != nil || encode(t, out) != want {
			t.Fatal(out, err)
		}
	}
	if _, err := handle(context.Background(), request{Operation: "notify-runtime-replacement", Report: "judge-code-runtimes"}, ops); err == nil || r.migrations != 0 || len(r.reports) > 0 {
		t.Fatal(r, err)
	}
}
