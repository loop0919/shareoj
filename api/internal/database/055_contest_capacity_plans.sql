-- This runs while the API serves requests; a lock not had within 5 seconds fails the migration, which the deploy can
-- run again. It holds for this file only.
SET LOCAL lock_timeout = '5s';

-- Per-contest judge host plan set from Discord. max_hosts counts every host that can judge, the primary included;
-- min_hosts NULL keeps max_hosts throughout the contest. A contest without a row follows the automatic rule.
CREATE TABLE contest_capacity_plans (
    contest_id uuid PRIMARY KEY REFERENCES contests(id) ON DELETE CASCADE,
    max_hosts integer NOT NULL CHECK (max_hosts BETWEEN 1 AND 7),
    min_hosts integer CHECK (min_hosts BETWEEN 1 AND 7 AND min_hosts <= max_hosts),
    updated_at timestamptz NOT NULL DEFAULT clock_timestamp()
);

-- The judge bridge records the load once a minute so a plan can scale down by the recent peak. A day is kept.
CREATE TABLE judge_load_samples (
    observed_at timestamptz PRIMARY KEY,
    load integer NOT NULL CHECK (load >= 0)
);

-- What the bridge knew when it last ran. An older bridge leaves these NULL.
ALTER TABLE judge_pool_status
    ADD COLUMN pool_hosts integer,
    ADD COLUMN target_hosts integer,
    ADD COLUMN min_participants integer,
    ADD COLUMN default_hosts integer;
