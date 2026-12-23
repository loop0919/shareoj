package problems

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// PublicErrorJudge is the part of ErrorJudge that readers see.
type PublicErrorJudge struct {
	Mode    string `json:"mode"`
	Epsilon string `json:"epsilon"`
}

// ProblemContest names the contest that published a problem at its end.
type ProblemContest struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type PublicProblem struct {
	EditorialHidden        bool       `json:"editorialHidden"`
	EditorialRevealAt      *time.Time `json:"editorialRevealAt,omitempty"`
	DifficultyDistribution []int64    `json:"difficultyDistribution,omitempty"`
	DifficultyAverage      *float64   `json:"difficultyAverage"`
	DifficultyVoteCount    int64      `json:"difficultyVoteCount"`
	Testers                []string   `json:"testers,omitempty"`
	Tags                   []string   `json:"tags,omitempty"`
	Difficulty             *int       `json:"difficulty"`
	SolverCount            int64      `json:"solverCount"`
	FavoriteCount          int64      `json:"favoriteCount"`
	HasSamples             bool       `json:"hasSamples"`
	Interactive            bool       `json:"interactive,omitempty"`
	Communication          bool       `json:"communication,omitempty"`
	RunTwice               bool       `json:"runTwice,omitempty"`
	SpecialJudge           bool       `json:"specialJudge,omitempty"`
	IgnoreCase             bool       `json:"ignoreCase,omitempty"`
	// ErrorJudge shows the error condition to readers without the margin the author keeps.
	ErrorJudge *PublicErrorJudge `json:"errorJudge,omitempty"`
	// Scoring is set for a partially scored problem (ADR 0025) and left out of lists.
	Scoring *ScoringSummary `json:"scoring,omitempty"`
	// Contest is the contest that set the problem, and is left out of lists.
	Contest       *ProblemContest `json:"contest,omitempty"`
	ID            string          `json:"id"`
	Title         string          `json:"title"`
	Markdown      string          `json:"markdown,omitempty"`
	Editorial     string          `json:"editorial,omitempty"`
	TimeLimitMS   string          `json:"timeLimitMs,omitempty"`
	MemoryLimitMB string          `json:"memoryLimitMb,omitempty"`
	Author        string          `json:"author"`
	PublishedAt   time.Time       `json:"publishedAt"`
}

// ListFilter narrows the public problem list. Empty fields match every problem.
type ListFilter struct {
	Author string
	Tag    string
	// Contest is ContestOnly or ContestExclude; a problem belongs to at most one contest, which published it at its end.
	Contest string
	// Sort is one of the Sort* constants; "" reads as SortNewest.
	Sort string
	// DifficultyMin and DifficultyMax bound the author-set difficulty; both 0 means no range, and a range drops unset ones.
	DifficultyMin int
	DifficultyMax int
	// Solved is SolvedOnly or UnsolvedOnly and needs Viewer.
	Solved string
	Viewer string
}

const (
	ContestOnly    = "only"
	ContestExclude = "exclude"
)

const (
	SortNewest         = "newest"
	SortOldest         = "oldest"
	SortSolversDesc    = "solvers-desc"
	SortSolversAsc     = "solvers-asc"
	SortFavoritesDesc  = "favorites-desc"
	SortDifficultyDesc = "difficulty-desc"
	SortDifficultyAsc  = "difficulty-asc"

	SolvedOnly   = "solved"
	UnsolvedOnly = "unsolved"
)

// listOrders maps each sort to its ORDER BY. The numbers are the SELECT columns of PublicList: 3 difficulty, 8 favorites,
// 9 solvers. Ties fall back to the newest first.
var listOrders = map[string]string{
	SortNewest:         `d.published_at DESC,d.id DESC`,
	SortOldest:         `d.published_at ASC,d.id ASC`,
	SortSolversDesc:    `9 DESC,d.published_at DESC,d.id DESC`,
	SortSolversAsc:     `9 ASC,d.published_at DESC,d.id DESC`,
	SortFavoritesDesc:  `8 DESC,d.published_at DESC,d.id DESC`,
	SortDifficultyDesc: `3 DESC NULLS LAST,d.published_at DESC,d.id DESC`,
	SortDifficultyAsc:  `3 ASC NULLS LAST,d.published_at DESC,d.id DESC`,
}

// ValidSort reports whether sort names an order; the empty string is the initial one.
func ValidSort(sort string) bool {
	_, ok := listOrders[sort]
	return ok || sort == ""
}

func (s *Store) Publish(ctx context.Context, owner, id string, version int64, publish bool) (Problem, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Problem{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var author, published bool
	if err = tx.QueryRow(ctx, `SELECT owner_id=$2,published_draft IS NOT NULL FROM problem_drafts WHERE id=$1 AND can_manage_problem(id,$2) FOR UPDATE`, id, owner).Scan(&author, &published); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrNotFound
		}
		return Problem{}, err
	}
	// Testers may take a published problem down; publishing and reservations stay with the author.
	if !author && (publish || !published) {
		return Problem{}, ErrNotFound
	}
	var reserved bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=$1 AND NOT c.released)`, id).Scan(&reserved); err != nil {
		return Problem{}, err
	}
	if reserved {
		return Problem{}, ErrContestLocked
	}
	query := `UPDATE problem_drafts SET scheduled_at=NULL,scheduled_draft=NULL,scheduled_version=NULL,published_draft=NULL,published_version=0,published_at=NULL,version=version+1 WHERE can_manage_problem(id,$1) AND id=$2 AND version=$3 RETURNING ` + problemColumns
	if publish {
		query = `UPDATE problem_drafts SET published_draft=draft,published_version=version+1,published_at=COALESCE(published_at,clock_timestamp()),version=version+1 WHERE can_manage_problem(id,$1) AND id=$2 AND version=$3 RETURNING ` + problemColumns
	}
	p, err := scan(tx.QueryRow(ctx, query, owner, id, version))
	if errors.Is(err, ErrNotFound) {
		return p, ErrConflict
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	return p, err
}

// Public problems count both ACs and full scores (ADR 0059).
const acceptedRun = `s.status='DONE' AND (COALESCE(s.result->>'verdict'='AC',false) OR submission_full_score(s.result))
 AND NOT COALESCE((s.job->>'easyTest')::boolean,false)
 AND NOT COALESCE((s.job->>'generate')::boolean,false)
 AND NOT COALESCE((s.job->>'validate')::boolean,false)`

// An accepted run counts outside a contest unless it ran a private draft, and in a contest when the contest makes it
// count. The queries below keep the two apart instead of joining them with OR, so that each is read from its partial
// index in 058_partial_ac.sql without the job and the result. Those predicates repeat these conditions word for
// word: change both together, or the planner silently goes back to reading every run.
// TestSolverQueriesUseTheirIndexesPostgres fails when a query here stops being served by those indexes.
// PlainAcceptedRun is exported for the solved marks of a contest's problems; like the others it names the run s.
const (
	PlainAcceptedRun = acceptedRun + `
 AND s.contest_id IS NULL AND NOT COALESCE((s.job->>'privateDraft')::boolean,true)`
	contestAcceptedRun = acceptedRun + `
 AND s.contest_id IS NOT NULL`
)

// The solvers of problem d are the owners of accepted runs visible on the public problem page.
const publicSolverCount = `(SELECT count(*) FROM (SELECT s.owner_id FROM submissions s WHERE s.problem_id=d.id AND ` + PlainAcceptedRun + `
 UNION SELECT s.owner_id FROM submissions s WHERE s.problem_id=d.id AND ` + contestAcceptedRun + `
  AND EXISTS(SELECT 1 FROM contests c WHERE c.id=s.contest_id AND contest_submission_public(c,s.created_at))) solvers)`

// ownSolved reports whether owner, a placeholder, solved problem d. The viewer's own solved marks ignore the freeze
// (ADR 0023), so contest runs count from the end.
func ownSolved(owner string) string {
	return `(EXISTS (SELECT 1 FROM submissions s WHERE s.problem_id=d.id AND s.owner_id=` + owner + ` AND ` + PlainAcceptedRun + `)
 OR EXISTS (SELECT 1 FROM submissions s WHERE s.problem_id=d.id AND s.owner_id=` + owner + ` AND ` + contestAcceptedRun + `
  AND EXISTS(SELECT 1 FROM contests c WHERE c.id=s.contest_id AND s.created_at>=c.starts_at AND c.ends_at<=statement_timestamp())))`
}

// publicGetQuery reads the problem $1 for PublicGet as the viewer $2 sees it. A problem belongs to at most one contest,
// and is public only once that contest has ended. A hidden contest is not named.
const publicGetQuery = `SELECT d.id,CASE WHEN can_manage_problem(d.id,$2) THEN d.published_draft WHEN statement_timestamp()<featured_reveal_at(d.id) THEN d.published_draft-ARRAY['editorial','tags'] WHEN problem_tags_hidden(d.id) THEN d.published_draft-'tags' ELSE d.published_draft END,u.handle,d.published_at,featured_reveal_at(d.id),COALESCE(statement_timestamp()<featured_reveal_at(d.id),false),(SELECT count(*) FROM problem_favorites f WHERE f.problem_id=d.id),` + publicSolverCount + `,(SELECT avg(difficulty)::float8 FROM problem_difficulty_votes WHERE problem_id=d.id),(SELECT count(*) FROM problem_difficulty_votes WHERE problem_id=d.id),ARRAY(SELECT (SELECT count(*) FROM problem_difficulty_votes WHERE problem_id=d.id AND difficulty=level) FROM generate_series(1,10) level ORDER BY level),c.id,c.title FROM problem_drafts d JOIN user_profiles u ON u.owner_id=d.owner_id LEFT JOIN contest_problems cp ON cp.problem_id=d.id LEFT JOIN contests c ON c.id=cp.contest_id AND c.hidden_at IS NULL WHERE d.id=$1 AND d.published_draft IS NOT NULL`

// PublicGet keeps editorialHidden as the public embargo, but the author and testers still receive the editorial.
// Tags hint at the solution, so they are also hidden while a 定期便 round features the problem.
func (s *Store) PublicGet(ctx context.Context, id, viewer string) (PublicProblem, error) {
	var p PublicProblem
	var data []byte
	var contestID, contestTitle *string
	err := s.pool.QueryRow(ctx, publicGetQuery, id, viewer).Scan(&p.ID, &data, &p.Author, &p.PublishedAt, &p.EditorialRevealAt, &p.EditorialHidden, &p.FavoriteCount, &p.SolverCount, &p.DifficultyAverage, &p.DifficultyVoteCount, &p.DifficultyDistribution, &contestID, &contestTitle)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return p, ErrNotFound
		}
		return p, err
	}
	if contestID != nil && contestTitle != nil {
		p.Contest = &ProblemContest{ID: *contestID, Title: *contestTitle}
	}
	var d Draft
	if err = json.Unmarshal(data, &d); err != nil {
		return p, err
	}
	p.SetStatement(d)
	p.Editorial = d.Editorial
	p.Tags = d.Tags
	p.Testers, err = s.Testers(ctx, id)
	return p, err
}

// SetStatement sets, from the draft, the fields that the problem page and a contest problem page both show to whoever
// can open them. The editorial and the tags are left to the caller because the two pages hide them differently: the
// problem page hides them by viewer and during a 定期便 round, while a contest problem page shows the editorial only
// after the end or to the contest's setters and the problem's author and testers, hides it until the 定期便 reveal,
// and never shows the tags (ADR 0018).
func (p *PublicProblem) SetStatement(d Draft) {
	p.Title = d.Title
	p.Difficulty = d.Difficulty
	p.Markdown = d.Markdown
	p.TimeLimitMS = d.TimeLimitMS
	p.MemoryLimitMB = d.MemoryLimitMB
	p.SpecialJudge = d.Checker != nil
	p.Interactive = d.Interactor != nil
	p.Communication = d.communication()
	p.RunTwice = d.RunTwice != nil
	p.IgnoreCase = d.IgnoreCase
	p.ErrorJudge = nil
	if d.ErrorJudge != nil {
		p.ErrorJudge = &PublicErrorJudge{Mode: d.ErrorJudge.Mode, Epsilon: d.ErrorJudge.Epsilon}
	}
	p.HasSamples = d.HasSamples()
	p.Scoring = d.PublicScoring()
}

// publicFilter is the condition that PublicList and PublicCount share. A tag matches only while the problem's tags are
// public.
func publicFilter(filter ListFilter) (string, []any) {
	where := ` WHERE d.published_draft IS NOT NULL AND ($1='' OR u.handle=$1)`
	args := []any{filter.Author}
	if filter.Tag != "" {
		args = append(args, filter.Tag)
		where += fmt.Sprintf(` AND d.published_draft->'tags' @> jsonb_build_array($%d::text) AND NOT problem_tags_hidden(d.id)`, len(args))
	}
	if filter.DifficultyMin > 0 {
		args = append(args, filter.DifficultyMin, filter.DifficultyMax)
		where += fmt.Sprintf(` AND (d.published_draft->>'difficulty')::integer BETWEEN $%d AND $%d`, len(args)-1, len(args))
	}
	if filter.Solved != "" {
		args = append(args, filter.Viewer)
		// The same runs as SolvedProblems, so the filter agrees with the rows the list marks as solved.
		solved := ownSolved(`$` + strconv.Itoa(len(args)))
		if filter.Solved == UnsolvedOnly {
			solved = `NOT ` + solved
		}
		where += ` AND ` + solved
	}
	switch filter.Contest {
	case ContestOnly:
		where += ` AND EXISTS (SELECT 1 FROM contest_problems cp WHERE cp.problem_id=d.id)`
	case ContestExclude:
		where += ` AND NOT EXISTS (SELECT 1 FROM contest_problems cp WHERE cp.problem_id=d.id)`
	}
	return where, args
}

// publicCountQuery is the statement of PublicCount and its arguments.
func publicCountQuery(filter ListFilter) (string, []any) {
	where, args := publicFilter(filter)
	return `SELECT count(*) FROM problem_drafts d JOIN user_profiles u ON u.owner_id=d.owner_id` + where, args
}

// PublicCount counts every public problem that PublicList can return for the filter.
func (s *Store) PublicCount(ctx context.Context, filter ListFilter) (int, error) {
	query, args := publicCountQuery(filter)
	var n int
	err := s.pool.QueryRow(ctx, query, args...).Scan(&n)
	return n, err
}

// publicListQuery is the statement of PublicList and its arguments.
func publicListQuery(cursor *Cursor, offset, limit int, filter ListFilter) (string, []any) {
	where, args := publicFilter(filter)
	query := `SELECT d.id,d.published_draft->>'title',(d.published_draft->>'difficulty')::integer,d.published_draft->>'timeLimitMs',d.published_draft->>'memoryLimitMb',u.handle,d.published_at,(SELECT count(*) FROM problem_favorites f WHERE f.problem_id=d.id),` + publicSolverCount + `,(SELECT avg(difficulty)::float8 FROM problem_difficulty_votes WHERE problem_id=d.id),(SELECT count(*) FROM problem_difficulty_votes WHERE problem_id=d.id),CASE WHEN problem_tags_hidden(d.id) THEN '[]' ELSE COALESCE(d.published_draft->'tags','[]') END FROM problem_drafts d JOIN user_profiles u ON u.owner_id=d.owner_id` + where
	if cursor != nil {
		args = append(args, cursor.UpdatedAt, cursor.ID)
		query += fmt.Sprintf(` AND (d.published_at,d.id)<($%d,$%d::uuid)`, len(args)-1, len(args))
	}
	order, ok := listOrders[filter.Sort]
	if !ok {
		order = listOrders[SortNewest]
	}
	args = append(args, limit+1, offset)
	return query + fmt.Sprintf(` ORDER BY %s LIMIT $%d OFFSET $%d`, order, len(args)-1, len(args)), args
}

// PublicList returns at most limit+1 problems, newest first unless the filter sorts otherwise, after the cursor or the first offset problems.
func (s *Store) PublicList(ctx context.Context, cursor *Cursor, offset, limit int, filter ListFilter) ([]PublicProblem, error) {
	query, args := publicListQuery(cursor, offset, limit, filter)
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PublicProblem, error) {
		var p PublicProblem
		err := row.Scan(&p.ID, &p.Title, &p.Difficulty, &p.TimeLimitMS, &p.MemoryLimitMB, &p.Author, &p.PublishedAt, &p.FavoriteCount, &p.SolverCount, &p.DifficultyAverage, &p.DifficultyVoteCount, &p.Tags)
		return p, err
	})
}

// solvedProblemsQuery is the statement of SolvedProblems for the owner $1.
var solvedProblemsQuery = `SELECT d.id::text FROM problem_drafts d WHERE d.published_draft IS NOT NULL AND ` + ownSolved(`$1`)

// SolvedProblems returns all publicly solved problem IDs, beyond the recent submission history.
func (s *Store) SolvedProblems(ctx context.Context, owner string) ([]string, error) {
	rows, err := s.pool.Query(ctx, solvedProblemsQuery, owner)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// HasSamples reports whether sample validation has any cases to run.
func (d Draft) HasSamples() bool {
	for _, c := range d.TestCases {
		if c.IsSample {
			return true
		}
	}
	return false
}
