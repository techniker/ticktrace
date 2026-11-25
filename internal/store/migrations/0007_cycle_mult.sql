-- +goose Up
-- The interval multiplier (in epochs) the collector intended at probe time.
-- NULL for cycles written before this column existed.
ALTER TABLE ntp_cycle ADD COLUMN IF NOT EXISTS mult smallint;

-- +goose Down
ALTER TABLE ntp_cycle DROP COLUMN IF EXISTS mult;
