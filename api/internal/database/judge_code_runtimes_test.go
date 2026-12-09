package database_test

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"judge/api/internal/database"
)

func TestJudgeCodeRuntimes(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is required for PostgreSQL integration")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	schema := fmt.Sprintf("test_judge_code_runtimes_%d", time.Now().UnixNano())
	if _, err = conn.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = conn.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`) }()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	query := u.Query()
	query.Set("search_path", schema)
	u.RawQuery = query.Encode()
	pool, err := database.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err = database.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	const published = "00000000-0000-4000-8000-000000000001"
	const scheduled = "00000000-0000-4000-8000-000000000002"
	const unrelated = "00000000-0000-4000-8000-000000000003"
	// The published problem's draft has moved its checker on to C++, but the published copy still runs Python.
	if _, err = pool.Exec(ctx, `INSERT INTO problem_drafts(id,owner_id,draft,published_draft,published_version,published_at) VALUES($1,'alice',$2,$3,1,now())`, published,
		`{"title":"p","checker":{"runtime":"cpp23-gcc","source":"c"},"generators":{"input":{"runtime":"kizu025","source":"g"},"output":{"runtime":"python314","source":"s"}}}`,
		`{"title":"p","checker":{"runtime":"python314","source":"c"},"scoring":{"mode":"aggregate","groups":[],"aggregator":{"runtime":"python314","source":"a"}}}`); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO problem_drafts(id,owner_id,draft,scheduled_draft,scheduled_version,scheduled_at) VALUES($1,'alice',$2,$2,1,now()+interval '1 day')`, scheduled,
		`{"title":"s","interactor":{"runtime":"kizu025","source":"i"},"runTwice":{"runtime":"python314","source":"r"},"generators":{"validation":{"runtime":"python314","source":"v"},"input":{"runtime":"","source":""}}}`); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, `INSERT INTO problem_drafts(id,owner_id,draft) VALUES($1,'bob',$2)`, unrelated,
		`{"title":"u","checker":{"runtime":"rust2024","source":"c"}}`); err != nil {
		t.Fatal(err)
	}

	uses, err := database.JudgeCodeRuntimes(ctx, pool, []string{"python314", "kizu025"})
	if err != nil {
		t.Fatal(err)
	}
	want := []database.JudgeCodeUse{
		{Runtime: "kizu025", ProblemID: published, Copy: "draft", Code: "input"},
		{Runtime: "kizu025", ProblemID: scheduled, Copy: "draft", Code: "interactor"},
		{Runtime: "kizu025", ProblemID: scheduled, Copy: "scheduled", Code: "interactor"},
		{Runtime: "python314", ProblemID: published, Copy: "draft", Code: "output"},
		{Runtime: "python314", ProblemID: published, Copy: "published", Code: "aggregator"},
		{Runtime: "python314", ProblemID: published, Copy: "published", Code: "checker"},
		{Runtime: "python314", ProblemID: scheduled, Copy: "draft", Code: "runTwice"},
		{Runtime: "python314", ProblemID: scheduled, Copy: "draft", Code: "validation"},
		{Runtime: "python314", ProblemID: scheduled, Copy: "scheduled", Code: "runTwice"},
		{Runtime: "python314", ProblemID: scheduled, Copy: "scheduled", Code: "validation"},
	}
	if !reflect.DeepEqual(uses, want) {
		t.Fatalf("named runtimes:\n got %+v\nwant %+v", uses, want)
	}

	// Without names, every runtime in use is listed, and an empty runtime is not a use.
	all, err := database.JudgeCodeRuntimes(ctx, pool, nil)
	if err != nil {
		t.Fatal(err)
	}
	want = append([]database.JudgeCodeUse{{Runtime: "cpp23-gcc", ProblemID: published, Copy: "draft", Code: "checker"}}, want...)
	want = append(want, database.JudgeCodeUse{Runtime: "rust2024", ProblemID: unrelated, Copy: "draft", Code: "checker"})
	if !reflect.DeepEqual(all, want) {
		t.Fatalf("every runtime:\n got %+v\nwant %+v", all, want)
	}

	// A runtime nobody uses gives an empty list, not nil, so that the report says [] rather than null.
	none, err := database.JudgeCodeRuntimes(ctx, pool, []string{"java25"})
	if err != nil {
		t.Fatal(err)
	}
	if none == nil || len(none) != 0 {
		t.Fatalf("unused runtime: %#v", none)
	}
}
