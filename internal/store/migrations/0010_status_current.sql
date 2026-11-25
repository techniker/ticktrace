-- +goose Up
-- The evaluator's latest verdict per server, upserted on every evaluation
-- (status_event, by contrast, is written only on change). as_of_ns is the
-- time of the evaluated cycle, so a stalled monitor leaves it ageing;
-- evaluated_ns is when the evaluation ran. Idempotent.
CREATE TABLE IF NOT EXISTS server_status_current (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  state text NOT NULL CHECK (state IN ('refused','unreachable','unsynchronized','rate_limited',
                                       'refclock_degraded','outside_limit','synchronized')),
  reason text NOT NULL DEFAULT '',
  within_uncertainty text[] NOT NULL DEFAULT '{}',
  limit_basis text NOT NULL DEFAULT '',
  as_of_ns bigint NOT NULL,
  evaluated_ns bigint NOT NULL);

-- +goose Down
DROP TABLE IF EXISTS server_status_current;
