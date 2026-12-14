package profiles

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"judge/api/internal/contests"
)

type Competition struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	StartsAt     time.Time `json:"startsAt"`
	Rank         int       `json:"rank"`
	Participants int       `json:"participants"`
	Score        string    `json:"score"`
	Solved       int       `json:"solved"`
	Problems     int       `json:"problems"`
}

// Read all tournaments in one pass. Keep the official standings' team, partial score
// and penalty rules in RankRows. Entrants with no attempts count toward the field.
func (s *Statistics) competitions(ctx context.Context, tx pgx.Tx, owner string) error {
	var hosted int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM contests c WHERE owner_id=$1 AND hidden_at IS NULL AND contest_results_final(c)`, owner).Scan(&hosted); err != nil {
		return err
	}
	s.Values["hosted"] = hosted
	s.Contests = []Competition{}
	rows, err := tx.Query(ctx, `WITH mine AS (
 SELECT c.id,c.title,c.starts_at,c.ends_at,c.penalty_minutes,coalesce(me.team_id::text,me.owner_id) AS entry,
 (SELECT count(*) FROM contest_problems WHERE contest_id=c.id) AS problems
 FROM contests c JOIN contest_participants me ON me.contest_id=c.id
 WHERE me.owner_id=$1 AND c.hidden_at IS NULL AND contest_results_final(c) AND contest_competitor(c,$1)
 ), entrants AS (
 SELECT p.contest_id,p.owner_id,coalesce(p.team_id::text,p.owner_id) AS entry
 FROM contest_participants p JOIN contests c ON c.id=p.contest_id JOIN mine m ON m.id=c.id
 WHERE contest_competitor(c,p.owner_id)
 )
 SELECT m.id,m.title,m.starts_at,m.penalty_minutes,m.problems,m.entry,e.entry,
 coalesce(s.problem_id::text,''),coalesce(s.result->>'verdict',''),coalesce(cp.points,0),
 CASE WHEN jsonb_typeof(s.result->'scoring'->'groups')='array' THEN ARRAY(
 SELECT (g->>'score')::bigint FROM jsonb_array_elements(s.result->'scoring'->'groups') WITH ORDINALITY x(g,i) ORDER BY i) END,
 coalesce(s.created_at,m.starts_at)
 FROM mine m JOIN entrants e ON e.contest_id=m.id
 LEFT JOIN submissions s ON s.owner_id=e.owner_id AND s.contest_id=m.id AND s.created_at>=m.starts_at AND s.created_at<m.ends_at
 AND NOT COALESCE((s.job->>'easyTest')::boolean,false)
 LEFT JOIN contest_problems cp ON cp.contest_id=m.id AND cp.problem_id=s.problem_id
 ORDER BY m.starts_at DESC,m.id,s.created_at,s.id`, owner)
	if err != nil {
		return err
	}
	defer rows.Close()
	var current Competition
	var entries []contests.Standing
	var attempts []contests.Attempt
	var penalty int
	var self string
	finish := func() {
		if current.ID == "" {
			return
		}
		table := contests.RankRows(entries, attempts, current.StartsAt, penalty, time.Time{})
		for _, row := range table {
			if row.Handle != self || len(row.Problems) == 0 {
				continue
			}
			current.Rank, current.Participants, current.Score = row.Rank, len(table), row.ScoreText
			for _, cell := range row.Problems {
				if cell.AcceptedAt != nil {
					current.Solved++
				}
			}
			s.Contests = append(s.Contests, current)
			s.Values["competitions"]++
			s.Values["contestSolved"] += current.Solved
			if current.Solved == current.Problems {
				s.Values["complete"]++
			}
		}
	}
	for rows.Next() {
		var c Competition
		var a contests.Attempt
		var minutes int
		var mine string
		if err := rows.Scan(&c.ID, &c.Title, &c.StartsAt, &minutes, &c.Problems, &mine, &a.Handle, &a.ProblemID, &a.Verdict, &a.Points, &a.Groups, &a.CreatedAt); err != nil {
			return err
		}
		if c.ID != current.ID {
			finish()
			current, penalty, self = c, minutes, mine
			entries, attempts = nil, nil
		}
		if a.ProblemID == "" {
			entries = append(entries, contests.Standing{Handle: a.Handle})
		} else {
			attempts = append(attempts, a)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	finish()
	return nil
}
