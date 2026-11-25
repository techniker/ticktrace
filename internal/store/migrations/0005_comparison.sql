-- +goose Up
-- Per-epoch comparison results. The row time is the epoch start, so a
-- recomputation of the same epoch hits the same row (unique index below).
CREATE TABLE comparison (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, epoch bigint NOT NULL,
  server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  mode text NOT NULL CHECK (mode IN ('reference','ensemble')),
  ref_server_id bigint,
  delta_ns bigint, u_ns bigint,
  reason text NOT NULL DEFAULT '',
  members int NOT NULL DEFAULT 0);
SELECT create_hypertable('comparison', 't');
CREATE UNIQUE INDEX comparison_key ON comparison (server_id, mode, epoch, t);
CREATE INDEX comparison_series ON comparison (server_id, mode, t DESC);

CREATE TABLE setting (
  key text PRIMARY KEY,
  value text NOT NULL,
  updated_ns bigint NOT NULL);

-- +goose Down
DROP TABLE IF EXISTS setting;
DROP TABLE IF EXISTS comparison;
