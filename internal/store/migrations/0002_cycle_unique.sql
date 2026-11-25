-- +goose Up
-- A cycle is identified by (server_id, epoch, t). The unique index makes
-- InsertCycle idempotent, so a retry after a lost commit acknowledgement
-- writes nothing twice. Duplicates written before this migration (cycles
-- without a sample, whose retries were not rejected) are removed first;
-- rows with equal t share a chunk, so comparing ctid is sound.
DELETE FROM ntp_request a USING ntp_request b
WHERE a.server_id = b.server_id AND a.epoch = b.epoch AND a.seq = b.seq AND a.t = b.t AND a.t_ns = b.t_ns
  AND a.ctid > b.ctid;
DELETE FROM ntp_cycle a USING ntp_cycle b
WHERE a.server_id = b.server_id AND a.epoch = b.epoch AND a.t = b.t AND a.ctid > b.ctid;
CREATE UNIQUE INDEX ntp_cycle_server_epoch_t ON ntp_cycle (server_id, epoch, t);

-- +goose Down
DROP INDEX IF EXISTS ntp_cycle_server_epoch_t;
