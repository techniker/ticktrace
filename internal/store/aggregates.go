package store

import (
	"context"
	"fmt"
)

// AggRow is one bucket of a continuous aggregate. The "minimum delay" fields
// follow clock-filter semantics: the offset and delay of the sample with the
// smallest delay in the bucket. For comparison aggregates they are the Δ and
// u of the row with the smallest u.
type AggRow struct {
	BucketNs         int64  // bucket start, Unix ns
	N                int64  // rows aggregated
	MinNs, MaxNs     int64  // min and max of the offset (comparison: Δ)
	MeanNs           string // numeric average as an exact decimal string
	MinDelayOffsetNs int64  // θ of the minimum-delay sample (comparison: Δ of the minimum-u row)
	MinDelayNs       int64  // its δ (comparison: its u)
}

var aggViews = map[string]struct{ sample, comparison string }{
	"1m": {"ntp_sample_1m", "comparison_1m"},
	"1h": {"ntp_sample_1h", "comparison_1h"},
}

const aggCols = `(extract(epoch from bucket)::numeric * 1000000000)::bigint, n::bigint, mn, mx, trim_scale(round(total::numeric / n, 6))::text, mind_offset, mind_delay`

// SampleAgg returns the NTP sample aggregate of one server for buckets whose
// start lies in [fromNs, toNs), ascending. bucket is "1m" or "1h".
func (s *Store) SampleAgg(ctx context.Context, serverID int64, bucket string, fromNs, toNs int64) ([]AggRow, error) {
	v, ok := aggViews[bucket]
	if !ok {
		return nil, fmt.Errorf("store: unknown aggregate bucket %q", bucket)
	}
	return s.queryAgg(ctx, `SELECT `+aggCols+` FROM `+v.sample+`
WHERE server_id = $1::bigint AND bucket >= $2 AND bucket < $3 ORDER BY bucket`,
		serverID, tsz(fromNs), tsz(toNs))
}

// ComparisonAggRow is one bucket of a comparison aggregate. Buckets are
// split per reference server: RefServerID is the reference of mode
// reference rows (after a reference change a bucket can appear once per
// reference) and nil for mode ensemble.
type ComparisonAggRow struct {
	AggRow
	RefServerID *int64
}

// ComparisonAgg returns the comparison aggregate of one server and mode for
// buckets whose start lies in [fromNs, toNs), ascending by bucket, then by
// reference server. Gap rows (no Δ) are not part of the aggregate. bucket is
// "1m" or "1h".
func (s *Store) ComparisonAgg(ctx context.Context, serverID int64, mode, bucket string, fromNs, toNs int64) ([]ComparisonAggRow, error) {
	v, ok := aggViews[bucket]
	if !ok {
		return nil, fmt.Errorf("store: unknown aggregate bucket %q", bucket)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+aggCols+`, ref_server_id FROM `+v.comparison+`
WHERE server_id = $1::bigint AND mode = $2 AND bucket >= $3 AND bucket < $4 ORDER BY bucket, ref_server_id NULLS FIRST`,
		serverID, mode, tsz(fromNs), tsz(toNs))
	if err != nil {
		return nil, fmt.Errorf("store: aggregate: %w", err)
	}
	defer rows.Close()
	var out []ComparisonAggRow
	for rows.Next() {
		var r ComparisonAggRow
		if err := rows.Scan(&r.BucketNs, &r.N, &r.MinNs, &r.MaxNs, &r.MeanNs, &r.MinDelayOffsetNs, &r.MinDelayNs, &r.RefServerID); err != nil {
			return nil, fmt.Errorf("store: aggregate scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: aggregate: %w", err)
	}
	return out, nil
}

func (s *Store) queryAgg(ctx context.Context, q string, args ...any) ([]AggRow, error) {
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: aggregate: %w", err)
	}
	defer rows.Close()
	var out []AggRow
	for rows.Next() {
		var r AggRow
		if err := rows.Scan(&r.BucketNs, &r.N, &r.MinNs, &r.MaxNs, &r.MeanNs, &r.MinDelayOffsetNs, &r.MinDelayNs); err != nil {
			return nil, fmt.Errorf("store: aggregate scan: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: aggregate: %w", err)
	}
	return out, nil
}
