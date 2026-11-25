-- +goose Up
-- The admin area: accounts, recovery codes, server-side sessions
-- and the audit log. Every statement is idempotent, so the migration can run
-- again over its own objects. Times are Unix nanoseconds (UTC) like the rest
-- of the schema. No column ever holds a plaintext secret: phc is an argon2id
-- PHC string, totp_enc the AES-256-GCM sealed seed (AAD
-- "ticktrace/admin_user/<id>/totp"), recovery codes and session verifiers
-- are SHA-256 digests.
CREATE TABLE IF NOT EXISTS admin_user (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  username text NOT NULL UNIQUE CHECK (username <> ''),
  phc text NOT NULL,
  must_change_password bool NOT NULL DEFAULT false,
  disabled bool NOT NULL DEFAULT false,
  failed_count int NOT NULL DEFAULT 0 CHECK (failed_count >= 0),
  next_allowed_ns bigint NOT NULL DEFAULT 0,
  totp_enc bytea,
  -- The last accepted TOTP time step (0 = none); a code at or before it is
  -- refused, and it is advanced atomically (UPDATE ... WHERE totp_last_step < $step).
  totp_last_step bigint NOT NULL DEFAULT 0,
  created_ns bigint NOT NULL);
-- "locked" is set by the login throttle at the consecutive-failure limit
-- and kept apart from "disabled" (an administrator's decision), so
-- `ticktrace admin unlock` clears a lockout without re-enabling an account
-- an administrator disabled. totp_pending_enc holds the sealed seed of a
-- TOTP enrolment that was started but not yet confirmed (AAD
-- "ticktrace/admin_user/<id>/totp_pending"), with the time it started; it
-- never becomes active without a valid code. ADD COLUMN IF NOT EXISTS keeps
-- the migration re-runnable over databases created by earlier drafts.
ALTER TABLE admin_user ADD COLUMN IF NOT EXISTS locked bool NOT NULL DEFAULT false;
ALTER TABLE admin_user ADD COLUMN IF NOT EXISTS totp_pending_enc bytea;
ALTER TABLE admin_user ADD COLUMN IF NOT EXISTS totp_pending_ns bigint NOT NULL DEFAULT 0;
-- "Admin" and "admin" are one account name.
CREATE UNIQUE INDEX IF NOT EXISTS admin_user_username_ci ON admin_user (lower(username));

CREATE TABLE IF NOT EXISTS admin_recovery_code (
  user_id bigint NOT NULL REFERENCES admin_user ON DELETE CASCADE,
  sha256 bytea NOT NULL CHECK (length(sha256) = 32),
  used_ns bigint,
  PRIMARY KEY (user_id, sha256));

-- The session token is id plus a random verifier; only SHA-256(verifier) is
-- stored. A pre-auth session (login form, TOTP step) carries the CSRF token
-- before the user is fully authenticated; for the login form it has no user.
CREATE TABLE IF NOT EXISTS admin_session (
  id text PRIMARY KEY,
  user_id bigint REFERENCES admin_user ON DELETE CASCADE,
  verifier_sha256 bytea NOT NULL CHECK (length(verifier_sha256) = 32),
  created_ns bigint NOT NULL,
  last_seen_ns bigint NOT NULL,
  csrf text NOT NULL,
  pre_auth bool NOT NULL DEFAULT false,
  CHECK (pre_auth OR user_id IS NOT NULL));
CREATE INDEX IF NOT EXISTS admin_session_user ON admin_session (user_id);

-- Append-only audit trail of authentication events and admin mutations.
-- actor_id has no foreign key: entries outlive the accounts they name.
-- diff holds the field diff with secrets replaced by "<changed>".
CREATE TABLE IF NOT EXISTS audit_log (
  t timestamptz NOT NULL, t_ns bigint NOT NULL,
  actor_id bigint,
  actor_name text NOT NULL DEFAULT '',
  ip inet,
  ua text NOT NULL DEFAULT '',
  action text NOT NULL,
  object text NOT NULL DEFAULT '',
  result text NOT NULL CHECK (result IN ('success','failure','requested')),
  reason text NOT NULL DEFAULT '',
  diff jsonb);
SELECT create_hypertable('audit_log', 't', if_not_exists => TRUE);
CREATE INDEX IF NOT EXISTS audit_log_actor ON audit_log (actor_id, t DESC);
-- id orders entries that share a timestamp, so the admin audit view can page
-- with a stable keyset (t, t_ns, id). A plain sequence default, not an
-- identity column: it is added without rewriting existing (possibly
-- compressed) chunks, and older rows simply have no id.
CREATE SEQUENCE IF NOT EXISTS audit_log_id_seq;
ALTER TABLE audit_log ADD COLUMN IF NOT EXISTS id bigint;
ALTER TABLE audit_log ALTER COLUMN id SET DEFAULT nextval('audit_log_id_seq');
ALTER SEQUENCE audit_log_id_seq OWNED BY audit_log.id;
-- request_id ties the two entries of one admin mutation together: the
-- 'requested' entry written before the change and the outcome written
-- after it. It is also the correlation id the client gets. '' for entries
-- that stand alone (authentication events, the CLI, the bootstrap).
ALTER TABLE audit_log ADD COLUMN IF NOT EXISTS request_id text NOT NULL DEFAULT '';

-- Rows cannot be changed, deleted or truncated by statements; only the
-- retention policy (drop_chunks, a chunk operation that fires neither row
-- nor TRUNCATE triggers) removes them. Compression and recompression are
-- chunk operations too and keep working (tested). TimescaleDB copies the
-- row trigger to every chunk but not the statement-level TRUNCATE trigger,
-- so TRUNCATE of the hypertable is refused while TRUNCATE naming an
-- internal _timescaledb_internal chunk is not. The guard protects against
-- application mistakes; the database owner can always bypass it.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION audit_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  RAISE EXCEPTION 'audit_log is append-only';
END;
$$;
-- +goose StatementEnd
DROP TRIGGER IF EXISTS audit_log_append_only ON audit_log;
CREATE TRIGGER audit_log_append_only BEFORE UPDATE OR DELETE ON audit_log
  FOR EACH ROW EXECUTE FUNCTION audit_log_append_only();
DROP TRIGGER IF EXISTS audit_log_no_truncate ON audit_log;
CREATE TRIGGER audit_log_no_truncate BEFORE TRUNCATE ON audit_log
  FOR EACH STATEMENT EXECUTE FUNCTION audit_log_append_only();

-- +goose Down
DROP TABLE IF EXISTS audit_log;
DROP FUNCTION IF EXISTS audit_log_append_only();
DROP TABLE IF EXISTS admin_session;
DROP TABLE IF EXISTS admin_recovery_code;
DROP TABLE IF EXISTS admin_user;
