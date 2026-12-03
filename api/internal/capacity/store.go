package capacity

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"judge/api/internal/submissions"
)

var (
	ErrNotFound = errors.New("contest not found")
	ErrHidden   = errors.New("contest is hidden")
	ErrEnded    = errors.New("contest has ended")
	ErrInvalid  = errors.New("invalid plan")
)

// TooManyError means the plan wants more hosts than the pool has. Pool is the number of hosts that can judge.
type TooManyError struct{ Pool int }

func (e TooManyError) Error() string { return fmt.Sprintf("the pool has %d hosts", e.Pool) }

// Auto tells how a contest without a plan is treated by the automatic rule.
type Auto int

const (
	AutoOn     Auto = iota // hosts are wanted around the start
	AutoFew                // too few participants
	AutoCapped             // the daily budget is used up
	AutoOver               // the automatic window has closed
)

const (
	// listLimit is how many contests List returns; listRange is how far ahead it looks for contests without a plan.
	listLimit = 10
	listRange = 30 * 24 * time.Hour
	// autoLookback is how long after its start a contest still counts against the daily budget.
	autoLookback = 48 * time.Hour
	// statusFresh is how recent a pool status record must be to be trusted.
	statusFresh = 3 * time.Minute
)

// Contest is a contest as the operator sees it. Target is the number of hosts wanted now, 0 outside its window. Auto
// means something only when Plan is nil.
type Contest struct {
	ID, Title    string
	StartsAt     time.Time
	EndsAt       time.Time
	Participants int
	Plan         *Plan
	Auto         Auto
	Target       int
}

// PoolStatus is what the judge bridge last recorded. Known is false when the record is older than three minutes.
// MinParticipants and DefaultHosts are read whatever the age of the record.
type PoolStatus struct {
	Known                                                bool
	Judging, Pool, Target, MinParticipants, DefaultHosts int
}

// Store keeps the plans and the load samples.
type Store struct{ Pool *pgxpool.Pool }

// Querier is what RecordLoad and Peak need; *pgxpool.Pool and pgx.Tx satisfy it.
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type queryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func planOf(maxHosts *int, minHosts *int) *Plan {
	if maxHosts == nil {
		return nil
	}
	p := Plan{Max: *maxHosts}
	if minHosts != nil {
		p.Min = *minHosts
	}
	return &p
}

// poolStatus reads the bridge's last record. Without a row the defaults of the rules stand and nothing is known.
func poolStatus(ctx context.Context, q queryer) (PoolStatus, bool, error) {
	st := PoolStatus{MinParticipants: DefaultMinParticipants, DefaultHosts: DefaultHosts}
	var judging int
	var pool, target, minParticipants, defaultHosts *int
	err := q.QueryRow(ctx, `SELECT judging_hosts,pool_hosts,target_hosts,min_participants,default_hosts,observed_at > now() - $1::interval
 FROM judge_pool_status`, statusFresh.String()).Scan(&judging, &pool, &target, &minParticipants, &defaultHosts, &st.Known)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, false, nil
	}
	if err != nil {
		return st, false, err
	}
	st.Judging = judging
	if minParticipants != nil {
		st.MinParticipants = *minParticipants
	}
	if defaultHosts != nil {
		st.DefaultHosts = *defaultHosts
	}
	if target != nil {
		st.Target = *target
	}
	poolKnown := false
	if pool != nil {
		st.Pool, poolKnown = *pool, true
	}
	return st, poolKnown, nil
}

// view lists the contests that matter to the operator, with the state of each. extra names a contest that is wanted
// even when the rules would leave it out.
func view(ctx context.Context, q queryer, st PoolStatus, extra string) ([]Contest, time.Time, error) {
	var target *string
	if extra != "" {
		target = &extra
	}
	rows, err := q.Query(ctx, `SELECT c.id::text,c.title,c.starts_at,c.ends_at,
  (SELECT count(*) FROM contest_participants WHERE contest_id=c.id),p.max_hosts,p.min_hosts,c.hidden_at IS NOT NULL,now()
 FROM contests c LEFT JOIN contest_capacity_plans p ON p.contest_id=c.id
 WHERE (c.hidden_at IS NULL OR c.id=$2::uuid)
  AND (c.starts_at > now() - $1::interval OR c.ends_at + $3::interval > now() OR p.contest_id IS NOT NULL OR c.id=$2::uuid)
 ORDER BY c.starts_at,c.id`, autoLookback.String(), target, Tail.String())
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rows.Close()
	var contests []Contest
	var now time.Time
	hiddenIDs := map[string]bool{}
	for rows.Next() {
		var c Contest
		var maxHosts, minHosts *int
		var hidden bool
		if err = rows.Scan(&c.ID, &c.Title, &c.StartsAt, &c.EndsAt, &c.Participants, &maxHosts, &minHosts, &hidden, &now); err != nil {
			return nil, time.Time{}, err
		}
		c.Plan = planOf(maxHosts, minHosts)
		if hidden {
			hiddenIDs[c.ID] = true
		}
		contests = append(contests, c)
	}
	if err = rows.Err(); err != nil {
		return nil, time.Time{}, err
	}
	// The automatic rule: contests without a plan, big enough and recent, fill the daily budget in opening order.
	var candidates []int
	var windows []Window
	for i, c := range contests {
		if c.Plan == nil && !hiddenIDs[c.ID] && c.Participants >= st.MinParticipants && c.StartsAt.After(now.Add(-autoLookback)) {
			candidates = append(candidates, i)
			windows = append(windows, AutoWindow(c.StartsAt, c.EndsAt))
		}
	}
	admitted := Admit(windows)
	capped := map[int]bool{}
	for k, i := range candidates {
		if !admitted[k] {
			capped[i] = true
		}
	}
	peak, err := Peak(ctx, q)
	if err != nil {
		return nil, time.Time{}, err
	}
	for i := range contests {
		c := &contests[i]
		auto := AutoWindow(c.StartsAt, c.EndsAt)
		switch {
		case c.Plan != nil:
			if PlanWindow(c.StartsAt, c.EndsAt).Open(now) {
				c.Target = c.Plan.Target(c.StartsAt, now, peak)
			}
		case c.Participants < st.MinParticipants:
			c.Auto = AutoFew
		case !now.Before(auto.Closes):
			// Past its first hours, or ended; this also covers contests that started too long ago to be candidates.
			c.Auto = AutoOver
		case capped[i]:
			c.Auto = AutoCapped
		default:
			if auto.Open(now) {
				c.Target = st.DefaultHosts
			}
		}
	}
	return contests, now, nil
}

func find(contests []Contest, id string) (Contest, bool) {
	for _, c := range contests {
		if c.ID == id {
			return c, true
		}
	}
	return Contest{}, false
}

// lockContest reads the contest and holds its row until the transaction ends.
func lockContest(ctx context.Context, tx pgx.Tx, id string) error {
	if !idPattern.MatchString(id) {
		return ErrNotFound
	}
	var hidden, ended bool
	err := tx.QueryRow(ctx, `SELECT hidden_at IS NOT NULL, ends_at + $2::interval <= now() FROM contests WHERE id=$1 FOR UPDATE`, id, Tail.String()).Scan(&hidden, &ended)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if hidden {
		return ErrHidden
	}
	if ended {
		return ErrEnded
	}
	return nil
}

func previousPlan(ctx context.Context, tx pgx.Tx, id string) (*Plan, error) {
	var maxHosts, minHosts *int
	err := tx.QueryRow(ctx, `SELECT max_hosts,min_hosts FROM contest_capacity_plans WHERE contest_id=$1`, id).Scan(&maxHosts, &minHosts)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return planOf(maxHosts, minHosts), nil
}

// Set saves the plan of a contest that has not ended, and returns the plan it replaced.
func (s *Store) Set(ctx context.Context, contestID string, p Plan) (c Contest, previous *Plan, status PoolStatus, err error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return c, nil, status, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = lockContest(ctx, tx, contestID); err != nil {
		return c, nil, status, err
	}
	if !p.Valid() {
		return c, nil, status, ErrInvalid
	}
	if p.Min == p.Max {
		p.Min = 0
	}
	status, poolKnown, err := poolStatus(ctx, tx)
	if err != nil {
		return c, nil, status, err
	}
	if status.Known && poolKnown && p.Max > status.Pool {
		return c, nil, status, TooManyError{Pool: status.Pool}
	}
	if previous, err = previousPlan(ctx, tx, contestID); err != nil {
		return c, nil, status, err
	}
	var minHosts *int
	if p.Min > 0 {
		minHosts = &p.Min
	}
	if _, err = tx.Exec(ctx, `INSERT INTO contest_capacity_plans(contest_id,max_hosts,min_hosts) VALUES ($1,$2,$3)
 ON CONFLICT (contest_id) DO UPDATE SET max_hosts=EXCLUDED.max_hosts,min_hosts=EXCLUDED.min_hosts,updated_at=clock_timestamp()`, contestID, p.Max, minHosts); err != nil {
		return c, nil, status, err
	}
	contests, _, err := view(ctx, tx, status, contestID)
	if err != nil {
		return c, nil, status, err
	}
	c, _ = find(contests, contestID)
	if err = tx.Commit(ctx); err != nil {
		return Contest{}, nil, status, err
	}
	return c, previous, status, nil
}

// Clear removes the plan of a contest, which returns to the automatic rule, and returns the plan it removed.
func (s *Store) Clear(ctx context.Context, contestID string) (c Contest, previous *Plan, err error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return c, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if !idPattern.MatchString(contestID) {
		return c, nil, ErrNotFound
	}
	var locked int
	err = tx.QueryRow(ctx, `SELECT 1 FROM contests WHERE id=$1 FOR UPDATE`, contestID).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, nil, ErrNotFound
	}
	if err != nil {
		return c, nil, err
	}
	if previous, err = previousPlan(ctx, tx, contestID); err != nil {
		return c, nil, err
	}
	if _, err = tx.Exec(ctx, `DELETE FROM contest_capacity_plans WHERE contest_id=$1`, contestID); err != nil {
		return c, nil, err
	}
	status, _, err := poolStatus(ctx, tx)
	if err != nil {
		return c, nil, err
	}
	contests, _, err := view(ctx, tx, status, contestID)
	if err != nil {
		return c, nil, err
	}
	c, _ = find(contests, contestID)
	if err = tx.Commit(ctx); err != nil {
		return Contest{}, nil, err
	}
	return c, previous, nil
}

// Status reads what the judge bridge last recorded about the pool.
func (s *Store) Status(ctx context.Context) (PoolStatus, error) {
	status, _, err := poolStatus(ctx, s.Pool)
	return status, err
}

// List returns the unfinished contests in start order, at most ten, and how many more there are. Contests without a
// plan appear only within 30 days of their start.
func (s *Store) List(ctx context.Context) (contests []Contest, more int, status PoolStatus, err error) {
	status, _, err = poolStatus(ctx, s.Pool)
	if err != nil {
		return nil, 0, status, err
	}
	all, now, err := view(ctx, s.Pool, status, "")
	if err != nil {
		return nil, 0, status, err
	}
	for _, c := range all {
		if !c.EndsAt.Add(Tail).After(now) || (c.Plan == nil && c.StartsAt.After(now.Add(listRange))) {
			continue
		}
		contests = append(contests, c)
	}
	if len(contests) > listLimit {
		more = len(contests) - listLimit
		contests = contests[:listLimit]
	}
	return contests, more, status, nil
}

// load counts the work wanting a host now: submissions and code runs on the isolate runtimes that are not done,
// dispatched or not, leaving out rejudges and authoring runs, which do not come in bursts.
const load = `SELECT (SELECT count(*) FROM submissions WHERE runtime=ANY($1::text[]) AND status <> 'DONE' AND rejudged_at IS NULL AND NOT ` + submissions.AuthoringJob + `)
 + (SELECT count(*) FROM code_runs WHERE runtime=ANY($1::text[]) AND status <> 'DONE')`

// RecordLoad adds the load of now, drops samples older than a day, and returns the peak of the last Lookback.
func RecordLoad(ctx context.Context, q Querier) (peak int, err error) {
	if _, err = q.Exec(ctx, `INSERT INTO judge_load_samples(observed_at,load) SELECT clock_timestamp(), n FROM (`+load+`) AS l(n)
 ON CONFLICT (observed_at) DO UPDATE SET load=EXCLUDED.load`, submissions.IsolateRuntimeIDs()); err != nil {
		return 0, err
	}
	if _, err = q.Exec(ctx, `DELETE FROM judge_load_samples WHERE observed_at < clock_timestamp() - interval '1 day'`); err != nil {
		return 0, err
	}
	return Peak(ctx, q)
}

// Peak is the largest load recorded in the last Lookback, or -1 when nothing was: the load is unknown, so a plan stays
// at its maximum, as the bridge runs it. RecordLoad adds a sample before reading, so the bridge always has one.
func Peak(ctx context.Context, q interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}) (int, error) {
	var peak int
	err := q.QueryRow(ctx, `SELECT COALESCE(max(load),-1) FROM judge_load_samples WHERE observed_at > clock_timestamp() - $1::interval`, Lookback.String()).Scan(&peak)
	return peak, err
}
