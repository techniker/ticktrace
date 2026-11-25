-- +goose Up
-- Every statement is idempotent, so the migration can run again over its own
-- objects (TestMigration0006Rerunnable re-applies every version from 0006).
-- Operator limits, all optional (NULL = no limit). They are
-- policy, not protocol facts: a limit counts as exceeded only when the
-- measurement proves it (see internal/status).
ALTER TABLE server
  ADD COLUMN IF NOT EXISTS limit_offset_ns bigint CHECK (limit_offset_ns >= 0),
  ADD COLUMN IF NOT EXISTS limit_root_dist_ns bigint CHECK (limit_root_dist_ns >= 0),
  ADD COLUMN IF NOT EXISTS limit_delay_ns bigint CHECK (limit_delay_ns >= 0),
  ADD COLUMN IF NOT EXISTS limit_temp_c int;

-- One row per status change of a server (state or reason), stamped with the
-- evaluation time. Written only on change, so it stays small; it has no
-- retention policy (the timeline is kept).
CREATE TABLE IF NOT EXISTS status_event (
  t timestamptz NOT NULL, t_ns bigint NOT NULL,
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  state text NOT NULL CHECK (state IN ('refused','unreachable','unsynchronized','rate_limited',
                                       'refclock_degraded','outside_limit','synchronized')),
  reason text NOT NULL DEFAULT '');
SELECT create_hypertable('status_event', 't', if_not_exists => TRUE);
CREATE INDEX IF NOT EXISTS status_event_series ON status_event (server_id, t DESC);

-- +goose Down
DROP TABLE IF EXISTS status_event;
ALTER TABLE server
  DROP COLUMN IF EXISTS limit_temp_c,
  DROP COLUMN IF EXISTS limit_delay_ns,
  DROP COLUMN IF EXISTS limit_root_dist_ns,
  DROP COLUMN IF EXISTS limit_offset_ns;
