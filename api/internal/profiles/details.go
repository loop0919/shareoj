package profiles

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Statistics keeps the calendar separate so hiding it removes every daily breakdown.
type Statistics struct {
	Values         map[string]int  `json:"values"`
	Ranks          map[string]int  `json:"ranks"`
	Problems       []ProblemRecord `json:"problems"`
	Activity       []Day           `json:"activity,omitempty"`
	HistoryVisible bool            `json:"historyVisible"`
	Difficulty     *Difficulty     `json:"difficulty,omitempty"`
	Rounds         []Round         `json:"rounds"`
	Contests       []Competition   `json:"contests"`
}

type Difficulty struct {
	Count    int     `json:"count"`
	Set      float64 `json:"set"`
	Voted    float64 `json:"voted"`
	Absolute float64 `json:"absolute"`
}

type ProblemRecord struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Level     int      `json:"level"`
	Published bool     `json:"published"`
	Languages []string `json:"languages"`
}

type Day struct {
	Date      string   `json:"date"`
	Submitted int      `json:"submitted"`
	Accepted  int      `json:"accepted"`
	First     int      `json:"first"`
	Published int      `json:"published"`
	Problems  []string `json:"problems"`
}

// A public lookup has only a handle. The authenticated route supplies only the verified owner.
func (s *Store) Statistics(ctx context.Context, handle, owner string) (Statistics, error) {
	var result Statistics
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	err = tx.QueryRow(ctx, `SELECT owner_id,activity_public OR owner_id=$2 FROM user_profiles WHERE deleted_at IS NULL
 AND (($2='' AND handle=$1 AND stats_public) OR ($2<>'' AND owner_id=$2))`, handle, owner).Scan(&id, &result.HistoryVisible)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	result.Rounds = []Round{}
	records, err := totals(ctx, tx, time.Time{}, allTimeEnd, "", id, &result)
	if err != nil {
		return result, err
	}
	result.Values = records[id].counts
	result.Ranks = map[string]int{}
	for metric := range metrics {
		value := result.Values[metric]
		if value == 0 {
			continue
		}
		rank := 1
		for _, other := range records {
			if other.counts[metric] > value {
				rank++
			}
		}
		result.Ranks[metric] = rank
	}
	if err = result.details(ctx, tx, id); err != nil {
		return result, err
	}
	if err = result.competitions(ctx, tx, id); err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// Keep individual submission dates out of problem records. The filtered daily list
// uses IDs into these records, including attempted but not yet solved problems.
func (s *Statistics) details(ctx context.Context, tx pgx.Tx, id string) error {
	args := pgx.NamedArgs{"owner": id, "languages": languageNames()}
	rows, err := tx.Query(ctx, base+`
 , mine AS (
 SELECT problem_id,(created_at AT TIME ZONE 'Asia/Tokyo')::date AS day,
 status='DONE' AND submission_full_score(result) AS full_score
 FROM runs WHERE owner_id=@owner
 ), per_day AS (
 SELECT problem_id,day,count(*) AS submitted,bool_or(full_score) AS ac,
 min(CASE WHEN bool_or(full_score) THEN day END) OVER (PARTITION BY problem_id) AS first_day
 FROM mine GROUP BY problem_id,day
 UNION ALL SELECT id,(published_at AT TIME ZONE 'Asia/Tokyo')::date,0,false,NULL FROM problems WHERE owner_id=@owner
 ), daily AS (
 SELECT day,sum(submitted)::int AS n,count(*) FILTER(WHERE ac) AS accepted,count(*) FILTER(WHERE first_day=day) AS firsts,
 count(*) FILTER(WHERE submitted=0) AS published,array_agg(problem_id::text ORDER BY problem_id) AS ids
 FROM per_day GROUP BY day
 )
 SELECT to_char(day,'YYYY-MM-DD'),n,accepted,firsts,published,ids FROM daily ORDER BY day`, args)
	if err != nil {
		return err
	}
	days, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Day])
	if err != nil {
		return err
	}
	for _, d := range days {
		if d.Submitted > 0 {
			s.Values["activeDays"]++
		}
		s.Values["bestDay"] = max(s.Values["bestDay"], d.Accepted)
	}
	if s.HistoryVisible {
		s.Activity = days
	}
	rows, err = tx.Query(ctx, base+`
 , mine AS (
 SELECT problem_id, array_agg(DISTINCT coalesce(@languages::jsonb ->> runtime,runtime))
 FILTER (WHERE status='DONE' AND submission_full_score(result)) AS languages
 FROM runs WHERE owner_id=@owner GROUP BY problem_id
 )
 SELECT d.id,d.published_draft->>'title',coalesce((d.published_draft->>'difficulty')::int,0),
 d.owner_id=@owner,coalesce(m.languages,'{}'::text[])
 FROM problem_drafts d LEFT JOIN mine m ON m.problem_id=d.id
 WHERE d.published_draft IS NOT NULL AND (d.owner_id=@owner OR m.problem_id IS NOT NULL)
 ORDER BY d.published_at DESC,d.id`, args)
	if err != nil {
		return err
	}
	s.Problems, err = pgx.CollectRows(rows, pgx.RowToStructByPos[ProblemRecord])
	if err != nil {
		return err
	}
	for _, p := range s.Problems {
		if !p.Published {
			s.Values["attempted"]++
		}
		if len(p.Languages) > 0 {
			s.Values["highest"] = max(s.Values["highest"], p.Level)
		}
	}
	var submissions int
	err = tx.QueryRow(ctx, base+` SELECT count(*) FROM runs WHERE author=$1`, id).Scan(&submissions)
	if err != nil {
		return err
	}
	s.Values["received"] = submissions
	var difficulty Difficulty
	err = tx.QueryRow(ctx, `WITH rated AS (
 SELECT (d.published_draft->>'difficulty')::int AS level,avg(v.difficulty) AS vote
 FROM problem_drafts d JOIN problem_difficulty_votes v ON v.problem_id=d.id AND v.owner_id<>d.owner_id
 JOIN user_profiles u ON u.owner_id=v.owner_id AND u.deleted_at IS NULL
 WHERE d.owner_id=$1 AND d.published_draft->>'difficulty' IS NOT NULL
 GROUP BY d.id HAVING count(*)>=3)
 SELECT count(*),avg(level)::float8,avg(vote)::float8,avg(abs(level-vote))::float8 FROM rated HAVING count(*)>=3`, id).Scan(&difficulty.Count, &difficulty.Set, &difficulty.Voted, &difficulty.Absolute)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err == nil {
		s.Difficulty = &difficulty
	}
	return err
}
