-- This runs while the API serves requests, and every query on a table waits behind a change to it that waits for a lock.
-- A lock not had within 5 seconds fails the migration, which the deploy can run again; it holds for this file only.
SET LOCAL lock_timeout = '5s';

-- An operator suspends an account by replacing its profile as a deletion does; the record keeps what it held until the
-- suspension is lifted. The number names the suspension to lift. handle is NULL for an account deleted before.
CREATE TABLE account_suspensions (
    number bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id text NOT NULL REFERENCES user_profiles(owner_id),
    handle text,
    avatar text NOT NULL DEFAULT '',
    accounts jsonb NOT NULL DEFAULT '{}'::jsonb,
    suspended_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    lifted_at timestamptz
);
-- An account has at most one suspension in force, and so has a kept handle.
CREATE UNIQUE INDEX account_suspensions_active ON account_suspensions(owner_id) WHERE lifted_at IS NULL;
CREATE UNIQUE INDEX account_suspensions_handle ON account_suspensions(handle) WHERE lifted_at IS NULL AND handle IS NOT NULL;
-- A suspended owner's contests are hidden until the suspension is lifted.
ALTER TABLE contests ADD COLUMN hidden_at timestamptz;

-- A hidden contest is gone for everyone: its submissions are private, and its description and problems show no images.
-- The images still count as used, so that their uploaders keep them for when the contest is shown again.
CREATE OR REPLACE FUNCTION contest_submission_public(c contests, submitted_at timestamptz) RETURNS boolean
LANGUAGE sql STABLE AS $$
    SELECT submitted_at>=c.starts_at AND (contest_results_final(c) OR (c.ends_at<=statement_timestamp()
        AND NOT COALESCE(submitted_at>=contest_freeze_at(c) AND submitted_at<c.ends_at, false))) AND c.hidden_at IS NULL
$$;

CREATE OR REPLACE FUNCTION content_image_access(image_id uuid, uploader text, viewer text, include_private boolean)
RETURNS boolean LANGUAGE sql STABLE AS $$
 SELECT EXISTS (
   SELECT 1 FROM (
     SELECT d.draft->>'markdown' AS body, d.owner_id AS author, d.id AS problem, NULL::uuid AS contest, NULL::timestamptz AS visible_at FROM problem_drafts d
     UNION ALL SELECT d.draft->>'editorial', d.owner_id, d.id, NULL, NULL FROM problem_drafts d
     UNION ALL SELECT d.scheduled_draft->>'markdown', d.owner_id, d.id, NULL, NULL FROM problem_drafts d
     UNION ALL SELECT d.scheduled_draft->>'editorial', d.owner_id, d.id, NULL, NULL FROM problem_drafts d
     UNION ALL SELECT d.published_draft->>'markdown', d.owner_id, d.id, NULL, '-infinity'::timestamptz FROM problem_drafts d
     UNION ALL SELECT d.published_draft->>'editorial', d.owner_id, d.id, NULL, COALESCE(featured_reveal_at(d.id),'-infinity'::timestamptz) FROM problem_drafts d
     UNION ALL SELECT b.markdown, b.owner_id, NULL, NULL, NULL FROM blog_posts b
     UNION ALL SELECT b.published_markdown, b.owner_id, NULL, NULL, '-infinity'::timestamptz FROM blog_posts b
     UNION ALL SELECT c.description, c.owner_id, NULL, c.id, '-infinity'::timestamptz FROM contests c WHERE include_private OR c.hidden_at IS NULL
     UNION ALL SELECT cd.draft->>'description', cd.owner_id, NULL, cd.id, NULL FROM contest_drafts cd
     UNION ALL SELECT cp.draft->>'markdown', c.owner_id, cp.problem_id, c.id, c.starts_at FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id
      WHERE include_private OR c.hidden_at IS NULL
     UNION ALL SELECT cp.draft->>'editorial', c.owner_id, cp.problem_id, c.id, GREATEST(c.ends_at,featured_reveal_at(cp.problem_id)) FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id
      WHERE include_private OR c.hidden_at IS NULL
   ) source
   WHERE strpos(source.body, '/api/images/' || image_id::text) > 0
     AND (source.author=uploader OR can_manage_problem(source.problem,uploader)
          OR EXISTS(SELECT 1 FROM contest_setters s WHERE s.contest_id=source.contest AND s.owner_id=uploader)
          OR EXISTS(SELECT 1 FROM contest_problems cp JOIN contests c ON c.id=cp.contest_id WHERE cp.problem_id=source.problem
               AND (c.owner_id=uploader OR EXISTS(SELECT 1 FROM contest_setters s WHERE s.contest_id=c.id AND s.owner_id=uploader))))
     AND (include_private OR source.visible_at<=statement_timestamp()
          OR source.author=viewer OR can_manage_problem(source.problem,viewer)
          OR EXISTS(SELECT 1 FROM contest_setters s WHERE s.contest_id=source.contest AND s.owner_id=viewer AND s.left_at IS NULL))
 )
$$;

-- When a burst of publications was last reported, so the periodic job tells each subject at most once an hour.
CREATE TABLE publication_alerts (
    subject text PRIMARY KEY CHECK (subject <> ''),  -- an owner ID, or 'site'
    alerted_at timestamptz NOT NULL
);

SET LOCAL lock_timeout TO DEFAULT;
