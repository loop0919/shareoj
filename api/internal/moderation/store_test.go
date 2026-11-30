package moderation

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/database"
	"judge/api/internal/profiles"
)

// The fixture's problems, posts and contests. mallory owns P1 to P6, B1, B2, C1 and C2; alice owns A1 and C3; dave,
// who deleted his account before, owns PD and CD.
const (
	p1 = "00000000-0000-4000-8000-000000000001" // published
	p2 = "00000000-0000-4000-8000-000000000002" // scheduled
	p3 = "00000000-0000-4000-8000-000000000003" // draft
	p4 = "00000000-0000-4000-8000-000000000004" // applied to 定期便, unpublished
	p5 = "00000000-0000-4000-8000-000000000005" // published by mallory's ended contest C2
	p6 = "00000000-0000-4000-8000-000000000006" // published by alice's ended contest C3
	a1 = "00000000-0000-4000-8000-0000000000a1" // alice's, applied to 定期便
	pd = "00000000-0000-4000-8000-0000000000d1" // dave's, published
	b1 = "00000000-0000-4000-8000-0000000000b1" // published
	b2 = "00000000-0000-4000-8000-0000000000b2" // draft
	c1 = "00000000-0000-4000-8000-0000000000c1" // mallory's, not started
	c2 = "00000000-0000-4000-8000-0000000000c2" // mallory's, ended and released
	c3 = "00000000-0000-4000-8000-0000000000c3" // alice's, ended and released
	cd = "00000000-0000-4000-8000-0000000000cd" // dave's, ended and released

	malloryAvatar   = "data:image/png;base64,iVBORw0KGgo="
	malloryAccounts = `{"x":"mallory_x","atcoder":"mallory_ac","codeforces":"","yukicoder":""}`
	daveHandle      = "deleted_0a1b2c3d4e5"
)

type storeTest struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	store *Store
}

// newStoreTest migrates a schema of its own, dropped when the test ends, and seeds the fixture above.
func newStoreTest(t *testing.T) storeTest {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL required")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	schema := fmt.Sprintf("test_moderation_%d", time.Now().UnixNano())
	if _, err = conn.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := conn.Exec(ctx, `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Error(err)
		}
	})
	u, _ := url.Parse(dsn)
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	pool, err := database.Open(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = database.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	s := storeTest{t: t, ctx: ctx, pool: pool, store: &Store{Pool: pool, Operators: map[string]bool{"op": true}}}
	s.exec(`INSERT INTO user_profiles(owner_id,handle,avatar,accounts) VALUES('mallory','mallory',$1,$2),('alice','alice','','{}'),('bob','bob','','{}'),('op','operator','','{}')`, malloryAvatar, malloryAccounts)
	s.exec(`INSERT INTO user_profiles(owner_id,handle,deleted_at) VALUES('dave',$1,now()-interval '1 day')`, daveHandle)
	for _, p := range []struct{ id, owner string }{{p1, "mallory"}, {p2, "mallory"}, {p3, "mallory"}, {p4, "mallory"}, {p5, "mallory"}, {p6, "mallory"}, {a1, "alice"}, {pd, "dave"}} {
		s.exec(`INSERT INTO problem_drafts(id,owner_id,draft) VALUES($1,$2,jsonb_build_object('title',$3::text))`, p.id, p.owner, "draft of "+p.id)
	}
	s.exec(`UPDATE problem_drafts SET published_draft=draft,published_version=1,published_at=now()-interval '1 hour' WHERE id=ANY($1::uuid[])`, []string{p1, p5, p6, pd})
	s.exec(`UPDATE problem_drafts SET scheduled_at=now()+interval '1 day',scheduled_draft=draft,scheduled_version=1 WHERE id=$1`, p2)
	s.exec(`INSERT INTO featured_applications(problem_id,preference) VALUES($1,'soon'),($2,'later')`, p4, a1)
	s.exec(`INSERT INTO featured_previews(scheduled_at,slot,problem_id) VALUES(now()+interval '1 day','easy',$1),(now()+interval '1 day','hard',$2)`, p4, a1)
	s.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown,published_title,published_markdown,published_version,published_at) VALUES($1,'mallory','B1 draft','B1 body','B1','B1 published body',1,now())`, b1)
	s.exec(`INSERT INTO blog_posts(id,owner_id,title,markdown) VALUES($1,'mallory','B2 draft','B2 body')`, b2)
	s.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES($1,'mallory','C1','',now()+interval '1 day',now()+interval '2 days')`, c1)
	for _, c := range []struct{ id, owner string }{{c2, "mallory"}, {c3, "alice"}, {cd, "dave"}} {
		s.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at,released) VALUES($1,$2,'ended','',now()-interval '2 days',now()-interval '1 day',true)`, c.id, c.owner)
	}
	s.exec(`INSERT INTO contest_problems(contest_id,problem_id,position,points,draft,problem_version) VALUES($1,$2,0,100,'{}',1),($3,$4,0,100,'{}',1)`, c2, p5, c3, p6)
	s.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job) VALUES
	 ('00000000-0000-4000-8000-00000000e001','mallory',$1,1,'P6','cpp17','x','{}'),
	 ('00000000-0000-4000-8000-00000000e002','mallory',$1,1,'P6','cpp17','x','{"easyTest":true}')`, p6)
	return s
}

func (s storeTest) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// holds fails the test unless the query returns true.
func (s storeTest) holds(what, query string, args ...any) {
	s.t.Helper()
	var ok bool
	if err := s.pool.QueryRow(s.ctx, query, args...).Scan(&ok); err != nil {
		s.t.Fatalf("%s: %v", what, err)
	}
	if !ok {
		s.t.Errorf("%s does not hold", what)
	}
}

func (s storeTest) suspend(owner string) Outcome {
	s.t.Helper()
	out, err := s.store.Suspend(s.ctx, owner)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func (s storeTest) lift(number int64) Outcome {
	s.t.Helper()
	out, err := s.store.Lift(s.ctx, number)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

// snapshot reads every column that suspension and lifting may change, to tell whether a call changed anything.
func (s storeTest) snapshot() string {
	s.t.Helper()
	var out string
	err := s.pool.QueryRow(s.ctx, `SELECT concat_ws('|',
	 (SELECT string_agg(concat_ws(',',owner_id,handle,avatar,accounts::text,version,deleted_at),';' ORDER BY owner_id) FROM user_profiles),
	 (SELECT string_agg(concat_ws(',',id,version,published_draft IS NOT NULL,scheduled_at IS NOT NULL),';' ORDER BY id) FROM problem_drafts),
	 (SELECT string_agg(concat_ws(',',id,version,published_title),';' ORDER BY id) FROM blog_posts),
	 (SELECT string_agg(concat_ws(',',id,hidden_at),';' ORDER BY id) FROM contests),
	 (SELECT string_agg(concat_ws(',',number,owner_id,handle,lifted_at),';' ORDER BY number) FROM account_suspensions),
	 (SELECT string_agg(problem_id::text,';' ORDER BY problem_id) FROM featured_applications),
	 (SELECT string_agg(problem_id::text,';' ORDER BY problem_id) FROM featured_previews))`).Scan(&out)
	if err != nil {
		s.t.Fatal(err)
	}
	return out
}

func TestSuspend(t *testing.T) {
	s := newStoreTest(t)
	out := s.suspend("mallory")
	if out.Number < 1 || out.Owner != "mallory" || out.Handle != "mallory" || out.Already || out.Problems != 2 || out.Posts != 1 || out.Contests != 2 {
		t.Fatalf("outcome %+v", out)
	}
	var handle string
	if err := s.pool.QueryRow(s.ctx, `SELECT handle FROM user_profiles WHERE owner_id='mallory'`).Scan(&handle); err != nil {
		t.Fatal(err)
	}
	if !profiles.DeletedHandle.MatchString(handle) {
		t.Errorf("handle %q is no placeholder", handle)
	}
	s.holds("profile emptied like a deletion", `SELECT avatar='' AND accounts='{}'::jsonb AND deleted_at IS NOT NULL AND version=2 FROM user_profiles WHERE owner_id='mallory'`)
	s.holds("P1 and P5 unpublished", `SELECT bool_and(published_draft IS NULL AND published_version=0 AND published_at IS NULL AND version=2) FROM problem_drafts WHERE id=ANY($1::uuid[])`, []string{p1, p5})
	s.holds("P2 reservation cancelled", `SELECT scheduled_at IS NULL AND scheduled_draft IS NULL AND scheduled_version IS NULL AND published_draft IS NULL FROM problem_drafts WHERE id=$1`, p2)
	s.holds("P3 untouched", `SELECT published_draft IS NULL AND version=1 FROM problem_drafts WHERE id=$1`, p3)
	s.holds("drafts kept", `SELECT bool_and(draft=jsonb_build_object('title','draft of '||id::text)) FROM problem_drafts`)
	s.holds("P4 application withdrawn", `SELECT NOT EXISTS(SELECT 1 FROM featured_applications WHERE problem_id=$1)`, p4)
	s.holds("mallory's previews removed", `SELECT NOT EXISTS(SELECT 1 FROM featured_previews f JOIN problem_drafts d ON d.id=f.problem_id WHERE d.owner_id='mallory')`)
	s.holds("alice's application and preview kept", `SELECT EXISTS(SELECT 1 FROM featured_applications WHERE problem_id=$1) AND EXISTS(SELECT 1 FROM featured_previews WHERE problem_id=$1)`, a1)
	s.holds("P6 in alice's contest stays public", `SELECT published_draft IS NOT NULL AND version=1 FROM problem_drafts WHERE id=$1`, p6)
	s.holds("B1 unpublished", `SELECT published_title IS NULL AND published_markdown IS NULL AND published_version=0 AND published_at IS NULL FROM blog_posts WHERE id=$1`, b1)
	s.holds("post drafts kept", `SELECT bool_and(title=CASE id WHEN $1 THEN 'B1 draft' ELSE 'B2 draft' END AND markdown=CASE id WHEN $1 THEN 'B1 body' ELSE 'B2 body' END) FROM blog_posts`, b1)
	s.holds("B2 untouched", `SELECT published_title IS NULL AND version=1 FROM blog_posts WHERE id=$1`, b2)
	s.holds("C1 and C2 hidden", `SELECT bool_and(hidden_at IS NOT NULL) FROM contests WHERE id=ANY($1::uuid[])`, []string{c1, c2})
	s.holds("C3 shown", `SELECT hidden_at IS NULL FROM contests WHERE id=$1`, c3)
	s.holds("profile kept in the record", `SELECT handle='mallory' AND avatar=$2 AND accounts=$3::jsonb AND lifted_at IS NULL FROM account_suspensions WHERE number=$1`, out.Number, malloryAvatar, malloryAccounts)

	before := s.snapshot()
	if _, err := s.store.Suspend(s.ctx, "op"); !errors.Is(err, ErrOperator) {
		t.Errorf("operator: %v", err)
	}
	if _, err := s.store.Suspend(s.ctx, "nobody"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown owner: %v", err)
	}
	if s.snapshot() != before {
		t.Error("a refused suspension changed the database")
	}
}

// Review Focus 1: what the owner publishes while being suspended is taken down by suspending again.
func TestSuspendAgain(t *testing.T) {
	s := newStoreTest(t)
	first := s.suspend("mallory")
	s.exec(`UPDATE problem_drafts SET published_draft=draft,published_version=version+1,published_at=now(),version=version+1 WHERE id=$1`, p3)
	again := s.suspend("mallory")
	if !again.Already || again.Number != first.Number || again.Handle != "mallory" || again.Problems != 1 || again.Posts != 0 || again.Contests != 0 {
		t.Fatalf("outcome %+v after %+v", again, first)
	}
	s.holds("P3 unpublished", `SELECT published_draft IS NULL FROM problem_drafts WHERE id=$1`, p3)
	s.holds("one record", `SELECT count(*)=1 FROM account_suspensions`)
}

func TestLift(t *testing.T) {
	s := newStoreTest(t)
	number := s.suspend("mallory").Number
	out := s.lift(number)
	if out.Number != number || out.Owner != "mallory" || out.Handle != "mallory" || out.Already || out.Contests != 2 {
		t.Fatalf("outcome %+v", out)
	}
	s.holds("profile restored", `SELECT handle='mallory' AND avatar=$1 AND accounts=$2::jsonb AND deleted_at IS NULL AND version=3 FROM user_profiles WHERE owner_id='mallory'`, malloryAvatar, malloryAccounts)
	s.holds("C1 and C2 shown", `SELECT bool_and(hidden_at IS NULL) FROM contests WHERE id=ANY($1::uuid[])`, []string{c1, c2})
	s.holds("P1 and P5 stay unpublished", `SELECT bool_and(published_draft IS NULL) FROM problem_drafts WHERE id=ANY($1::uuid[])`, []string{p1, p5})
	s.holds("B1 stays unpublished", `SELECT published_title IS NULL FROM blog_posts WHERE id=$1`, b1)
	s.holds("P2 reservation not restored", `SELECT scheduled_at IS NULL FROM problem_drafts WHERE id=$1`, p2)
	s.holds("P4 application not restored", `SELECT NOT EXISTS(SELECT 1 FROM featured_applications WHERE problem_id=$1)`, p4)
	s.holds("record lifted", `SELECT lifted_at IS NOT NULL FROM account_suspensions WHERE number=$1`, number)

	before := s.snapshot()
	again := s.lift(number)
	if !again.Already || again.Number != number || again.Owner != "mallory" || again.Handle != "mallory" || again.Contests != 0 {
		t.Fatalf("second lift %+v", again)
	}
	if s.snapshot() != before {
		t.Error("lifting again changed the database")
	}
	if _, err := s.store.Lift(s.ctx, number+100); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown number: %v", err)
	}
}

// Review Focus 3: when the original handle is someone else's, lifting changes nothing.
func TestLiftHandleTaken(t *testing.T) {
	s := newStoreTest(t)
	number := s.suspend("mallory").Number
	s.exec(`UPDATE user_profiles SET handle='mallory' WHERE owner_id='bob'`)
	before := s.snapshot()
	if _, err := s.store.Lift(s.ctx, number); !errors.Is(err, ErrHandleTaken) {
		t.Fatalf("lift: %v", err)
	}
	s.holds("record not lifted", `SELECT lifted_at IS NULL FROM account_suspensions WHERE number=$1`, number)
	s.holds("C1 and C2 still hidden", `SELECT bool_and(hidden_at IS NOT NULL) FROM contests WHERE id=ANY($1::uuid[])`, []string{c1, c2})
	if s.snapshot() != before {
		t.Error("a refused lift changed the database")
	}
}

func TestSuspendDeleted(t *testing.T) {
	s := newStoreTest(t)
	var deletedAt time.Time
	if err := s.pool.QueryRow(s.ctx, `SELECT deleted_at FROM user_profiles WHERE owner_id='dave'`).Scan(&deletedAt); err != nil {
		t.Fatal(err)
	}
	profileKept := `SELECT handle=$1 AND deleted_at=$2 AND version=1 FROM user_profiles WHERE owner_id='dave'`
	out := s.suspend("dave")
	if out.Owner != "dave" || out.Handle != "" || out.Already || out.Problems != 1 || out.Posts != 0 || out.Contests != 1 {
		t.Fatalf("outcome %+v", out)
	}
	s.holds("PD unpublished", `SELECT published_draft IS NULL FROM problem_drafts WHERE id=$1`, pd)
	s.holds("CD hidden", `SELECT hidden_at IS NOT NULL FROM contests WHERE id=$1`, cd)
	s.holds("no handle kept", `SELECT handle IS NULL FROM account_suspensions WHERE number=$1`, out.Number)
	s.holds("profile unchanged by suspension", profileKept, daveHandle, deletedAt)

	lifted := s.lift(out.Number)
	if lifted.Handle != "" || lifted.Already || lifted.Contests != 1 {
		t.Fatalf("lift %+v", lifted)
	}
	s.holds("profile unchanged by lifting", profileKept, daveHandle, deletedAt)
	s.holds("CD shown", `SELECT hidden_at IS NULL FROM contests WHERE id=$1`, cd)
	s.holds("PD stays unpublished", `SELECT published_draft IS NULL FROM problem_drafts WHERE id=$1`, pd)
}

func TestActive(t *testing.T) {
	s := newStoreTest(t)
	mallory := s.suspend("mallory").Number
	dave := s.suspend("dave").Number
	active, err := s.store.Active(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Outcome{{Number: dave, Owner: "dave"}, {Number: mallory, Owner: "mallory", Handle: "mallory"}}
	if fmt.Sprint(active) != fmt.Sprint(want) {
		t.Fatalf("active %+v, want %+v", active, want)
	}
	s.lift(mallory)
	s.lift(dave)
	if active, err = s.store.Active(s.ctx); err != nil || active == nil || len(active) != 0 {
		t.Fatalf("active after lifting: %#v %v", active, err)
	}
}

func TestResolve(t *testing.T) {
	s := newStoreTest(t)
	resolve := func(raw string) Target {
		t.Helper()
		target, err := s.store.Resolve(s.ctx, raw)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", raw, err)
		}
		return target
	}
	for _, raw := range []string{"mallory", "https://x/problems/" + p1, "https://x/contests/" + c3 + "/problems/" + p6, "https://x/blog/" + b2} {
		target := resolve(raw)
		if target.Owner != "mallory" || target.Handle != "mallory" || target.Deleted || target.Operator || target.CreatedAt.IsZero() ||
			target.Problems != 2 || target.Posts != 1 || target.Contests != 2 || target.Submissions != 1 || target.Suspension != 0 {
			t.Errorf("Resolve(%q) = %+v", raw, target)
		}
	}
	if target := resolve("https://x/contests/" + c3); target.Owner != "alice" || target.Handle != "alice" {
		t.Errorf("contest owner %+v", target)
	}
	if target := resolve("operator"); target.Owner != "op" || !target.Operator {
		t.Errorf("operator %+v", target)
	}
	number := s.suspend("mallory").Number
	if target := resolve("mallory"); target.Owner != "mallory" || target.Suspension != number || target.Handle != "mallory" || target.Deleted ||
		target.Problems != 0 || target.Posts != 0 || target.Contests != 0 {
		t.Errorf("suspended %+v", target)
	}
	if target := resolve("https://x/problems/" + pd); target.Owner != "dave" || !target.Deleted || target.Handle != "" || target.Problems != 1 {
		t.Errorf("deleted owner %+v", target)
	}
	for _, raw := range []string{"nobody", "a b", "https://x/problems/00000000-0000-4000-8000-0000000000ff"} {
		if _, err := s.store.Resolve(s.ctx, raw); !errors.Is(err, ErrNotFound) {
			t.Errorf("Resolve(%q): %v", raw, err)
		}
	}
}
