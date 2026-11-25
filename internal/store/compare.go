package store

import (
	"context"
	"fmt"
	"sort"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/compare"
	"sixtopia.net/ticktrace/internal/scheduler"
)

// midpoint returns floor((a+b)/2) exactly, without overflowing int64.
// Arithmetic shifts floor toward negative infinity, and the two low bits
// add to a carry of 0 or 1 (the sum of the low bits is 0, 1 or 2).
//
// Rounding rationale: the burst centre is only used for the 10 s window
// membership test, so sub-nanosecond rounding can change membership only
// for a centre exactly 0.5 ns from a window boundary.
func midpoint(a, b int64) int64 {
	return a>>1 + b>>1 + ((a&1)+(b&1))>>1
}

// EpochSamples returns every ntp_sample row of the given epoch as a
// compare.Sample, one per cycle (a server probed at a sub-epoch interval
// has several), ordered by server and time. CenterNs is the burst centre
// floor((min t1 + max t4)/2) over the ntp_request rows of that sample's
// own cycle with both t1 and t4 present; TxUser is tx_src = 'user'.
// Choosing one sample per server (minimum delay) is the comparer's job
// (compare.SelectEpoch).
//
// The requests of a cycle are numbered from seq 0 and a server's cycles
// never overlap, so a request belongs to the cycle of the latest seq 0
// request at or before it, and a sample to the cycle of its selected
// request (t1 = the sample's t_ns). A sample whose cycle has no request
// with both stamps (not expected) is skipped without logging; the comparer
// then records no_sample for its server if nothing else remains.
func (s *Store) EpochSamples(ctx context.Context, epoch int64) ([]compare.Sample, error) {
	// Time bounds let the hypertable exclude chunks (neither table has an
	// epoch index); epoch equality stays the authoritative filter. Rows of
	// epoch k lie within the epoch; the margin of one epoch before and
	// after only guards against clock steps.
	lo := tsz(scheduler.Start(epoch) - int64(scheduler.Epoch))
	hi := tsz(scheduler.Start(epoch) + 2*int64(scheduler.Epoch))
	type req struct {
		server, t1 int64
		seq        int16
		t4         *int64
	}
	rrows, err := s.pool.Query(ctx, `
SELECT server_id, seq, t1, t4 FROM ntp_request
WHERE epoch = $1::bigint AND t >= $2 AND t < $3 AND t1 IS NOT NULL
ORDER BY server_id, t_ns, seq`, epoch, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: epoch samples: %w", err)
	}
	reqs, err := pgx.CollectRows(rrows, func(r pgx.CollectableRow) (req, error) {
		var q req
		err := r.Scan(&q.server, &q.seq, &q.t1, &q.t4)
		return q, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: epoch samples: %w", err)
	}
	// Cycle starts: the seq 0 requests of each server, ascending (rows are
	// ordered by server and time).
	starts := map[int64][]int64{}
	for _, q := range reqs {
		if q.seq == 0 {
			starts[q.server] = append(starts[q.server], q.t1)
		}
	}
	// cycleOf maps a request to its cycle: the last start at or before it
	// (the first cycle for a request before every start).
	type key struct{ server, i int64 }
	cycleOf := func(server, t1 int64) int64 {
		st := starts[server]
		i := sort.Search(len(st), func(i int) bool { return st[i] > t1 }) - 1
		return int64(max(i, 0))
	}
	type span struct {
		lo, hi int64 // min t1, max t4 of the requests with both stamps
		ok     bool
	}
	spans := map[key]span{}
	for _, q := range reqs {
		if q.t4 == nil {
			continue
		}
		k := key{q.server, cycleOf(q.server, q.t1)}
		sp := spans[k]
		if !sp.ok || q.t1 < sp.lo {
			sp.lo = q.t1
		}
		if !sp.ok || *q.t4 > sp.hi {
			sp.hi = *q.t4
		}
		sp.ok = true
		spans[k] = sp
	}

	rows, err := s.pool.Query(ctx, `
SELECT server_id, t_ns, offset_ns, delay_ns, uncertainty_ns, stratum, li, tx_src = 'user'
FROM ntp_sample
WHERE epoch = $1::bigint AND t >= $2 AND t < $3
ORDER BY server_id, t_ns`, epoch, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: epoch samples: %w", err)
	}
	defer rows.Close()
	var out []compare.Sample
	for rows.Next() {
		var smp compare.Sample
		var stratum, li int16
		if err := rows.Scan(&smp.ServerID, &smp.TNs, &smp.OffsetNs, &smp.DelayNs, &smp.UncertaintyNs, &stratum, &li, &smp.TxUser); err != nil {
			return nil, fmt.Errorf("store: epoch samples: %w", err)
		}
		sp := spans[key{smp.ServerID, cycleOf(smp.ServerID, smp.TNs)}]
		if !sp.ok {
			continue
		}
		smp.Stratum, smp.LI = uint8(stratum), uint8(li)
		smp.CenterNs = midpoint(sp.lo, sp.hi)
		out = append(out, smp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: epoch samples: %w", err)
	}
	return out, nil
}

// ComparisonRow is one stored comparison result. DeltaNs and UNs are nil for
// a gap, in which case Reason says why.
type ComparisonRow struct {
	Epoch, TNs, ServerID int64
	Mode                 string
	RefServerID          *int64
	DeltaNs, UNs         *int64
	Reason               string
	Members              int
	// Samples is the number of samples the server had in the epoch (the
	// comparison uses the minimum-delay one); 0 when unknown (rows written
	// before it was recorded, or gap rows without a sample).
	Samples int
}

// samplesArg stores a sample count, NULL when unknown (0).
func samplesArg(n int) any {
	if n <= 0 {
		return nil
	}
	return int16(min(n, 32767))
}

// UpsertComparisons writes rows in one batch; a row with the same
// (server_id, mode, epoch, t) is replaced, so recomputation fills gaps.
func (s *Store) UpsertComparisons(ctx context.Context, rows []ComparisonRow) error {
	if len(rows) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, r := range rows {
		b.Queue(`
INSERT INTO comparison (t, t_ns, epoch, server_id, mode, ref_server_id, delta_ns, u_ns, reason, members, samples)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint, $7::bigint, $8::bigint, $9, $10::int, $11::smallint)
ON CONFLICT (server_id, mode, epoch, t) DO UPDATE SET
  t_ns = EXCLUDED.t_ns, ref_server_id = EXCLUDED.ref_server_id, delta_ns = EXCLUDED.delta_ns,
  u_ns = EXCLUDED.u_ns, reason = EXCLUDED.reason, members = EXCLUDED.members, samples = EXCLUDED.samples`,
			tsz(r.TNs), r.TNs, r.Epoch, r.ServerID, r.Mode, r.RefServerID, r.DeltaNs, r.UNs, r.Reason, r.Members, samplesArg(r.Samples))
	}
	br := s.pool.SendBatch(ctx, b)
	for range rows {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return fmt.Errorf("store: upsert comparisons: %w", err)
		}
	}
	if err := br.Close(); err != nil {
		return fmt.Errorf("store: upsert comparisons: %w", err)
	}
	return nil
}

// Comparisons returns a server's results of one mode with t_ns in
// [fromNs, toNs), ascending.
func (s *Store) Comparisons(ctx context.Context, serverID int64, mode string, fromNs, toNs int64) ([]ComparisonRow, error) {
	rows, err := s.pool.Query(ctx, `
SELECT epoch, t_ns, server_id, mode, ref_server_id, delta_ns, u_ns, reason, members, COALESCE(samples, 0)
FROM comparison
WHERE server_id = $1::bigint AND mode = $2 AND t >= $3 AND t <= $4 AND t_ns >= $5::bigint AND t_ns < $6::bigint
ORDER BY t_ns`, serverID, mode, tsz(fromNs), tsz(toNs), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: comparisons: %w", err)
	}
	defer rows.Close()
	var out []ComparisonRow
	for rows.Next() {
		var r ComparisonRow
		if err := rows.Scan(&r.Epoch, &r.TNs, &r.ServerID, &r.Mode, &r.RefServerID, &r.DeltaNs, &r.UNs, &r.Reason, &r.Members, &r.Samples); err != nil {
			return nil, fmt.Errorf("store: comparisons: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: comparisons: %w", err)
	}
	return out, nil
}

// LastComparisonEpoch returns the highest epoch with a stored comparison.
func (s *Store) LastComparisonEpoch(ctx context.Context) (int64, bool, error) {
	var k *int64
	if err := s.pool.QueryRow(ctx, `SELECT max(epoch) FROM comparison`).Scan(&k); err != nil {
		return 0, false, fmt.Errorf("store: last comparison epoch: %w", err)
	}
	if k == nil {
		return 0, false, nil
	}
	return *k, true, nil
}

// EpochCycles returns the IDs, ascending, of the servers with an ntp_cycle
// row in the given epoch, i.e. those the collector attempted to probe
// (including failed attempts). Time-bounded like EpochSamples.
func (s *Store) EpochCycles(ctx context.Context, epoch int64) ([]int64, error) {
	lo := tsz(scheduler.Start(epoch) - int64(scheduler.Epoch))
	hi := tsz(scheduler.Start(epoch) + 2*int64(scheduler.Epoch))
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT server_id FROM ntp_cycle
WHERE epoch = $1::bigint AND t >= $2 AND t < $3
ORDER BY server_id`, epoch, lo, hi)
	if err != nil {
		return nil, fmt.Errorf("store: epoch cycles: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("store: epoch cycles: %w", err)
	}
	return ids, nil
}

// EpochsMissingComparisons returns up to limit epochs, oldest first, with
// an ntp_sample row (t in [fromNs, toNs)) of some server that has no
// mode-ensemble comparison row for that server and epoch. Mode ensemble
// always emits a row per sampled server, so a partially flushed epoch (one
// server's sample written after the epoch was computed) is returned again
// and recomputed as a whole. Only samples the comparer can use count: the
// server must also have an ntp_request of the epoch with t1 and t4 (as in
// EpochSamples), otherwise such an epoch would be returned forever.
//
// The comparison and request scans are bounded to [fromNs − 2 epochs,
// toNs + 2 epochs), which covers the epoch start (comparison t) and the
// requests of every such sample, including the one-epoch clock-step margin
// of EpochSamples.
func (s *Store) EpochsMissingComparisons(ctx context.Context, fromNs, toNs int64, limit int) ([]int64, error) {
	margin := 2 * int64(scheduler.Epoch)
	rows, err := s.pool.Query(ctx, `
WITH sm AS (SELECT DISTINCT epoch, server_id FROM ntp_sample WHERE t >= $1 AND t < $2),
     rq AS (SELECT DISTINCT epoch, server_id FROM ntp_request
            WHERE t >= $3 AND t < $4 AND t1 IS NOT NULL AND t4 IS NOT NULL),
     c AS (SELECT DISTINCT epoch, server_id FROM comparison
           WHERE mode = 'ensemble' AND t >= $3 AND t < $4)
SELECT DISTINCT sm.epoch
FROM sm
JOIN rq ON rq.epoch = sm.epoch AND rq.server_id = sm.server_id
LEFT JOIN c ON c.epoch = sm.epoch AND c.server_id = sm.server_id
WHERE c.epoch IS NULL
ORDER BY sm.epoch
LIMIT $5::int`, tsz(fromNs), tsz(toNs), tsz(fromNs-margin), tsz(toNs+margin), limit)
	if err != nil {
		return nil, fmt.Errorf("store: epochs missing comparisons: %w", err)
	}
	ks, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("store: epochs missing comparisons: %w", err)
	}
	return ks, nil
}
