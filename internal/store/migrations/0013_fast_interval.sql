-- +goose Up
-- Measurement intervals shorter than one 64 s epoch (1, 2, 4, 8, 16 and
-- 32 s) besides the epoch multiples of 64 to 1024 s.
--
-- server.interval_s (seconds) replaces server.interval_mult (epochs).
-- ntp_cycle.interval_s records the interval in seconds the collector
-- intended at probe time (RATE back-off included); ntp_cycle.mult keeps its
-- meaning (epochs) and stays NULL for a sub-epoch interval. NULL interval_s
-- means history written before this migration: readers then use mult x 64.
-- comparison.samples is the number of samples the server had in the epoch
-- (the comparison uses the minimum-delay one); NULL for older rows.
-- Idempotent: every step checks what is already there.
ALTER TABLE server ADD COLUMN IF NOT EXISTS interval_s int;
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = current_schema() AND table_name = 'server' AND column_name = 'interval_mult') THEN
    UPDATE server SET interval_s = interval_mult * 64 WHERE interval_s IS NULL;
    ALTER TABLE server DROP COLUMN interval_mult;
  END IF;
END $$;
-- +goose StatementEnd
UPDATE server SET interval_s = 64 WHERE interval_s IS NULL;
ALTER TABLE server ALTER COLUMN interval_s SET DEFAULT 64;
ALTER TABLE server ALTER COLUMN interval_s SET NOT NULL;
ALTER TABLE server DROP CONSTRAINT IF EXISTS server_interval_s_check;
ALTER TABLE server ADD CONSTRAINT server_interval_s_check
  CHECK (interval_s IN (1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024));
ALTER TABLE ntp_cycle ADD COLUMN IF NOT EXISTS interval_s int;
ALTER TABLE comparison ADD COLUMN IF NOT EXISTS samples smallint;

-- +goose Down
-- A sub-epoch interval becomes 64 s (interval_mult 1), the shortest the
-- older schema allows.
ALTER TABLE comparison DROP COLUMN IF EXISTS samples;
ALTER TABLE ntp_cycle DROP COLUMN IF EXISTS interval_s;
ALTER TABLE server ADD COLUMN IF NOT EXISTS interval_mult int;
-- +goose StatementBegin
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM information_schema.columns
             WHERE table_schema = current_schema() AND table_name = 'server' AND column_name = 'interval_s') THEN
    UPDATE server SET interval_mult = LEAST(16, GREATEST(1, interval_s / 64)) WHERE interval_mult IS NULL;
    ALTER TABLE server DROP COLUMN interval_s;
  END IF;
END $$;
-- +goose StatementEnd
UPDATE server SET interval_mult = 1 WHERE interval_mult IS NULL;
ALTER TABLE server ALTER COLUMN interval_mult SET DEFAULT 1;
ALTER TABLE server ALTER COLUMN interval_mult SET NOT NULL;
ALTER TABLE server DROP CONSTRAINT IF EXISTS server_interval_mult_check;
ALTER TABLE server ADD CONSTRAINT server_interval_mult_check CHECK (interval_mult IN (1, 2, 4, 8, 16));
