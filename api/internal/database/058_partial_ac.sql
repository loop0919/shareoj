-- ADR 0059. Public solves include ACs below the maximum. Standings still need the full score.
-- Deploys update the API before migrating, so the queries use only functions already present.
-- Build the replacements before DROP INDEX so reads can continue during the scans.
-- Keep these predicates in sync with problems/publication.go and profiles/statistics.go.
-- Rebuild all three indexes if submission_full_score changes.
SET LOCAL lock_timeout = '5s';
CREATE INDEX submissions_plain_solvers_new ON submissions(problem_id, owner_id)
    WHERE status='DONE' AND (COALESCE(result->>'verdict'='AC',false) OR submission_full_score(result))
    AND NOT COALESCE((job->>'easyTest')::boolean,false)
    AND NOT COALESCE((job->>'generate')::boolean,false)
    AND NOT COALESCE((job->>'validate')::boolean,false)
    AND contest_id IS NULL AND NOT COALESCE((job->>'privateDraft')::boolean,true);
-- A contest run counts by its contest and time, which the index carries for that check.
CREATE INDEX submissions_contest_solvers_new ON submissions(problem_id, owner_id) INCLUDE (contest_id, created_at)
    WHERE status='DONE' AND (COALESCE(result->>'verdict'='AC',false) OR submission_full_score(result))
    AND NOT COALESCE((job->>'easyTest')::boolean,false)
    AND NOT COALESCE((job->>'generate')::boolean,false)
    AND NOT COALESCE((job->>'validate')::boolean,false)
    AND contest_id IS NOT NULL;

CREATE INDEX submissions_statistics_new ON submissions (owner_id, problem_id, created_at) INCLUDE (runtime, contest_id)
    WHERE status='DONE' AND (COALESCE(result->>'verdict'='AC',false) OR submission_full_score(result))
    AND NOT COALESCE((job->>'easyTest')::boolean,false)
    AND NOT COALESCE((job->>'generate')::boolean,false)
    AND NOT COALESCE((job->>'validate')::boolean,false)
    AND (contest_id IS NOT NULL OR NOT COALESCE((job->>'privateDraft')::boolean,true));

DROP INDEX submissions_plain_solvers, submissions_contest_solvers, submissions_statistics;
ALTER INDEX submissions_plain_solvers_new RENAME TO submissions_plain_solvers;
ALTER INDEX submissions_contest_solvers_new RENAME TO submissions_contest_solvers;
ALTER INDEX submissions_statistics_new RENAME TO submissions_statistics;
SET LOCAL lock_timeout TO DEFAULT;
