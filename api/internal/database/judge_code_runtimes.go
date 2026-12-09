package database

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// JudgeCodeUse is one judge code of a problem that names a runtime: before a runtime is replaced by a newer version,
// these are the problems whose judge codes have to move with it.
type JudgeCodeUse struct {
	Runtime   string `json:"runtime"`
	ProblemID string `json:"problemId"`
	Copy      string `json:"copy"` // draft, published or scheduled
	Code      string `json:"code"` // checker, interactor, runTwice, aggregator, validation, input or output
}

// The paths follow problems.Draft. A problem keeps up to three copies of it: the editable draft, the published one and
// the one reserved for a scheduled publication.
const judgeCodeUses = `WITH copies(problem_id, copy, draft) AS (
    SELECT id, 'draft', draft FROM problem_drafts
    UNION ALL SELECT id, 'published', published_draft FROM problem_drafts WHERE published_draft IS NOT NULL
    UNION ALL SELECT id, 'scheduled', scheduled_draft FROM problem_drafts WHERE scheduled_draft IS NOT NULL
)
SELECT code.runtime, c.problem_id::text, c.copy, code.name
FROM copies c CROSS JOIN LATERAL (VALUES
    ('checker', c.draft #>> '{checker,runtime}'),
    ('interactor', c.draft #>> '{interactor,runtime}'),
    ('runTwice', c.draft #>> '{runTwice,runtime}'),
    ('aggregator', c.draft #>> '{scoring,aggregator,runtime}'),
    ('validation', c.draft #>> '{generators,validation,runtime}'),
    ('input', c.draft #>> '{generators,input,runtime}'),
    ('output', c.draft #>> '{generators,output,runtime}')
) AS code(name, runtime)
WHERE code.runtime <> '' AND (cardinality($1::text[]) = 0 OR code.runtime = ANY($1::text[]))
ORDER BY code.runtime, c.problem_id, c.copy, code.name`

// JudgeCodeRuntimes lists the judge codes that name one of runtimes, or any runtime when runtimes is empty. It only
// reads, inside a read-only transaction.
func JudgeCodeRuntimes(ctx context.Context, pool *pgxpool.Pool, runtimes []string) ([]JudgeCodeUse, error) {
	if runtimes == nil {
		runtimes = []string{}
	}
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	rows, err := tx.Query(ctx, judgeCodeUses, runtimes)
	if err != nil {
		return nil, err
	}
	uses := []JudgeCodeUse{}
	for rows.Next() {
		var use JudgeCodeUse
		if err = rows.Scan(&use.Runtime, &use.ProblemID, &use.Copy, &use.Code); err != nil {
			rows.Close()
			return nil, err
		}
		uses = append(uses, use)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return uses, nil
}
