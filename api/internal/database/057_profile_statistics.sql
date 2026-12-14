-- ADR 0058. This is also the predicate for accepted runs in profiles/rankings.sql.
SET LOCAL lock_timeout = '5s';
CREATE INDEX submissions_statistics ON submissions (owner_id, problem_id, created_at) INCLUDE (runtime, contest_id)
    WHERE status='DONE' AND submission_full_score(result)
    AND NOT COALESCE((job->>'easyTest')::boolean,false)
    AND NOT COALESCE((job->>'generate')::boolean,false)
    AND NOT COALESCE((job->>'validate')::boolean,false)
    AND (contest_id IS NOT NULL OR NOT COALESCE((job->>'privateDraft')::boolean,true));

ALTER TABLE user_profiles
    ADD COLUMN stats_public boolean NOT NULL DEFAULT true,
    ADD COLUMN activity_public boolean NOT NULL DEFAULT true,
    ADD COLUMN rank_named boolean NOT NULL DEFAULT true,
    ADD CONSTRAINT stats_visibility CHECK (stats_public OR NOT (activity_public OR rank_named));
SET LOCAL lock_timeout TO DEFAULT;
