package problems

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

type Favorite struct {
	Favorited bool  `json:"favorited"`
	Count     int64 `json:"favoriteCount"`
}

type FavoriteProblem struct {
	ID         string           `json:"id"`
	Title      string           `json:"title"`
	Author     string           `json:"author"`
	Difficulty *int             `json:"difficulty"`
	Solved     bool             `json:"solved"`
	Contest    *FavoriteContest `json:"contest,omitempty"`
}

type FavoriteContest struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Position int    `json:"position"`
}

// Use the same access check for the list and the button. A contest supplies the
// snapshot and link only while the problem has no public page. $1 is the viewer.
const favoriteContestJoin = `
 LEFT JOIN contest_problems cp ON cp.problem_id=d.id AND d.published_draft IS NULL
 LEFT JOIN contests c ON c.id=cp.contest_id AND c.hidden_at IS NULL
  AND (statement_timestamp()>=c.starts_at OR contest_problem_access(c.id,cp.problem_id,$1))`

const favoriteVisible = `(d.published_draft IS NOT NULL OR c.id IS NOT NULL)`

func (s *Store) Favorites(ctx context.Context, owner string, offset, limit int) ([]FavoriteProblem, error) {
	rows, err := s.pool.Query(ctx, `SELECT d.id,COALESCE(d.published_draft,cp.draft)->>'title',u.handle,
 (d.published_draft->>'difficulty')::integer,d.published_draft IS NOT NULL AND `+ownSolved("$1")+`,
 c.id,c.title,cp.position
 FROM problem_favorites f JOIN problem_drafts d ON d.id=f.problem_id JOIN user_profiles u ON u.owner_id=d.owner_id`+favoriteContestJoin+`
 WHERE f.owner_id=$1 AND `+favoriteVisible+`
 ORDER BY COALESCE(d.published_at,c.starts_at) DESC,d.id DESC OFFSET $2 LIMIT $3`, owner, offset, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (FavoriteProblem, error) {
		var p FavoriteProblem
		var id, title *string
		var position *int
		err := row.Scan(&p.ID, &p.Title, &p.Author, &p.Difficulty, &p.Solved, &id, &title, &position)
		if err == nil && id != nil {
			p.Contest = &FavoriteContest{ID: *id, Title: *title, Position: *position}
		}
		return p, err
	})
}

// Favorite reads or sets this user's favorite. Lock the public problem until
// commit so unpublishing/deletion cannot race with a new favorite.
// A contest problem is not published until the end, so whoever may open it in the contest may favorite it (ADR 0040).
// Nobody may open it in a hidden contest.
func (s *Store) Favorite(ctx context.Context, owner, id string, value *bool) (Favorite, error) {
	var result Favorite
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var found string
	err = tx.QueryRow(ctx, `SELECT d.id FROM problem_drafts d`+favoriteContestJoin+`
 WHERE d.id=$2 AND `+favoriteVisible+` FOR SHARE OF d`, owner, id).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}
	if value != nil {
		if *value {
			_, err = tx.Exec(ctx, `INSERT INTO problem_favorites (problem_id,owner_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, id, owner)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM problem_favorites WHERE problem_id=$1 AND owner_id=$2`, id, owner)
		}
		if err != nil {
			return result, err
		}
	}
	err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM problem_favorites WHERE problem_id=$1 AND owner_id=$2),(SELECT count(*) FROM problem_favorites WHERE problem_id=$1)`, id, owner).Scan(&result.Favorited, &result.Count)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}
