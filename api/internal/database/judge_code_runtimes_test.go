package database_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"judge/api/internal/database"
	"judge/api/internal/testdb"
)

// @ADR-0055
func TestJudgeCodeRuntimes(t *testing.T) {
	dsn := testdb.URL(t)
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

	const contest = "00000000-0000-4000-8000-000000000004"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profiles(owner_id,handle) SELECT x,x FROM unnest(ARRAY['alice','bob','tester','setter','operator']) x`)
	exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES($1,'bob','cup','',now(),now()+interval '1 hour')`, contest)
	exec(`INSERT INTO contest_problems(contest_id,problem_id,position,points,draft,problem_version) VALUES($1,$2,0,10,'{"checker":{"runtime":"python314","source":"c"}}',1)`, contest, published)
	exec(`INSERT INTO contest_setters(contest_id,owner_id) VALUES($1,'setter')`, contest)
	exec(`INSERT INTO problem_testers(problem_id,owner_id) VALUES($1,'tester'),($1,'operator')`, published)
	uses, err := database.JudgeCodeRuntimes(ctx, pool, []string{"python314", "kizu025"})
	if err != nil {
		t.Fatal(err)
	}
	want := []database.JudgeCodeUse{
		{Runtime: "kizu025", ProblemID: published, Copy: "draft", Code: "input"},
		{Runtime: "kizu025", ProblemID: scheduled, Copy: "draft", Code: "interactor"},
		{Runtime: "kizu025", ProblemID: scheduled, Copy: "scheduled", Code: "interactor"},
		{Runtime: "python314", ProblemID: published, Copy: "contest", ContestID: contest, Code: "checker"},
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

	t.Run("sources", func(t *testing.T) {
		sources, err := database.JudgeCodeSources(ctx, pool, []string{"python314"})
		if err != nil || len(sources) != 5 {
			t.Fatal(sources, err)
		}
		for i, src := range sources {
			if src.SHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(src.Source))) || i > 0 && sources[i-1].SHA256 >= src.SHA256 {
				t.Fatal(src)
			}
			if src.Source == "c" && (len(src.Uses) != 2 || src.Uses[0].ContestID != contest) {
				t.Fatal(src)
			}
		}
		if _, err := database.JudgeCodeSources(ctx, pool, nil); !errors.Is(err, database.ErrNoRuntimes) {
			t.Fatal(err)
		}
		exec(`UPDATE problem_drafts SET draft=jsonb_set(draft,'{checker,source}',to_jsonb(repeat('x',5242881))) WHERE id=$1`, unrelated)
		if got, err := database.JudgeCodeSources(ctx, pool, []string{"rust2024"}); got != nil || !errors.Is(err, database.ErrJudgeCodeSourcesTooLarge) {
			t.Fatal(err)
		}
	})
	t.Run("notify managers", func(t *testing.T) {
		if _, err := database.NotifyRuntimeReplacement(ctx, pool, "absent", []string{published}); !errors.Is(err, database.ErrUnknownActor) {
			t.Fatal(err)
		}
		if n, err := database.NotifyRuntimeReplacement(ctx, pool, "operator", []string{published, published, contest}); err != nil || n != 4 {
			t.Fatal(n, err)
		}
		var names string
		if err := pool.QueryRow(ctx, `SELECT string_agg(owner_id,',' ORDER BY owner_id) FROM notifications WHERE kind='runtime_replacement'`).Scan(&names); err != nil || names != "alice,bob,setter,tester" {
			t.Fatal(names, err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO notifications(owner_id,actor_id,contest_id,kind) VALUES ('alice','operator',$1,'runtime_replacement')`, contest); err == nil {
			t.Fatal("contest notification accepted")
		}
	})
	t.Run("replace all copies", func(t *testing.T) {
		exec(`INSERT INTO featured_applications(problem_id,preference) VALUES($1,'soon')`, unrelated)
		snapshot := func() string {
			var v string
			if err := pool.QueryRow(ctx, `SELECT string_agg((to_jsonb(d)-'draft'-'published_draft'-'scheduled_draft')::text,',' ORDER BY id) FROM problem_drafts d`).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		before := snapshot()
		for _, want := range []int{3, 0} {
			var count int
			if err := pool.QueryRow(ctx, `SELECT replace_judge_code_runtimes('python314','python315')`).Scan(&count); err != nil || count != want {
				t.Fatal(count, err)
			}
		}
		if got, err := database.JudgeCodeRuntimes(ctx, pool, []string{"python314"}); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
		if got, err := database.JudgeCodeRuntimes(ctx, pool, []string{"python315"}); err != nil || len(got) != 8 {
			t.Fatal(got, err)
		}
		if snapshot() != before {
			t.Fatal("metadata changed")
		}
		var valid bool
		if err := pool.QueryRow(ctx, `SELECT replace_judge_code_runtime(NULL,'a','b') IS NULL AND
            (SELECT draft #>> '{generators,input,runtime}'='' FROM problem_drafts WHERE id=$1)
            AND EXISTS(SELECT 1 FROM featured_applications WHERE problem_id=$2)`, scheduled, unrelated).Scan(&valid); err != nil || !valid {
			t.Fatal(err)
		}
	})
}
