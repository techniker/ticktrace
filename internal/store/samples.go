package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

// SampleRow is one selected measurement of a server.
type SampleRow struct {
	TNs, OffsetNs, DelayNs, UncertaintyNs, RootDelayNs, RootDispNs int64
	Stratum, LI                                                    uint8
	RefID                                                          string
	Unsync                                                         bool
	TxSrc, RxSrc                                                   string
}

// renderRefID formats a reference id for display. Stratum 0 and 1 carry
// ASCII (trailing NULs trimmed); if any byte is not printable the whole id
// is rendered as 0x%08x. Higher strata carry the upstream IPv4 address.
func renderRefID(stratum uint8, id [4]byte) string {
	if stratum >= 2 {
		return netip.AddrFrom4(id).String()
	}
	b := id[:]
	for len(b) > 0 && b[len(b)-1] == 0 {
		b = b[:len(b)-1]
	}
	for _, c := range b {
		if c < 0x20 || c > 0x7e {
			return fmt.Sprintf("0x%08x", id)
		}
	}
	return string(b)
}

// nullIf returns nil (SQL NULL) when absent, else v.
func nullIf[T any](absent bool, v T) any {
	if absent {
		return nil
	}
	return v
}

func refIDBytes(absent bool, id [4]byte) any {
	if absent {
		return nil
	}
	return id[:]
}

// LastCycleEpoch returns the highest epoch recorded in ntp_cycle for the
// server, and whether any cycle exists.
func (s *Store) LastCycleEpoch(ctx context.Context, serverID int64) (int64, bool, error) {
	var k *int64
	if err := s.pool.QueryRow(ctx, `SELECT max(epoch) FROM ntp_cycle WHERE server_id = $1`, serverID).Scan(&k); err != nil {
		return 0, false, fmt.Errorf("store: last cycle epoch: %w", err)
	}
	if k == nil {
		return 0, false, nil
	}
	return *k, true, nil
}

// InsertCycle stores one burst in a single transaction: one ntp_cycle row,
// every request, and one ntp_sample row when a request was selected.
// intervalS is the probing interval in seconds intended at probe time,
// RATE back-off included (0 if unknown); it is stored as interval_s, and
// for intervals of whole epochs also as mult (epochs; NULL below 64 s).
// cycleReason is the reason the cycle yielded no sample (RejectNone if none).
//
// It is idempotent: the cycle row is inserted first and, if a cycle with
// the same (server_id, epoch, t) already exists (an earlier attempt that
// committed although its caller saw an error), nothing else is written.
func (s *Store) InsertCycle(ctx context.Context, serverID, epoch int64, intervalS int, cr ntp.CycleResult, cycleReason ntp.RejectReason) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var addr *netip.Addr
	if a := cr.Addr.Addr(); a.IsValid() {
		addr = &a
	}
	hasSample := cr.Best >= 0 && cr.Best < len(cr.Requests)
	if hasSample && addr == nil {
		return fmt.Errorf("store: selected sample without server address")
	}

	// intervalS <= 0 means unknown (stored as NULL, like history before the
	// columns). mult is only defined for whole epochs.
	var multArg, intervalArg any
	if intervalS > 0 {
		intervalArg = int32(intervalS)
		if intervalS >= scheduler.EpochS {
			multArg = int16(intervalS / scheduler.EpochS)
		}
	}

	// A cycle with no requests (DNS failure) is stamped with its slot time
	// (its epoch start when unknown), so a write delayed by buffering still
	// lands at the right time and the cycles of one epoch stay distinct.
	cycleT := tsz(scheduler.Start(epoch))
	if cr.SlotNs != 0 {
		cycleT = tsz(cr.SlotNs)
	}
	if len(cr.Requests) > 0 {
		cycleT = tsz(cr.Requests[0].T1)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO ntp_cycle (t, server_id, epoch, reason, kiss, has_sample, mult, interval_s) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
ON CONFLICT (server_id, epoch, t) DO NOTHING`,
		cycleT, serverID, epoch, string(cycleReason), cr.Kiss, hasSample, multArg, intervalArg)
	if err != nil {
		return fmt.Errorf("store: insert cycle: %w", err)
	}
	if tag.RowsAffected() == 0 {
		// Already written by an earlier attempt.
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("store: commit: %w", err)
		}
		return nil
	}

	batch := &pgx.Batch{}
	for i, r := range cr.Requests {
		// Fields the server never supplied are stored as NULL, never as a
		// measured zero. HasHeader and HasTimes (set by ntp) say which
		// fields exist: a malformed reply has neither, a rejected or kiss
		// reply a header but no T2/T3/offset/delay. T4 and rx_src exist
		// whenever a datagram was received (T4 is zero only without one).
		noReply := r.T4 == 0
		noHeader := !r.HasHeader
		noTimes := !r.HasTimes
		batch.Queue(`
INSERT INTO ntp_request (t, t_ns, server_id, epoch, seq, addr, t1, t2, t3, t4, offset_ns, delay_ns, li, stratum,
  poll, precision, root_delay_ns, root_disp_ns, refid, kiss, unsync, reject, tx_src, rx_src, selected)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)`,
			tsz(r.T1), r.T1, serverID, epoch, int16(i), addr, r.T1,
			nullIf(noTimes, r.T2), nullIf(noTimes, r.T3), nullIf(noReply, r.T4),
			nullIf(noTimes, r.OffsetNs), nullIf(noTimes, r.DelayNs),
			nullIf(noHeader, int16(r.LI)), nullIf(noHeader, int16(r.Stratum)),
			nullIf(noHeader, int16(r.Poll)), nullIf(noHeader, int16(r.Precision)),
			nullIf(noHeader, r.RootDelayNs), nullIf(noHeader, r.RootDispNs),
			refIDBytes(noHeader, r.RefID), r.Kiss, nullIf(noHeader, r.Unsync),
			string(r.Reject), r.TxSrc.String(), nullIf(noReply, r.RxSrc.String()), i == cr.Best)
	}

	if hasSample {
		b := cr.Requests[cr.Best]
		batch.Queue(`
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns, root_delay_ns,
  root_disp_ns, stratum, li, refid, unsync, tx_src, rx_src)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
ON CONFLICT (server_id, t) DO NOTHING`,
			tsz(b.T1), b.T1, serverID, epoch, *addr, b.OffsetNs, b.DelayNs, b.UncertaintyNs(), b.RootDelayNs,
			b.RootDispNs, int16(b.Stratum), int16(b.LI), b.RefID[:], b.Unsync, b.TxSrc.String(), b.RxSrc.String())
	}

	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("store: insert cycle: %w", err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("store: insert cycle: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit: %w", err)
	}
	return nil
}

// InsertHostClock stores one kernel clock reading.
func (s *Store) InsertHostClock(ctx context.Context, r hostclock.Reading) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO host_clock (t, t_ns, status, synced, maxerror_us, esterror_us, offset_ns, freq_ppb, tai)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		tsz(r.AtNs), r.AtNs, r.Status, r.Synced, r.MaxErrorUs, r.EstErrorUs, r.OffsetNs, r.FreqPPB, r.TAI)
	if err != nil {
		return fmt.Errorf("store: insert host clock: %w", err)
	}
	return nil
}

// LatestHostClock returns the newest reading; ok is false when there is none.
func (s *Store) LatestHostClock(ctx context.Context) (hostclock.Reading, bool, error) {
	var r hostclock.Reading
	err := s.pool.QueryRow(ctx, `
SELECT t_ns, status, synced, maxerror_us, esterror_us, offset_ns, freq_ppb, tai
FROM host_clock ORDER BY t DESC, t_ns DESC LIMIT 1`).
		Scan(&r.AtNs, &r.Status, &r.Synced, &r.MaxErrorUs, &r.EstErrorUs, &r.OffsetNs, &r.FreqPPB, &r.TAI)
	if errors.Is(err, pgx.ErrNoRows) {
		return hostclock.Reading{}, false, nil
	}
	if err != nil {
		return hostclock.Reading{}, false, fmt.Errorf("store: latest host clock: %w", err)
	}
	return r, true, nil
}

// sampleCols are the ntp_sample columns scanSampleRow reads, in order.
const sampleCols = `t_ns, offset_ns, delay_ns, uncertainty_ns, root_delay_ns, root_disp_ns, stratum, li, refid, unsync, tx_src, rx_src`

// scanSampleRow scans one row of sampleCols.
func scanSampleRow(row pgx.Row) (SampleRow, error) {
	var r SampleRow
	var stratum, li int16
	var refid []byte
	if err := row.Scan(&r.TNs, &r.OffsetNs, &r.DelayNs, &r.UncertaintyNs, &r.RootDelayNs, &r.RootDispNs,
		&stratum, &li, &refid, &r.Unsync, &r.TxSrc, &r.RxSrc); err != nil {
		return SampleRow{}, err
	}
	r.Stratum, r.LI = uint8(stratum), uint8(li)
	var id [4]byte
	copy(id[:], refid)
	r.RefID = renderRefID(r.Stratum, id)
	return r, nil
}

// Samples returns a server's samples with fromNs <= t_ns < toNs, oldest first.
// The t bounds only let TimescaleDB prune chunks; timestamptz has microsecond
// resolution, so the upper bound is widened by 1 µs and the exact int64
// t_ns predicates decide membership.
func (s *Store) Samples(ctx context.Context, serverID int64, fromNs, toNs int64) ([]SampleRow, error) {
	rows, err := s.pool.Query(ctx, `
SELECT `+sampleCols+`
FROM ntp_sample
WHERE server_id=$1 AND t >= $2 AND t < $3 AND t_ns >= $4 AND t_ns < $5
ORDER BY t_ns`,
		serverID, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: samples: %w", err)
	}
	defer rows.Close()
	var out []SampleRow
	for rows.Next() {
		r, err := scanSampleRow(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan sample: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// LatestTimestampSources returns the tx and rx timestamp sources of the
// newest sample (ordered by the indexed t, with t_ns breaking microsecond ties), or "", "" when there is none.
func (s *Store) LatestTimestampSources(ctx context.Context) (tx, rx string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT tx_src, rx_src FROM ntp_sample ORDER BY t DESC, t_ns DESC LIMIT 1`).Scan(&tx, &rx)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", fmt.Errorf("store: latest timestamp sources: %w", err)
	}
	return tx, rx, nil
}
