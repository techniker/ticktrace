-- +goose Up
ALTER TABLE snmp_target ADD COLUMN hide_identifiers bool NOT NULL DEFAULT true;

-- +goose Down
ALTER TABLE snmp_target DROP COLUMN IF EXISTS hide_identifiers;
