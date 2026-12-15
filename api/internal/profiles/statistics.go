package profiles

import (
	"context"
	_ "embed"
	"errors"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"judge/api/internal/submissions"
)

type Visibility struct {
	Public   bool `json:"public"`
	Activity bool `json:"activity"`
	Named    bool `json:"named"`
}

func (s *Store) Visibility(ctx context.Context, owner string, change *Visibility) (Visibility, error) {
	var v Visibility
	var row pgx.Row
	if change == nil {
		row = s.pool.QueryRow(ctx, "SELECT stats_public,activity_public,rank_named FROM user_profiles WHERE owner_id=$1 AND deleted_at IS NULL", owner)
	} else {
		row = s.pool.QueryRow(ctx, `UPDATE user_profiles SET stats_public=$2,activity_public=$2 AND $3,rank_named=$2 AND $4
 WHERE owner_id=$1 AND deleted_at IS NULL RETURNING stats_public,activity_public,rank_named`, owner, change.Public, change.Activity, change.Named)
	}
	err := row.Scan(&v.Public, &v.Activity, &v.Named)
	return v, err
}

// Use the same eligible runs for totals, daily detail and lists. NOT MATERIALIZED lets
// each query push its filter down to submissions (in particular the partial AC index).
const base = `WITH active AS (
 SELECT owner_id,handle,rank_named FROM user_profiles WHERE deleted_at IS NULL
), problems AS (
 SELECT d.id,d.owner_id,d.published_at FROM problem_drafts d JOIN active a USING(owner_id)
 WHERE d.published_draft IS NOT NULL
), runs AS NOT MATERIALIZED (
 SELECT s.owner_id,s.problem_id,s.runtime,s.created_at,s.status,s.result,s.contest_id,p.owner_id AS author,
 s.status='DONE' AND (COALESCE(s.result->>'verdict'='AC',false) OR submission_full_score(s.result)) AS solved
 FROM submissions s JOIN problems p ON p.id=s.problem_id JOIN active u ON u.owner_id=s.owner_id
 LEFT JOIN contests c ON c.id=s.contest_id
 WHERE NOT COALESCE((s.job->>'easyTest')::boolean,false)
 AND NOT COALESCE((s.job->>'generate')::boolean,false)
 AND NOT COALESCE((s.job->>'validate')::boolean,false)
 AND (s.contest_id IS NOT NULL OR NOT COALESCE((s.job->>'privateDraft')::boolean,true))
 AND (s.contest_id IS NULL OR (c.hidden_at IS NULL AND contest_results_final(c) AND s.created_at>=c.starts_at))
 AND s.owner_id<>p.owner_id AND NOT EXISTS(SELECT 1 FROM problem_testers t WHERE t.owner_id=s.owner_id AND t.problem_id=p.id)
)`

//go:embed rankings.sql
var rankingSQL string

//go:embed featured.sql
var featuredSQL string

var japan = time.FixedZone("JST", 9*3600)

// The value says whether the metric also supports calendar years and months.
var metrics = map[string]bool{
	"solved": true, "languages": true, "acDays": true, "longest": false,
	"published": true, "tested": true, "favorites": false, "solvers": false, "people": false,
	"rounds": true, "easy": true, "hard": true, "both": true, "roundLongest": false, "new": true,
}

var ErrRanking = errors.New("invalid ranking")

type RankEntry struct {
	Handle string `json:"handle" doc:"匿名の場合は空文字。"`
	Value  int    `json:"value"`
	Rank   int    `json:"rank"`
}

type Ranking struct {
	Items []RankEntry `json:"items"`
	Total int         `json:"total"`
}

type record struct {
	handle string
	counts map[string]int
}

type table map[string]record

var allTimeEnd = time.Date(9999, 12, 31, 0, 0, 0, 0, japan)

func (s *Store) Ranking(ctx context.Context, metric, period string, offset int) (Ranking, error) {
	dated, ok := metrics[metric]
	if !ok || (period != "" && !dated) {
		return Ranking{}, ErrRanking
	}
	start, end := time.Time{}, allTimeEnd
	if period != "" {
		layout, years, months := "2006", 1, 0
		if len(period) == 7 {
			layout, years, months = "2006-01", 0, 1
		}
		var err error
		start, err = time.ParseInLocation(layout, period, japan)
		if err != nil || start.Year() < 1 || start.Year() > 9998 {
			return Ranking{}, ErrRanking
		}
		end = start.AddDate(years, months, 0)
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Ranking{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := totals(ctx, tx, start, end, metric, "", nil)
	if err != nil {
		return Ranking{}, err
	}
	items := []RankEntry{}
	for _, r := range rows {
		if n := r.counts[metric]; n > 0 {
			items = append(items, RankEntry{Handle: r.handle, Value: n})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Value == items[j].Value {
			return items[i].Handle < items[j].Handle
		}
		return items[i].Value > items[j].Value
	})
	for i := range items {
		items[i].Rank = i + 1
		if i > 0 && items[i-1].Value == items[i].Value {
			items[i].Rank = items[i-1].Rank
		}
	}
	return Ranking{Items: items[min(offset, len(items)):min(offset+50, len(items))], Total: len(items)}, tx.Commit(ctx)
}

func languageNames() map[string]string {
	names := map[string]string{}
	for _, l := range submissions.Languages() {
		ids, _ := submissions.LanguageRuntimeIDs(l.Key)
		for _, id := range submissions.StoredRuntimeIDs(ids) {
			names[id] = l.Label
		}
	}
	return names
}

func totals(ctx context.Context, tx pgx.Tx, start, end time.Time, metric, owner string, details *Statistics) (table, error) {
	args := pgx.NamedArgs{"start": start, "end": end, "languages": languageNames()}
	// The profile needs both groups. A ranking reads only its own group.
	featured := metric == "rounds" || metric == "roundLongest" || metric == "easy" || metric == "hard" || metric == "both" || metric == "new"
	query := base + rankingSQL
	if featured {
		query = `SELECT owner_id,CASE WHEN rank_named THEN handle ELSE '' END,'{}'::jsonb FROM user_profiles WHERE deleted_at IS NULL`
	}
	rows, err := tx.Query(ctx, query, args)
	if err != nil {
		return nil, err
	}
	result := table{}
	var id, handle string
	var counts map[string]int
	_, err = pgx.ForEachRow(rows, []any{&id, &handle, &counts}, func() error {
		result[id] = record{handle, counts}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !featured && details == nil {
		return result, nil
	}
	rows, err = tx.Query(ctx, base+featuredSQL, args)
	if err != nil {
		return nil, err
	}
	err = result.featured(rows, owner, details)
	return result, err
}

type Slot struct {
	ID     string `json:"id"`
	Result string `json:"result"`
}

type Round struct {
	At   time.Time `json:"at"`
	Easy Slot      `json:"easy"`
	Hard Slot      `json:"hard"`
}

func (t table) featured(rows pgx.Rows, owner string, details *Statistics) error {
	defer rows.Close()
	var round Round
	var number int
	last := map[string]int{}
	type participation struct{ easy, hard, staff bool }
	people := map[string]participation{}
	finish := func() {
		if round.At.IsZero() {
			return
		}
		number++
		if details != nil {
			details.Rounds = append(details.Rounds, round)
		}
		for id, p := range people {
			c := t[id].counts
			if c == nil {
				continue
			}
			c["rounds"]++
			if last[id] != number-1 {
				c["roundCurrent"] = 0
			}
			c["roundCurrent"]++
			c["roundLongest"] = max(c["roundLongest"], c["roundCurrent"])
			last[id] = number
			if !p.staff {
				if p.easy {
					c["easy"]++
				}
				if p.hard {
					c["hard"]++
				}
				if p.easy && p.hard {
					c["both"]++
				}
			}
		}
		clear(people)
	}
	for rows.Next() {
		var at time.Time
		var slot, kind, problem, author, id string
		var outcome int
		if err := rows.Scan(&at, &slot, &kind, &problem, &author, &id, &outcome); err != nil {
			return err
		}
		if !round.At.Equal(at) {
			finish()
			round = Round{At: at}
		}
		cell := &round.Easy
		if slot == "hard" {
			cell = &round.Hard
		}
		cell.ID = problem
		if id == "" {
			continue
		}
		if id == owner {
			cell.Result = []string{"", "wrong", "partial", "ac", "staff"}[outcome]
		}
		p := people[id]
		switch outcome {
		case 4:
			p.staff = true
			if id == author && t[id].counts != nil {
				t[id].counts[kind]++
			}
		case 3:
			if slot == "easy" {
				p.easy = true
			} else {
				p.hard = true
			}
		}
		people[id] = p
	}
	if err := rows.Err(); err != nil {
		return err
	}
	finish()
	if last[owner] != number && t[owner].counts != nil {
		t[owner].counts["roundCurrent"] = 0
	}
	return nil
}
