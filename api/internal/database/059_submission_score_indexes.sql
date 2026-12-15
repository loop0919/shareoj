-- Match ListConditions.order and the contest list's job filter, as in migration 052.
SET LOCAL lock_timeout = '5s';
CREATE INDEX submissions_problem_score ON submissions(problem_id,
    (CASE WHEN status='DONE' THEN (result->'scoring'->>'score')::bigint END) DESC NULLS LAST,
    created_at DESC, id DESC);
CREATE INDEX submissions_contest_score ON submissions(contest_id,
    (CASE WHEN status='DONE' THEN (result->'scoring'->>'score')::bigint END) DESC NULLS LAST,
    created_at DESC, id DESC)
    WHERE contest_id IS NOT NULL
    AND NOT COALESCE((job->>'easyTest')::boolean,false)
    AND NOT COALESCE((job->>'generate')::boolean,false)
    AND NOT COALESCE((job->>'validate')::boolean,false);
SET LOCAL lock_timeout TO DEFAULT;
