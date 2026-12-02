-- This runs while the API serves requests; a lock not had within 5 seconds fails the migration, which the deploy can
-- run again. It holds for this file only.
SET LOCAL lock_timeout = '5s';

-- The judge bridge's scheduled run records how many hosts can judge: running, with the published runtime installed.
-- Its dispatch reads the row to size the room for work that is not a new submission, without calling EC2 for every
-- submission. The table holds at most one row.
CREATE TABLE judge_pool_status (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    judging_hosts integer NOT NULL CHECK (judging_hosts >= 0),
    observed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
