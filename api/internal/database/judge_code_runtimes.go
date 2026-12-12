package database

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// JudgeCodeUse is one judge code of a problem that names a runtime: before a runtime is replaced by a newer version,
// these are the problems whose judge codes have to move with it.
type JudgeCodeUse struct {
	Runtime   string `json:"runtime"`
	ProblemID string `json:"problemId"`
	Copy      string `json:"copy"` // draft, published, scheduled or contest
	ContestID string `json:"contestId,omitempty"`
	Code      string `json:"code"` // checker, interactor, runTwice, aggregator, validation, input or output
}

// Keep both reports on the same paths. The inventory query never returns source text.
const judgeCodeUses = `WITH copies(problem_id, copy, contest_id, draft) AS (
    SELECT id, 'draft', NULL::uuid, draft FROM problem_drafts
    UNION ALL SELECT id, 'published', NULL, published_draft FROM problem_drafts WHERE published_draft IS NOT NULL
    UNION ALL SELECT id, 'scheduled', NULL, scheduled_draft FROM problem_drafts WHERE scheduled_draft IS NOT NULL
    UNION ALL SELECT problem_id, 'contest', contest_id, draft FROM contest_problems
)
SELECT code.body->>'runtime', c.problem_id::text, c.copy, COALESCE(c.contest_id::text,''), code.name`

const judgeCodeRows = `
FROM copies c CROSS JOIN LATERAL (VALUES
    ('checker', c.draft->'checker'),
    ('interactor', c.draft->'interactor'),
    ('runTwice', c.draft->'runTwice'),
    ('aggregator', c.draft #> '{scoring,aggregator}'),
    ('validation', c.draft #> '{generators,validation}'),
    ('input', c.draft #> '{generators,input}'),
    ('output', c.draft #> '{generators,output}')
) AS code(name, body)
WHERE code.body->>'runtime' <> '' AND (cardinality($1::text[]) = 0 OR code.body->>'runtime' = ANY($1::text[]))
ORDER BY 1, c.problem_id, c.copy, c.contest_id, code.name`

func readJudgeCodes(ctx context.Context, pool *pgxpool.Pool, runtimes []string, withSource bool, visit func(JudgeCodeUse, string) error) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	column := ", ''"
	if withSource {
		column = ", COALESCE(code.body->>'source','')"
	}
	rows, err := tx.Query(ctx, judgeCodeUses+column+judgeCodeRows, runtimes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var use JudgeCodeUse
		var source string
		if err = rows.Scan(&use.Runtime, &use.ProblemID, &use.Copy, &use.ContestID, &use.Code, &source); err != nil {
			return err
		}
		if err = visit(use, source); err != nil {
			return err
		}
	}
	return rows.Err()
}

func JudgeCodeRuntimes(ctx context.Context, pool *pgxpool.Pool, runtimes []string) ([]JudgeCodeUse, error) {
	if runtimes == nil {
		runtimes = []string{}
	}
	uses := []JudgeCodeUse{}
	err := readJudgeCodes(ctx, pool, runtimes, false, func(use JudgeCodeUse, _ string) error {
		uses = append(uses, use)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return uses, nil
}

type JudgeCodeSource struct {
	Runtime string         `json:"runtime"`
	SHA256  string         `json:"sha256"`
	Source  string         `json:"source"`
	Uses    []JudgeCodeUse `json:"uses"`
}

var (
	ErrNoRuntimes               = errors.New("name at least one runtime")
	ErrJudgeCodeSourcesTooLarge = errors.New("judge code sources exceed 5 MiB; name fewer runtimes")
	ErrUnknownActor             = errors.New("unknown actor handle")
)

func JudgeCodeSources(ctx context.Context, pool *pgxpool.Pool, runtimes []string) ([]JudgeCodeSource, error) {
	if len(runtimes) == 0 {
		return nil, ErrNoRuntimes
	}
	result := []JudgeCodeSource{}
	index := map[[2]string]int{}
	total := 0
	err := readJudgeCodes(ctx, pool, runtimes, true, func(use JudgeCodeUse, source string) error {
		key := [2]string{use.Runtime, source}
		i, ok := index[key]
		if !ok {
			total += len(source)
			if total > 5<<20 {
				return ErrJudgeCodeSourcesTooLarge
			}
			i = len(result)
			index[key] = i
			result = append(result, JudgeCodeSource{Runtime: use.Runtime, Source: source, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source)))})
		}
		result[i].Uses = append(result[i].Uses, use)
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(result, func(a, b JudgeCodeSource) int {
		if a.Runtime != b.Runtime {
			return strings.Compare(a.Runtime, b.Runtime)
		}
		return strings.Compare(a.SHA256, b.SHA256)
	})
	return result, nil
}

// NotifyRuntimeReplacement is only called for failures, never for a successful translation.
func NotifyRuntimeReplacement(ctx context.Context, pool *pgxpool.Pool, actorHandle string, problemIDs []string) (int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var actor string
	err = tx.QueryRow(ctx, `SELECT owner_id FROM user_profiles WHERE handle=$1`, actorHandle).Scan(&actor)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrUnknownActor
	}
	if err != nil {
		return 0, err
	}
	cmd, err := tx.Exec(ctx, `WITH targets AS (
        SELECT id,owner_id FROM problem_drafts WHERE id=ANY($1::uuid[])
    ), candidates(problem_id,owner_id) AS (
        SELECT id,owner_id FROM targets
        UNION SELECT problem_id,t.owner_id FROM problem_testers t JOIN targets p ON p.id=t.problem_id
        UNION SELECT cp.problem_id,c.owner_id FROM contest_problems cp JOIN targets p ON p.id=cp.problem_id JOIN contests c ON c.id=cp.contest_id
        UNION SELECT cp.problem_id,s.owner_id FROM contest_problems cp JOIN targets p ON p.id=cp.problem_id JOIN contest_setters s ON s.contest_id=cp.contest_id
    )
    INSERT INTO notifications(owner_id,problem_id,actor_id,kind)
    SELECT owner_id,problem_id,$2,'runtime_replacement' FROM candidates
    WHERE owner_id<>$2 AND can_manage_problem(problem_id,owner_id)`, problemIDs, actor)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(ctx); err != nil {
		return 0, err
	}
	return int(cmd.RowsAffected()), nil
}
