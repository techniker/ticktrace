-- +goose Up
-- The GNSS signal environment (internal/gnssenv): per-satellite
-- observations from the device API's satellite position query (source
-- 'poll') and from the unit's own sky history files (source 'history'),
-- the site's C/N0 baseline per sky cell, the interference events and the
-- precomputed sky maps. public_signal_env is the data group that decides
-- whether the public API serves the analysis.
-- gnss_obs: one row per satellite and observation time. pr_res is the
-- device's raw pseudorange residual (unit undocumented), NULL for history
-- rows. History rows only fill the gaps between polls: none is stored
-- within 30 s of a poll (internal/store/gnss.go); re-read rows deduplicate
-- on the unique key (inserts use ON CONFLICT DO NOTHING).
-- Idempotent: every step checks what is already there.
ALTER TABLE device_api_target ADD COLUMN IF NOT EXISTS public_signal_env bool NOT NULL DEFAULT true;

CREATE TABLE IF NOT EXISTS gnss_obs (
  t timestamptz NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  system text NOT NULL, sv smallint NOT NULL, azimuth smallint NOT NULL, elevation smallint NOT NULL,
  cn0 smallint NOT NULL, locked bool NOT NULL, pr_res integer,
  source text NOT NULL CHECK (source IN ('poll', 'history')),
  UNIQUE (server_id, t, system, sv));
SELECT create_hypertable('gnss_obs', 't', if_not_exists => TRUE);

-- The history files read per server; complete files are not read again.
CREATE TABLE IF NOT EXISTS gnss_history_file (
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  file_id text NOT NULL, complete bool NOT NULL DEFAULT false, read_ns bigint NOT NULL,
  PRIMARY KEY (server_id, file_id));

-- The baseline: median C/N0 of locked satellites per system and sky cell
-- (5° elevation × 10° azimuth; az_bin -1 is the system's elevation-bin
-- median, the fallback for thin cells).
CREATE TABLE IF NOT EXISTS gnss_baseline (
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  system text NOT NULL, el_bin smallint NOT NULL, az_bin smallint NOT NULL,
  cn0 real NOT NULL, n integer NOT NULL,
  PRIMARY KEY (server_id, system, el_bin, az_bin));

-- Per-server analysis state: when the baseline was computed and over what,
-- the last observation time processed, the earliest history row inserted
-- behind it (0: none), the event detector's state and the baseline's
-- elevation/C-N0 rank correlation.
CREATE TABLE IF NOT EXISTS gnss_env_state (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  baseline_ns bigint NOT NULL DEFAULT 0, baseline_days integer NOT NULL DEFAULT 0,
  cursor_ns bigint NOT NULL DEFAULT 0, backfill_ns bigint NOT NULL DEFAULT 0,
  detector jsonb NOT NULL DEFAULT '{}'::jsonb, rho_base double precision);

CREATE TABLE IF NOT EXISTS gnss_event (
  id bigserial PRIMARY KEY,
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  start_ns bigint NOT NULL, end_ns bigint, last_ns bigint NOT NULL,
  worst_db real NOT NULL, groups text[] NOT NULL, groups_seen text[] NOT NULL, kind text NOT NULL,
  locks_dropped bool NOT NULL DEFAULT false, used_dropped bool NOT NULL DEFAULT false, n_obs integer NOT NULL);
CREATE INDEX IF NOT EXISTS gnss_event_server ON gnss_event (server_id, start_ns DESC);

-- Sky map, worst cells and satellites and coverage per public window,
-- recomputed periodically.
CREATE TABLE IF NOT EXISTS gnss_env_map (
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  window_s integer NOT NULL, computed_ns bigint NOT NULL, payload jsonb NOT NULL,
  PRIMARY KEY (server_id, window_s));

-- +goose Down
DROP TABLE IF EXISTS gnss_env_map;
DROP TABLE IF EXISTS gnss_event;
DROP TABLE IF EXISTS gnss_env_state;
DROP TABLE IF EXISTS gnss_baseline;
DROP TABLE IF EXISTS gnss_history_file;
DROP TABLE IF EXISTS gnss_obs;
ALTER TABLE device_api_target DROP COLUMN IF EXISTS public_signal_env;
