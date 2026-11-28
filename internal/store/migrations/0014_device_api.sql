-- +goose Up
-- The meinbergOS REST API as a second, optional data source per server
-- (internal/deviceapi). device_api_target is the configuration and status
-- of one server's API source: the base URL is stored explicitly (the
-- password goes to exactly that URL; a later change of the server's host
-- does not redirect it), the password is sealed with TICKTRACE_SECRET_KEY
-- (AES-256-GCM, bound to the server and field), tls_pin_sha256 is the
-- lower-case hex SHA-256 of the device certificate the administrator
-- confirmed ('' = verify the chain and name as usual). The public_* flags
-- choose which data groups the public API serves; position and identifiers
-- follow the server's SNMP flags.
-- device_api_latest holds the latest decoded snapshot, device_api_metric
-- the numeric series (one row per value and poll).
-- Idempotent: every step checks what is already there.
CREATE TABLE IF NOT EXISTS device_api_target (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  enabled bool NOT NULL DEFAULT true,
  base_url text NOT NULL,
  username text NOT NULL DEFAULT '',
  password_enc bytea,
  tls_pin_sha256 text NOT NULL DEFAULT '' CHECK (tls_pin_sha256 ~ '^([0-9a-f]{64})?$'),
  poll_interval_s int NOT NULL DEFAULT 60 CHECK (poll_interval_s BETWEEN 10 AND 600),
  public_receiver bool NOT NULL DEFAULT true,
  public_antenna bool NOT NULL DEFAULT true,
  public_system bool NOT NULL DEFAULT true,
  public_skyplot bool NOT NULL DEFAULT true,
  last_ok_ns bigint NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT '',
  last_error_kind text NOT NULL DEFAULT '',
  last_error_ns bigint NOT NULL DEFAULT 0);

CREATE TABLE IF NOT EXISTS device_api_latest (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  t_ns bigint NOT NULL, snapshot jsonb NOT NULL);

CREATE TABLE IF NOT EXISTS device_api_metric (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  key text NOT NULL, idx text NOT NULL DEFAULT '', value double precision NOT NULL);
SELECT create_hypertable('device_api_metric', 't', if_not_exists => TRUE);
CREATE INDEX IF NOT EXISTS device_api_metric_series ON device_api_metric (server_id, key, idx, t DESC);

-- +goose Down
DROP TABLE IF EXISTS device_api_metric;
DROP TABLE IF EXISTS device_api_latest;
DROP TABLE IF EXISTS device_api_target;
