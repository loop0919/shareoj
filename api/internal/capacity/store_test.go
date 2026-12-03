package capacity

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
)

const (
	long    = "00000000-0000-4000-8000-000000000001"
	small   = "00000000-0000-4000-8000-000000000002"
	ended   = "00000000-0000-4000-8000-000000000003"
	hidden  = "00000000-0000-4000-8000-000000000004"
	far     = "00000000-0000-4000-8000-000000000005"
	running = "00000000-0000-4000-8000-000000000006"
)

type storeTest struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	store *Store
}

// newStoreTest migrates a schema of its own, dropped when the test ends, and seeds the contests and the pool status.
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
	schema := fmt.Sprintf("test_capacity_%d", time.Now().UnixNano())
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
	s := storeTest{t: t, ctx: ctx, pool: pool, store: &Store{Pool: pool}}
	s.exec(`INSERT INTO user_profiles(owner_id,handle) SELECT 'user'||n,'user'||n FROM generate_series(0,12) n`)
	s.contest(long, "Long", "1 day", "5 days", 12)
	s.contest(small, "Small", "2 hours", "4 hours", 3)
	s.contest(ended, "Ended", "-3 hours", "-1 hour", 6)
	s.contest(hidden, "Hidden", "1 day", "2 days", 6)
	s.exec(`UPDATE contests SET hidden_at=now() WHERE id=$1`, hidden)
	s.contest(far, "Far", "40 days", "41 days", 0)
	s.contest(running, "Running", "-1 hour", "1 hour", 8)
	s.exec(`INSERT INTO judge_pool_status(judging_hosts,pool_hosts,target_hosts,min_participants,default_hosts,observed_at) VALUES (3,5,3,5,3,now())`)
	return s
}

func (s storeTest) exec(query string, args ...any) {
	s.t.Helper()
	if _, err := s.pool.Exec(s.ctx, query, args...); err != nil {
		s.t.Fatal(err)
	}
}

// contest adds a contest starting and ending at the given offsets from now, with that many registered participants.
func (s storeTest) contest(id, title, start, end string, participants int) {
	s.t.Helper()
	s.exec(`INSERT INTO contests(id,owner_id,title,description,starts_at,ends_at) VALUES ($1,'user0',$2,'',now()+$3::interval,now()+$4::interval)`, id, title, start, end)
	s.exec(`INSERT INTO contest_participants(contest_id,owner_id) SELECT $1,'user'||n FROM generate_series(1,$2::int) n`, id, participants)
}

func (s storeTest) storedPlan(id string) (p Plan, found bool) {
	s.t.Helper()
	var minHosts *int
	err := s.pool.QueryRow(s.ctx, `SELECT max_hosts,min_hosts FROM contest_capacity_plans WHERE contest_id=$1`, id).Scan(&p.Max, &minHosts)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plan{}, false
	}
	if err != nil {
		s.t.Fatal(err)
	}
	if minHosts != nil {
		p.Min = *minHosts
	}
	return p, true
}

func TestSetSavesAndReplacesPlans(t *testing.T) {
	s := newStoreTest(t)
	c, previous, status, err := s.store.Set(s.ctx, long, Plan{Max: 5, Min: 2})
	if err != nil || previous != nil || c.Title != "Long" || !status.Known || status.Pool != 5 {
		t.Fatalf("first set: %+v, %v, %+v, %v", c, previous, status, err)
	}
	if c.Plan == nil || *c.Plan != (Plan{5, 2}) {
		t.Fatalf("contest plan %v", c.Plan)
	}
	_, previous, _, err = s.store.Set(s.ctx, long, Plan{Max: 5})
	if err != nil || previous == nil || *previous != (Plan{5, 2}) {
		t.Fatalf("second set: %v, %v", previous, err)
	}
	var minIsNull bool
	s.holds(&minIsNull, `SELECT min_hosts IS NULL FROM contest_capacity_plans WHERE contest_id=$1`, long)
	if !minIsNull {
		t.Fatal("min_hosts is not NULL")
	}
}

func (s storeTest) holds(dst *bool, query string, args ...any) {
	s.t.Helper()
	if err := s.pool.QueryRow(s.ctx, query, args...).Scan(dst); err != nil {
		s.t.Fatal(err)
	}
}

func TestSetNormalizesEqualMinAndMax(t *testing.T) {
	s := newStoreTest(t)
	if _, _, _, err := s.store.Set(s.ctx, long, Plan{Max: 4, Min: 4}); err != nil {
		t.Fatal(err)
	}
	if p, ok := s.storedPlan(long); !ok || p != (Plan{4, 0}) {
		t.Fatalf("stored %v, %v", p, ok)
	}
}

func TestSetRefuses(t *testing.T) {
	s := newStoreTest(t)
	for _, c := range []struct {
		name string
		id   string
		plan Plan
		want error
	}{
		{"ended", ended, Plan{3, 0}, ErrEnded},
		{"hidden", hidden, Plan{3, 0}, ErrHidden},
		{"missing", "00000000-0000-4000-8000-0000000000ff", Plan{3, 0}, ErrNotFound},
		{"min above max", long, Plan{2, 5}, ErrInvalid},
	} {
		if _, _, _, err := s.store.Set(s.ctx, c.id, c.plan); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	_, _, status, err := s.store.Set(s.ctx, long, Plan{6, 0})
	var many TooManyError
	if !errors.As(err, &many) || many.Pool != 5 || !status.Known {
		t.Fatalf("6 hosts of 5: %v, %+v", err, status)
	}
	if _, ok := s.storedPlan(long); ok {
		t.Fatal("a refused plan was saved")
	}
	s.exec(`UPDATE judge_pool_status SET observed_at=now()-interval '4 minutes'`)
	_, _, status, err = s.store.Set(s.ctx, long, Plan{6, 0})
	if err != nil || status.Known {
		t.Fatalf("stale status: %v, %+v", err, status)
	}
}

func TestClearReturnsToTheAutomaticRule(t *testing.T) {
	s := newStoreTest(t)
	if _, _, _, err := s.store.Set(s.ctx, long, Plan{5, 2}); err != nil {
		t.Fatal(err)
	}
	c, previous, err := s.store.Clear(s.ctx, long)
	if err != nil || previous == nil || *previous != (Plan{5, 2}) || c.Plan != nil || c.Auto != AutoOn {
		t.Fatalf("clear long: %+v, %v, %v", c, previous, err)
	}
	if _, ok := s.storedPlan(long); ok {
		t.Fatal("the plan is still stored")
	}
	s.exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts) VALUES ($1,2)`, hidden)
	if _, previous, err = s.store.Clear(s.ctx, hidden); err != nil || previous == nil || *previous != (Plan{2, 0}) {
		t.Fatalf("clear hidden: %v, %v", previous, err)
	}
	if _, _, err = s.store.Clear(s.ctx, "00000000-0000-4000-8000-0000000000ff"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("clear missing: %v", err)
	}
	c, previous, err = s.store.Clear(s.ctx, small)
	if err != nil || previous != nil || c.Auto != AutoFew {
		t.Fatalf("clear small: %+v, %v, %v", c, previous, err)
	}
	// An ended contest starts nothing, whatever its participants.
	s.exec(`INSERT INTO contest_capacity_plans(contest_id,max_hosts) VALUES ($1,2)`, ended)
	c, previous, err = s.store.Clear(s.ctx, ended)
	if err != nil || previous == nil || c.Auto != AutoOver || c.Target != 0 {
		t.Fatalf("clear ended: %+v, %v, %v", c, previous, err)
	}
}

func TestListShowsUnfinishedContestsInStartOrder(t *testing.T) {
	s := newStoreTest(t)
	if _, _, _, err := s.store.Set(s.ctx, far, Plan{3, 0}); err != nil {
		t.Fatal(err)
	}
	list, more, status, err := s.store.List(s.ctx)
	if err != nil || more != 0 || !status.Known || status.MinParticipants != 5 || status.DefaultHosts != 3 {
		t.Fatalf("list: %v, %d, %+v", err, more, status)
	}
	var ids []string
	for _, c := range list {
		ids = append(ids, c.ID)
	}
	want := []string{running, small, long, far}
	if fmt.Sprint(ids) != fmt.Sprint(want) {
		t.Fatalf("ids %v, want %v", ids, want)
	}
	if r := list[0]; r.Plan != nil || r.Auto != AutoOn || r.Target != 3 || r.Participants != 8 {
		t.Errorf("running %+v", r)
	}
	if sm := list[1]; sm.Auto != AutoFew || sm.Target != 0 {
		t.Errorf("small %+v", sm)
	}
	if f := list[3]; f.Plan == nil || *f.Plan != (Plan{3, 0}) || f.Target != 0 {
		t.Errorf("far %+v", f)
	}
}

func TestListShowsRunningContestsThatStartedLongAgo(t *testing.T) {
	s := newStoreTest(t)
	const old = "00000000-0000-4000-8000-000000000301"
	s.contest(old, "Old", "-3 days", "1 day", 8)
	s.contest("00000000-0000-4000-8000-000000000302", "Old few", "-3 days", "1 day", 2)
	list, _, _, err := s.store.List(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Contest{}
	for _, c := range list {
		got[c.Title] = c
	}
	// It started more than 48 hours ago, so the automatic rule no longer reads it: its first 3 hours are long over.
	if o, ok := got["Old"]; !ok || o.Plan != nil || o.Auto != AutoOver || o.Target != 0 {
		t.Fatalf("old %+v, %v", o, ok)
	}
	if o, ok := got["Old few"]; !ok || o.Auto != AutoFew || o.Target != 0 {
		t.Fatalf("old few %+v, %v", o, ok)
	}
}

func TestListSaysWhenTheAutomaticWindowHasClosed(t *testing.T) {
	s := newStoreTest(t)
	s.contest("00000000-0000-4000-8000-000000000401", "Day two", "-4 hours", "2 days", 8)
	s.contest("00000000-0000-4000-8000-000000000402", "Just over", "-3 hours -16 minutes", "2 days", 8)
	got := s.listed()
	for _, title := range []string{"Day two", "Just over"} {
		if c, ok := got[title]; !ok || c.Auto != AutoOver || c.Target != 0 {
			t.Errorf("%s %+v, %v", title, c, ok)
		}
	}
	// The window closes 15 minutes after the first 3 hours. A store of its own, as the two above use up the budget.
	s = newStoreTest(t)
	s.contest("00000000-0000-4000-8000-000000000403", "Last minute", "-3 hours -14 minutes", "2 days", 8)
	if c, ok := s.listed()["Last minute"]; !ok || c.Auto != AutoOn || c.Target != 3 {
		t.Errorf("last minute %+v, %v", c, ok)
	}
}

// listed is the list by title.
func (s storeTest) listed() map[string]Contest {
	s.t.Helper()
	list, _, _, err := s.store.List(s.ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	got := map[string]Contest{}
	for _, c := range list {
		got[c.Title] = c
	}
	return got
}

func TestListCapsAtTen(t *testing.T) {
	s := newStoreTest(t)
	for i := 1; i <= 12; i++ {
		s.contest(fmt.Sprintf("00000000-0000-4000-8000-0000000001%02d", i), fmt.Sprintf("Extra %d", i), fmt.Sprintf("%d hours", i), fmt.Sprintf("%d hours 10 minutes", i), 0)
	}
	list, more, _, err := s.store.List(s.ctx)
	if err != nil || len(list) != 10 || more != 5 {
		// 12 extras, Long, Small and Running are in range; Far starts beyond 30 days and has no plan.
		t.Fatalf("list: %d contests, more %d, %v", len(list), more, err)
	}
}

func TestListMarksCappedAutoWindows(t *testing.T) {
	s := newStoreTest(t)
	for i, start := range []string{"60 hours", "64 hours", "68 hours"} {
		end := fmt.Sprintf("%d hours", 64+4*i)
		s.contest(fmt.Sprintf("00000000-0000-4000-8000-0000000002%02d", i), fmt.Sprintf("Cap %d", i), start, end, 6)
	}
	list, _, _, err := s.store.List(s.ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Auto{}
	for _, c := range list {
		got[c.Title] = c.Auto
	}
	if got["Cap 0"] != AutoOn || got["Cap 1"] != AutoOn || got["Cap 2"] != AutoCapped {
		t.Fatalf("autos %v", got)
	}
}

func TestRecordLoadKeepsADayAndReturnsTheThirtyMinutePeak(t *testing.T) {
	s := newStoreTest(t)
	s.exec(`INSERT INTO judge_load_samples(observed_at,load) VALUES (now()-interval '2 days',50),(now()-interval '2 hours',9),(now()-interval '20 minutes',4)`)
	submission := func(id, runtime, job, status string, rejudged bool) {
		s.exec(`INSERT INTO submissions(id,owner_id,problem_id,problem_version,problem_title,runtime,source,job,status,rejudged_at)
 VALUES ($1,'user1',$1,1,'t',$2,'x',$3::jsonb,$4,CASE WHEN $5 THEN now() END)`, id, runtime, job, status, rejudged)
	}
	submission("cccccccc-0000-4000-8000-000000000001", "cpp17-isolate", `{}`, "QUEUED", false)
	submission("cccccccc-0000-4000-8000-000000000002", "cpp17-isolate", `{}`, "RUNNING", false)
	submission("cccccccc-0000-4000-8000-000000000003", "cpp17-isolate", `{}`, "QUEUED", true)
	submission("cccccccc-0000-4000-8000-000000000004", "cpp17-isolate", `{"generate":true}`, "QUEUED", false)
	submission("cccccccc-0000-4000-8000-000000000005", "cpp17-isolate", `{}`, "DONE", false)
	submission("cccccccc-0000-4000-8000-000000000006", "cpp17", `{}`, "QUEUED", false)
	s.exec(`INSERT INTO code_runs(id,owner_id,runtime,image,source,stdin) VALUES (gen_random_uuid(),'user1','cpp17-isolate','img','x','')`)
	peak, err := RecordLoad(s.ctx, s.pool)
	if err != nil || peak != 4 {
		t.Fatalf("peak %d, %v", peak, err)
	}
	var old int
	var latest int
	if err := s.pool.QueryRow(s.ctx, `SELECT count(*) FILTER (WHERE observed_at < now()-interval '1 day'), (SELECT load FROM judge_load_samples ORDER BY observed_at DESC LIMIT 1) FROM judge_load_samples`).Scan(&old, &latest); err != nil {
		t.Fatal(err)
	}
	if old != 0 || latest != 3 {
		t.Fatalf("old rows %d, latest load %d", old, latest)
	}
	if p, err := Peak(s.ctx, s.pool); err != nil || p != 4 {
		t.Fatalf("Peak %d, %v", p, err)
	}
}

func TestPlannedTargetIsMaxWhileTheLoadIsUnknown(t *testing.T) {
	s := newStoreTest(t)
	// Nothing recorded in the last 30 minutes: the bridge keeps a plan at its maximum, and the view says so.
	s.exec(`INSERT INTO judge_load_samples(observed_at,load) VALUES (now()-interval '40 minutes',1)`)
	if p, err := Peak(s.ctx, s.pool); err != nil || p != -1 {
		t.Fatalf("peak without samples %d, %v", p, err)
	}
	c, _, _, err := s.store.Set(s.ctx, running, Plan{5, 2})
	if err != nil || c.Target != 5 {
		t.Fatalf("unknown load: %+v, %v", c, err)
	}
	s.exec(`INSERT INTO judge_load_samples(observed_at,load) VALUES (now()-interval '10 minutes',2)`)
	if r, ok := s.listed()["Running"]; !ok || r.Target != 3 {
		t.Fatalf("load 2: %+v, %v", r, ok)
	}
}
