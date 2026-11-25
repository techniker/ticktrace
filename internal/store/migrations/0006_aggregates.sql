-- +goose NO TRANSACTION
-- +goose Up
-- Continuous aggregates cannot be created inside a transaction, hence the
-- NO TRANSACTION annotation. Without a transaction a failure can leave the
-- migration half applied; every statement is therefore idempotent (IF NOT
-- EXISTS, if_not_exists, ALTER ... SET, full refresh), so goose can simply
-- run it again. Every view keeps "minimum-delay" (clock-filter)
-- semantics: first(offset, delay) is the offset of the row with the smallest
-- delay in the bucket. The 1 h views are built on the 1 min views.
-- On equal minimum delay, first() picks one of the tied samples arbitrarily;
-- either is a valid minimum-delay sample.
-- Comparison views only aggregate rows with a value (gap rows are excluded),
-- grouped by (server_id, mode, ref_server_id); there "minimum delay" means
-- minimum u_ns. ref_server_id is in the key so that a change of the
-- reference server never splices two references into one bucket; mode
-- ensemble rows have no reference (NULL), and GROUP BY puts NULLs together.
-- The exact integer sum is stored instead of an average, so means of any
-- bucket size are computed exactly at query time (sum / n).

-- +goose StatementBegin
CREATE MATERIALIZED VIEW IF NOT EXISTS ntp_sample_1m WITH (timescaledb.continuous) AS
SELECT time_bucket('1 minute', t) AS bucket, server_id,
       count(*) AS n, min(offset_ns) AS mn, max(offset_ns) AS mx, sum(offset_ns) AS total,
       first(offset_ns, delay_ns) AS mind_offset, min(delay_ns) AS mind_delay
FROM ntp_sample GROUP BY 1, 2 WITH NO DATA;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE MATERIALIZED VIEW IF NOT EXISTS ntp_sample_1h WITH (timescaledb.continuous) AS
SELECT time_bucket('1 hour', bucket) AS bucket, server_id,
       sum(n) AS n, min(mn) AS mn, max(mx) AS mx, sum(total) AS total,
       first(mind_offset, mind_delay) AS mind_offset, min(mind_delay) AS mind_delay
FROM ntp_sample_1m GROUP BY 1, 2 WITH NO DATA;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE MATERIALIZED VIEW IF NOT EXISTS comparison_1m WITH (timescaledb.continuous) AS
SELECT time_bucket('1 minute', t) AS bucket, server_id, mode, ref_server_id,
       count(*) AS n, min(delta_ns) AS mn, max(delta_ns) AS mx, sum(delta_ns) AS total,
       first(delta_ns, u_ns) AS mind_offset, min(u_ns) AS mind_delay
-- u_ns is also required: the comparer always sets both with delta_ns, and a NULL
-- u would otherwise be ignored by min()/first() while still counted in n.
FROM comparison WHERE delta_ns IS NOT NULL AND u_ns IS NOT NULL GROUP BY 1, 2, 3, 4 WITH NO DATA;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE MATERIALIZED VIEW IF NOT EXISTS comparison_1h WITH (timescaledb.continuous) AS
SELECT time_bucket('1 hour', bucket) AS bucket, server_id, mode, ref_server_id,
       sum(n) AS n, min(mn) AS mn, max(mx) AS mx, sum(total) AS total,
       first(mind_offset, mind_delay) AS mind_offset, min(mind_delay) AS mind_delay
FROM comparison_1m GROUP BY 1, 2, 3, 4 WITH NO DATA;
-- +goose StatementEnd

ALTER MATERIALIZED VIEW ntp_sample_1m SET (timescaledb.materialized_only = false);
ALTER MATERIALIZED VIEW ntp_sample_1h SET (timescaledb.materialized_only = false);
ALTER MATERIALIZED VIEW comparison_1m SET (timescaledb.materialized_only = false);
ALTER MATERIALIZED VIEW comparison_1h SET (timescaledb.materialized_only = false);

-- A re-run after a partial failure may find the refresh policies already
-- installed. Their background jobs would collide with the backfill below
-- ("concurrent refresh"), so they are removed first and added back after it.
SELECT remove_continuous_aggregate_policy('ntp_sample_1m', if_exists => true);
SELECT remove_continuous_aggregate_policy('comparison_1m', if_exists => true);
SELECT remove_continuous_aggregate_policy('ntp_sample_1h', if_exists => true);
SELECT remove_continuous_aggregate_policy('comparison_1h', if_exists => true);

-- One-off backfill: WITH NO DATA plus the 26 h / 3 d policy windows would
-- leave history older than the window unaggregated. Refresh each view over
-- its full range, 1 m views before the 1 h views built on them (a procedure,
-- hence the NO TRANSACTION mode). It runs before the policies are added, so
-- no policy job refreshes concurrently. A refresh only recomputes what is
-- not yet materialised or was invalidated, so re-running it after a partial
-- failure is idempotent. On a large database it takes a while and delays
-- the first start after the upgrade.
CALL refresh_continuous_aggregate('ntp_sample_1m', NULL, NULL);
CALL refresh_continuous_aggregate('comparison_1m', NULL, NULL);
CALL refresh_continuous_aggregate('ntp_sample_1h', NULL, NULL);
CALL refresh_continuous_aggregate('comparison_1h', NULL, NULL);

-- The refresh windows are the window set of internal/store/windows.go
-- (late-data horizon 24 h; 1 min: 26 h back to 1 min, every minute; 1 h:
-- 3 days back to 1 h, every 30 min). TestRefreshPoliciesMatchWindows keeps
-- them equal.
SELECT add_continuous_aggregate_policy('ntp_sample_1m', start_offset => INTERVAL '26 hours', end_offset => INTERVAL '1 minute', schedule_interval => INTERVAL '1 minute', if_not_exists => true);
SELECT add_continuous_aggregate_policy('comparison_1m', start_offset => INTERVAL '26 hours', end_offset => INTERVAL '1 minute', schedule_interval => INTERVAL '1 minute', if_not_exists => true);
SELECT add_continuous_aggregate_policy('ntp_sample_1h', start_offset => INTERVAL '3 days', end_offset => INTERVAL '1 hour', schedule_interval => INTERVAL '30 minutes', if_not_exists => true);
SELECT add_continuous_aggregate_policy('comparison_1h', start_offset => INTERVAL '3 days', end_offset => INTERVAL '1 hour', schedule_interval => INTERVAL '30 minutes', if_not_exists => true);

-- +goose Down
-- Dropping a continuous aggregate removes its policies; the explicit removal
-- keeps the Down idempotent and independent of that behaviour.
SELECT remove_continuous_aggregate_policy('comparison_1h', if_exists => true) WHERE to_regclass('comparison_1h') IS NOT NULL;
SELECT remove_continuous_aggregate_policy('ntp_sample_1h', if_exists => true) WHERE to_regclass('ntp_sample_1h') IS NOT NULL;
SELECT remove_continuous_aggregate_policy('comparison_1m', if_exists => true) WHERE to_regclass('comparison_1m') IS NOT NULL;
SELECT remove_continuous_aggregate_policy('ntp_sample_1m', if_exists => true) WHERE to_regclass('ntp_sample_1m') IS NOT NULL;
DROP MATERIALIZED VIEW IF EXISTS comparison_1h;
DROP MATERIALIZED VIEW IF EXISTS ntp_sample_1h;
DROP MATERIALIZED VIEW IF EXISTS comparison_1m;
DROP MATERIALIZED VIEW IF EXISTS ntp_sample_1m;
