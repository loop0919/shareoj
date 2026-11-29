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
