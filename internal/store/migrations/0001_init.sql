-- +goose Up
CREATE EXTENSION IF NOT EXISTS timescaledb;

CREATE TABLE server (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  kind text NOT NULL DEFAULT 'ntp' CHECK (kind IN ('ntp','ptp')),
  host text NOT NULL, port int NOT NULL DEFAULT 123,
  label text NOT NULL, description text NOT NULL DEFAULT '',
  enabled bool NOT NULL DEFAULT true, public bool NOT NULL DEFAULT false,
  is_reference bool NOT NULL DEFAULT false,
  interval_mult int NOT NULL DEFAULT 1 CHECK (interval_mult IN (1,2,4,8,16)),
  backoff_mult int NOT NULL DEFAULT 1 CHECK (backoff_mult IN (1,2,4,8,16,32,64,128)),
  state text NOT NULL DEFAULT 'active' CHECK (state IN ('active','refused')),
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (host, port));
CREATE UNIQUE INDEX one_reference ON server ((true)) WHERE is_reference;

CREATE TABLE ntp_request (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  epoch bigint NOT NULL, seq smallint NOT NULL, addr inet, t1 bigint, t2 bigint, t3 bigint, t4 bigint,
  offset_ns bigint, delay_ns bigint, li smallint, stratum smallint, poll smallint, precision smallint,
  root_delay_ns bigint, root_disp_ns bigint, refid bytea, kiss text, unsync bool,
  reject text NOT NULL DEFAULT '', tx_src text, rx_src text, selected bool NOT NULL DEFAULT false);
SELECT create_hypertable('ntp_request', 't');

CREATE TABLE ntp_sample (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  epoch bigint NOT NULL, addr inet NOT NULL, offset_ns bigint NOT NULL, delay_ns bigint NOT NULL,
  uncertainty_ns bigint NOT NULL, root_delay_ns bigint NOT NULL, root_disp_ns bigint NOT NULL,
  stratum smallint NOT NULL, li smallint NOT NULL, refid bytea NOT NULL, unsync bool NOT NULL,
  tx_src text NOT NULL, rx_src text NOT NULL, PRIMARY KEY (server_id, t));
SELECT create_hypertable('ntp_sample', 't');

CREATE TABLE ntp_cycle (  -- one row per attempted cycle, incl. failures (dns, all timeouts)
  t timestamptz NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  epoch bigint NOT NULL, reason text NOT NULL DEFAULT '', kiss text NOT NULL DEFAULT '', has_sample bool NOT NULL);
SELECT create_hypertable('ntp_cycle', 't');

CREATE TABLE host_clock (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, status int NOT NULL, synced bool NOT NULL,
  maxerror_us bigint NOT NULL, esterror_us bigint NOT NULL, offset_ns bigint NOT NULL,
  freq_ppb double precision NOT NULL, tai int NOT NULL);
SELECT create_hypertable('host_clock', 't');

-- +goose Down
DROP TABLE IF EXISTS host_clock;
DROP TABLE IF EXISTS ntp_cycle;
DROP TABLE IF EXISTS ntp_sample;
DROP TABLE IF EXISTS ntp_request;
DROP INDEX IF EXISTS one_reference;
DROP TABLE IF EXISTS server;
