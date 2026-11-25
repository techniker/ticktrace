-- +goose Up
CREATE TABLE snmp_target (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  enabled bool NOT NULL DEFAULT true,
  version text NOT NULL DEFAULT '2c' CHECK (version IN ('2c','3')),
  port int NOT NULL DEFAULT 161,
  community_enc bytea,
  v3_user text NOT NULL DEFAULT '',
  v3_auth_proto text NOT NULL DEFAULT '',
  v3_auth_pass_enc bytea,
  v3_priv_proto text NOT NULL DEFAULT '',
  v3_priv_pass_enc bytea,
  profile_override text CHECK (profile_override IS NULL OR profile_override IN ('ltng','mbgos','lt')),
  detected_profile text NOT NULL DEFAULT '',
  poll_interval_s int NOT NULL DEFAULT 60 CHECK (poll_interval_s BETWEEN 10 AND 600),
  hide_position bool NOT NULL DEFAULT true,
  last_ok_ns bigint NOT NULL DEFAULT 0,
  last_error text NOT NULL DEFAULT '',
  last_error_ns bigint NOT NULL DEFAULT 0);

CREATE TABLE snmp_poll (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  profile text NOT NULL DEFAULT '', ok bool NOT NULL, error text NOT NULL DEFAULT '', duration_ns bigint NOT NULL DEFAULT 0);
SELECT create_hypertable('snmp_poll', 't');

CREATE TABLE snmp_metric (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  key text NOT NULL, idx text NOT NULL DEFAULT '',
  int_v bigint, uint_v numeric(20,0), text_v text);
SELECT create_hypertable('snmp_metric', 't');
CREATE INDEX snmp_metric_series ON snmp_metric (server_id, key, idx, t DESC);

CREATE TABLE snmp_state (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  key text NOT NULL, idx text NOT NULL DEFAULT '', value bigint NOT NULL, label text NOT NULL DEFAULT '');
SELECT create_hypertable('snmp_state', 't');
CREATE INDEX snmp_state_series ON snmp_state (server_id, key, idx, t DESC);

CREATE TABLE ntp_req_rate (
  t timestamptz NOT NULL, t_ns bigint NOT NULL, server_id bigint NOT NULL REFERENCES server ON DELETE CASCADE,
  rate double precision NOT NULL, window_ns bigint NOT NULL);
SELECT create_hypertable('ntp_req_rate', 't');
CREATE INDEX ntp_req_rate_series ON ntp_req_rate (server_id, t DESC);

CREATE TABLE snmp_latest (
  server_id bigint PRIMARY KEY REFERENCES server ON DELETE CASCADE,
  t_ns bigint NOT NULL, profile text NOT NULL DEFAULT '', snapshot jsonb NOT NULL);

-- +goose Down
DROP TABLE IF EXISTS snmp_latest;
DROP TABLE IF EXISTS ntp_req_rate;
DROP TABLE IF EXISTS snmp_state;
DROP TABLE IF EXISTS snmp_metric;
DROP TABLE IF EXISTS snmp_poll;
DROP TABLE IF EXISTS snmp_target;
