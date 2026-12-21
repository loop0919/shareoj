package contests

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type WatchSubmission struct {
	Author       string `json:"author"`
	ProblemIndex int    `json:"problemIndex"`
	Verdict      string `json:"verdict"`
}

// Watch returns only official attempts for the broadcast. Even staff see the public
// freeze here. The regular staff list also includes tests and practice submissions.
func (s *Store) Watch(ctx context.Context, id, viewer string, onsite bool) ([]WatchSubmission, error) {
	var staff bool
	err := s.Pool.QueryRow(ctx, `SELECT contest_staff(id,$2) FROM contests WHERE id=$1 AND hidden_at IS NULL`, id, viewer).Scan(&staff)
	if err != nil {
		return nil, err
	}
	if !staff {
		return nil, pgx.ErrNoRows
	}
	rows, err := s.Pool.Query(ctx, `SELECT u.handle,cp.position,CASE WHEN s.status='DONE' THEN COALESCE(s.result->>'verdict','WJ') ELSE 'WJ' END
 FROM submissions s JOIN contests c ON c.id=s.contest_id
 JOIN contest_problems cp ON cp.contest_id=c.id AND cp.problem_id=s.problem_id
 JOIN contest_participants p ON p.contest_id=c.id AND p.owner_id=s.owner_id
 JOIN user_profiles u ON u.owner_id=p.owner_id
 WHERE c.id=$1 AND s.created_at>=c.starts_at
 AND s.created_at<CASE WHEN c.freeze_minutes IS NULL OR contest_results_final(c) THEN c.ends_at ELSE contest_freeze_at(c) END
 AND contest_competitor(c,p.owner_id) AND (NOT $2 OR contest_onsite(c,p.owner_id))
 AND NOT EXISTS(SELECT 1 FROM account_suspensions x WHERE x.owner_id=s.owner_id AND x.lifted_at IS NULL)
 AND NOT COALESCE((s.job->>'easyTest')::boolean,false)
 AND NOT COALESCE((s.job->>'generate')::boolean,false)
 AND NOT COALESCE((s.job->>'validate')::boolean,false)
 ORDER BY s.created_at DESC,s.id DESC LIMIT 20`, id, onsite)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[WatchSubmission])
}
