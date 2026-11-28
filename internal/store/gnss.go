package store

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
)

// The GNSS signal environment (internal/gnssenv): observations per
// satellite, the history files read, the C/N0 baseline, the analysis
// state, events and the precomputed sky maps.

// GNSS observation sources.
const (
	GNSSSourcePoll    = "poll"
	GNSSSourceHistory = "history"
)

// GNSS sky cells: 5° of elevation by 10° of azimuth; elevation 90 joins
// the top bin. Every query bins with the same expressions.
const (
	GNSSCellElDeg = 5
	GNSSCellAzDeg = 10
	GNSSElBins    = 90 / GNSSCellElDeg
	GNSSAzBins    = 360 / GNSSCellAzDeg
	// GNSSFallbackAz is the az_bin of a system's elevation-bin baseline.
	GNSSFallbackAz = -1
)

const elBinSQL = `LEAST(elevation / 5, 17)`
const azBinSQL = `((azimuth / 10) % 36)`

// GNSSObs is one satellite at one time. PRRes is the device's raw
// pseudorange residual (poll rows only).
type GNSSObs struct {
	TNs             int64
	System          string
	SV, Az, El, CN0 int
	Locked          bool
	PRRes           *int
	Source          string
}

const insertGNSSObsSQL = `
INSERT INTO gnss_obs (t, server_id, system, sv, azimuth, elevation, cn0, locked, pr_res, source)
SELECT u.t, $1, u.system, u.sv, u.az, u.el, u.cn0, u.locked, u.pr, u.src
FROM unnest($2::timestamptz[], $3::text[], $4::int2[], $5::int2[], $6::int2[], $7::int2[], $8::bool[], $9::int4[], $10::text[])
  AS u(t, system, sv, az, el, cn0, locked, pr, src)
ON CONFLICT DO NOTHING`

func gnssObsArgs(serverID int64, obs []GNSSObs) []any {
	n := len(obs)
	ts, sys, src := make([]time.Time, n), make([]string, n), make([]string, n)
	sv, az, el, cn := make([]int16, n), make([]int16, n), make([]int16, n), make([]int16, n)
	locked, pr := make([]bool, n), make([]*int32, n)
	for i, o := range obs {
		ts[i], sys[i], src[i] = tsz(o.TNs), o.System, o.Source
		sv[i], az[i], el[i], cn[i] = int16(o.SV), int16(o.Az), int16(o.El), int16(o.CN0)
		locked[i] = o.Locked
		if o.PRRes != nil {
			v := int32(*o.PRRes)
			pr[i] = &v
		}
	}
	return []any{serverID, ts, sys, sv, az, el, cn, locked, pr, src}
}

// GNSSHistoryGap is how close to a poll a history record may be and still
// be dropped: the sky history only fills the gaps between polls. The unit
// records about every 61 s and the poller polls about every 60 s, so
// without this nearly every minute would be stored twice.
const GNSSHistoryGap = 30 * time.Second

// insertGNSSHistorySQL inserts the history rows whose time has no poll row
// of the server within ±GNSSHistoryGap (the (server_id, t) prefix of the
// unique index serves the lookup).
const insertGNSSHistorySQL = `
INSERT INTO gnss_obs (t, server_id, system, sv, azimuth, elevation, cn0, locked, pr_res, source)
SELECT u.t, $1, u.system, u.sv, u.az, u.el, u.cn0, u.locked, u.pr, u.src
FROM unnest($2::timestamptz[], $3::text[], $4::int2[], $5::int2[], $6::int2[], $7::int2[], $8::bool[], $9::int4[], $10::text[])
  AS u(t, system, sv, az, el, cn0, locked, pr, src)
WHERE NOT EXISTS (SELECT 1 FROM gnss_obs p WHERE p.server_id = $1 AND p.source = 'poll'
  AND p.t BETWEEN u.t - interval '30 seconds' AND u.t + interval '30 seconds')
ON CONFLICT DO NOTHING`

// queueGNSSObs queues a poll's observations. History rows within
// ±GNSSHistoryGap of the poll (read while the poll was running, before its
// rows existed) are removed first: a poll always wins over the history.
func queueGNSSObs(b *pgx.Batch, serverID int64, obs []GNSSObs) {
	times := map[int64]bool{}
	for _, o := range obs {
		times[o.TNs] = true
	}
	for t := range times {
		b.Queue(`DELETE FROM gnss_obs WHERE server_id = $1 AND source = 'history' AND t BETWEEN $2 AND $3`,
			serverID, tsz(t-int64(GNSSHistoryGap)), tsz(t+int64(GNSSHistoryGap)))
	}
	b.Queue(insertGNSSObsSQL, gnssObsArgs(serverID, obs)...)
}

// InsertGNSSHistory writes observations read from the unit's sky history
// where they fill a gap: a record with a poll of the server within
// ±GNSSHistoryGap is dropped, and rows already stored (same server, time,
// system and satellite) are left alone. The earliest inserted time is remembered (gnss_env_state
// backfill_ns), so the analysis computes the index for history rows behind
// its cursor. Returns the number of rows inserted.
func (s *Store) InsertGNSSHistory(ctx context.Context, serverID int64, obs []GNSSObs) (int, error) {
	if len(obs) == 0 {
		return 0, nil
	}
	var n int
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var minT *time.Time
		err := tx.QueryRow(ctx, `WITH ins AS (`+insertGNSSHistorySQL+` RETURNING t) SELECT count(*), min(t) FROM ins`,
			gnssObsArgs(serverID, obs)...).Scan(&n, &minT)
		if err != nil {
			return err
		}
		if n == 0 || minT == nil {
			return nil
		}
		_, err = tx.Exec(ctx, `
INSERT INTO gnss_env_state (server_id, backfill_ns) VALUES ($1, $2)
ON CONFLICT (server_id) DO UPDATE SET backfill_ns = CASE WHEN gnss_env_state.backfill_ns = 0 THEN EXCLUDED.backfill_ns
  ELSE LEAST(gnss_env_state.backfill_ns, EXCLUDED.backfill_ns) END`, serverID, minT.UnixNano())
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("store: insert gnss history: %w", err)
	}
	return n, nil
}

// GNSSHistoryFiles returns the history files read for a server and whether
// each was complete when read.
func (s *Store) GNSSHistoryFiles(ctx context.Context, serverID int64) (map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `SELECT file_id, complete FROM gnss_history_file WHERE server_id=$1`, serverID)
	if err != nil {
		return nil, fmt.Errorf("store: gnss history files: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var c bool
		if err := rows.Scan(&id, &c); err != nil {
			return nil, fmt.Errorf("store: scan gnss history file: %w", err)
		}
		out[id] = c
	}
	return out, rows.Err()
}

// MarkGNSSHistoryFile records that a history file was read (complete:
// never read again).
func (s *Store) MarkGNSSHistoryFile(ctx context.Context, serverID int64, id string, complete bool, atNs int64) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO gnss_history_file (server_id, file_id, complete, read_ns) VALUES ($1,$2,$3,$4)
ON CONFLICT (server_id, file_id) DO UPDATE SET complete=EXCLUDED.complete, read_ns=EXCLUDED.read_ns`,
		serverID, id, complete, atNs)
	if err != nil {
		return fmt.Errorf("store: mark gnss history file: %w", err)
	}
	return nil
}

// GNSSObsRange returns the observations with from <= t < to and an
// elevation of at least minEl, oldest first (system "" = all systems).
func (s *Store) GNSSObsRange(ctx context.Context, serverID, fromNs, toNs int64, minEl int, system string) ([]GNSSObs, error) {
	rows, err := s.pool.Query(ctx, `
SELECT t, system, sv, azimuth, elevation, cn0, locked, pr_res, source FROM gnss_obs
WHERE server_id=$1 AND t >= $2 AND t < $3 AND elevation >= $4 AND ($5 = '' OR system = $5)
ORDER BY t, system, sv`, serverID, tsz(fromNs), tsz(toNs), minEl, system)
	if err != nil {
		return nil, fmt.Errorf("store: gnss obs: %w", err)
	}
	defer rows.Close()
	var out []GNSSObs
	for rows.Next() {
		var o GNSSObs
		var t time.Time
		var sv, az, el, cn int16
		var pr *int32
		if err := rows.Scan(&t, &o.System, &sv, &az, &el, &cn, &o.Locked, &pr, &o.Source); err != nil {
			return nil, fmt.Errorf("store: scan gnss obs: %w", err)
		}
		o.TNs, o.SV, o.Az, o.El, o.CN0 = t.UnixNano(), int(sv), int(az), int(el), int(cn)
		if pr != nil {
			v := int(*pr)
			o.PRRes = &v
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// GNSSFirstObs returns the time of a server's oldest observation.
func (s *Store) GNSSFirstObs(ctx context.Context, serverID int64) (int64, bool, error) {
	var t *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT min(t) FROM gnss_obs WHERE server_id=$1`, serverID).Scan(&t); err != nil {
		return 0, false, fmt.Errorf("store: gnss first obs: %w", err)
	}
	if t == nil {
		return 0, false, nil
	}
	return t.UnixNano(), true, nil
}

// GNSSBaselineCell is the median C/N0 of the locked satellites of a system
// in one sky cell (AzBin GNSSFallbackAz: the whole elevation bin) and the
// number of observations behind it.
type GNSSBaselineCell struct {
	System       string
	ElBin, AzBin int
	CN0          float64
	N            int
}

// RecomputeGNSSBaseline replaces a server's baseline with the medians of
// its locked observations with from <= t < to.
func (s *Store) RecomputeGNSSBaseline(ctx context.Context, serverID, fromNs, toNs int64) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM gnss_baseline WHERE server_id=$1`, serverID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
WITH o AS (
  SELECT system, `+elBinSQL+` AS el_bin, `+azBinSQL+` AS az_bin, cn0 FROM gnss_obs
  WHERE server_id=$1 AND t >= $2 AND t < $3 AND locked AND elevation >= 0)
INSERT INTO gnss_baseline (server_id, system, el_bin, az_bin, cn0, n)
SELECT $1, system, el_bin, az_bin, percentile_cont(0.5) WITHIN GROUP (ORDER BY cn0), count(*) FROM o GROUP BY system, el_bin, az_bin
UNION ALL
SELECT $1, system, el_bin, -1, percentile_cont(0.5) WITHIN GROUP (ORDER BY cn0), count(*) FROM o GROUP BY system, el_bin`,
			serverID, tsz(fromNs), tsz(toNs))
		return err
	})
	if err != nil {
		return fmt.Errorf("store: recompute gnss baseline: %w", err)
	}
	return nil
}

// GNSSBaseline returns a server's baseline cells.
func (s *Store) GNSSBaseline(ctx context.Context, serverID int64) ([]GNSSBaselineCell, error) {
	rows, err := s.pool.Query(ctx, `SELECT system, el_bin, az_bin, cn0, n FROM gnss_baseline WHERE server_id=$1
ORDER BY system, el_bin, az_bin`, serverID)
	if err != nil {
		return nil, fmt.Errorf("store: gnss baseline: %w", err)
	}
	defer rows.Close()
	var out []GNSSBaselineCell
	for rows.Next() {
		var c GNSSBaselineCell
		var el, az int16
		var cn float32
		var n int32
		if err := rows.Scan(&c.System, &el, &az, &cn, &n); err != nil {
			return nil, fmt.Errorf("store: scan gnss baseline: %w", err)
		}
		c.ElBin, c.AzBin, c.CN0, c.N = int(el), int(az), float64(cn), int(n)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GNSSCellStat summarises one system's observations in one sky cell over a
// window: all observations (elevation >= 0), the locked ones, their median
// C/N0 (nil without locked ones) and the RMS of the raw pseudorange
// residuals of locked poll rows (nil without any).
type GNSSCellStat struct {
	System       string
	ElBin, AzBin int
	N, NLocked   int
	MedianCN0    *float64
	PRResRMS     *float64
	PRResN       int
}

// GNSSCellStats returns the cell statistics of the window from <= t < to.
func (s *Store) GNSSCellStats(ctx context.Context, serverID, fromNs, toNs int64) ([]GNSSCellStat, error) {
	rows, err := s.pool.Query(ctx, `
SELECT system, `+elBinSQL+` AS el_bin, `+azBinSQL+` AS az_bin, count(*), count(*) FILTER (WHERE locked),
  percentile_cont(0.5) WITHIN GROUP (ORDER BY cn0) FILTER (WHERE locked),
  sqrt(avg(pr_res::float8 * pr_res::float8) FILTER (WHERE locked AND source = 'poll' AND pr_res IS NOT NULL)),
  count(*) FILTER (WHERE locked AND source = 'poll' AND pr_res IS NOT NULL)
FROM gnss_obs WHERE server_id=$1 AND t >= $2 AND t < $3 AND elevation >= 0
GROUP BY 1, 2, 3 ORDER BY 1, 2, 3`, serverID, tsz(fromNs), tsz(toNs))
	if err != nil {
		return nil, fmt.Errorf("store: gnss cell stats: %w", err)
	}
	defer rows.Close()
	var out []GNSSCellStat
	for rows.Next() {
		var c GNSSCellStat
		var el, az int32
		var n, nl, prn int64
		if err := rows.Scan(&c.System, &el, &az, &n, &nl, &c.MedianCN0, &c.PRResRMS, &prn); err != nil {
			return nil, fmt.Errorf("store: scan gnss cell stat: %w", err)
		}
		c.ElBin, c.AzBin, c.N, c.NLocked, c.PRResN = int(el), int(az), int(n), int(nl), int(prn)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GNSSElBinStat is the 90th percentile C/N0 of a system's locked
// observations in one elevation bin across all azimuths: the clear-sky
// reference of the sky map.
type GNSSElBinStat struct {
	System string
	ElBin  int
	P90    float64
	N      int
}

// GNSSElBinP90 returns the clear-sky references of the window.
func (s *Store) GNSSElBinP90(ctx context.Context, serverID, fromNs, toNs int64) ([]GNSSElBinStat, error) {
	rows, err := s.pool.Query(ctx, `
SELECT system, `+elBinSQL+` AS el_bin, percentile_cont(0.9) WITHIN GROUP (ORDER BY cn0), count(*)
FROM gnss_obs WHERE server_id=$1 AND t >= $2 AND t < $3 AND elevation >= 0 AND locked
GROUP BY 1, 2 ORDER BY 1, 2`, serverID, tsz(fromNs), tsz(toNs))
	if err != nil {
		return nil, fmt.Errorf("store: gnss elevation p90: %w", err)
	}
	defer rows.Close()
	var out []GNSSElBinStat
	for rows.Next() {
		var c GNSSElBinStat
		var el int32
		var n int64
		if err := rows.Scan(&c.System, &el, &c.P90, &n); err != nil {
			return nil, fmt.Errorf("store: scan gnss elevation p90: %w", err)
		}
		c.ElBin, c.N = int(el), int(n)
		out = append(out, c)
	}
	return out, rows.Err()
}

// GNSSSatResidual is one satellite's median C/N0 deviation from the
// baseline over a window.
type GNSSSatResidual struct {
	System   string
	SV       int
	MedianDB float64
	N        int
}

// GNSSSatResiduals returns the median deviation from the baseline per
// satellite (locked, elevation >= minEl) with from <= t < to. A cell's
// baseline counts with at least minN observations, else its elevation
// bin's.
func (s *Store) GNSSSatResiduals(ctx context.Context, serverID, fromNs, toNs int64, minEl, minN int) ([]GNSSSatResidual, error) {
	rows, err := s.pool.Query(ctx, `
SELECT o.system, o.sv, percentile_cont(0.5) WITHIN GROUP (ORDER BY o.cn0 - COALESCE(c.cn0, f.cn0)), count(*)
FROM gnss_obs o
LEFT JOIN gnss_baseline c ON c.server_id = o.server_id AND c.system = o.system
  AND c.el_bin = LEAST(o.elevation / 5, 17) AND c.az_bin = ((o.azimuth / 10) % 36) AND c.n >= $5
LEFT JOIN gnss_baseline f ON f.server_id = o.server_id AND f.system = o.system
  AND f.el_bin = LEAST(o.elevation / 5, 17) AND f.az_bin = -1 AND f.n >= $5
WHERE o.server_id=$1 AND o.t >= $2 AND o.t < $3 AND o.locked AND o.elevation >= $4
  AND COALESCE(c.cn0, f.cn0) IS NOT NULL
GROUP BY 1, 2 ORDER BY 1, 2`, serverID, tsz(fromNs), tsz(toNs), minEl, minN)
	if err != nil {
		return nil, fmt.Errorf("store: gnss satellite residuals: %w", err)
	}
	defer rows.Close()
	var out []GNSSSatResidual
	for rows.Next() {
		var r GNSSSatResidual
		var sv int16
		var n int64
		if err := rows.Scan(&r.System, &sv, &r.MedianDB, &n); err != nil {
			return nil, fmt.Errorf("store: scan gnss satellite residual: %w", err)
		}
		r.SV, r.N = int(sv), int(n)
		out = append(out, r)
	}
	return out, rows.Err()
}

// GNSSObsTime is one observation time and whether it came from a poll.
type GNSSObsTime struct {
	TNs  int64
	Poll bool
}

// GNSSObsTimes returns the distinct observation times with from <= t < to,
// oldest first.
func (s *Store) GNSSObsTimes(ctx context.Context, serverID, fromNs, toNs int64) ([]GNSSObsTime, error) {
	rows, err := s.pool.Query(ctx, `SELECT t, bool_or(source = 'poll') FROM gnss_obs
WHERE server_id=$1 AND t >= $2 AND t < $3 GROUP BY t ORDER BY t`, serverID, tsz(fromNs), tsz(toNs))
	if err != nil {
		return nil, fmt.Errorf("store: gnss obs times: %w", err)
	}
	defer rows.Close()
	var out []GNSSObsTime
	for rows.Next() {
		var t time.Time
		var o GNSSObsTime
		if err := rows.Scan(&t, &o.Poll); err != nil {
			return nil, fmt.Errorf("store: scan gnss obs time: %w", err)
		}
		o.TNs = t.UnixNano()
		out = append(out, o)
	}
	return out, rows.Err()
}

// GNSSUnindexedTimes returns the observation times with from <= t < to
// that have no interference index value yet.
func (s *Store) GNSSUnindexedTimes(ctx context.Context, serverID, fromNs, toNs int64, key string) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
SELECT DISTINCT o.t FROM gnss_obs o
WHERE o.server_id=$1 AND o.t >= $2 AND o.t < $3
  AND NOT EXISTS (SELECT 1 FROM device_api_metric m WHERE m.server_id=$1 AND m.key=$4 AND m.t = o.t)
ORDER BY 1`, serverID, tsz(fromNs), tsz(toNs), key)
	if err != nil {
		return nil, fmt.Errorf("store: gnss unindexed times: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var t time.Time
		if err := rows.Scan(&t); err != nil {
			return nil, fmt.Errorf("store: scan gnss unindexed time: %w", err)
		}
		out = append(out, t.UnixNano())
	}
	return out, rows.Err()
}

// GNSSEnvState is a server's analysis state (see migration 0015).
type GNSSEnvState struct {
	ServerID     int64
	BaselineNs   int64
	BaselineDays int
	CursorNs     int64
	BackfillNs   int64
	Detector     []byte // JSON
	RhoBase      *float64
}

// GetGNSSEnvState returns a server's analysis state (the zero state when
// there is none).
func (s *Store) GetGNSSEnvState(ctx context.Context, serverID int64) (GNSSEnvState, error) {
	st := GNSSEnvState{ServerID: serverID}
	var days int32
	err := s.pool.QueryRow(ctx, `SELECT baseline_ns, baseline_days, cursor_ns, backfill_ns, detector, rho_base
FROM gnss_env_state WHERE server_id=$1`, serverID).Scan(&st.BaselineNs, &days, &st.CursorNs, &st.BackfillNs, &st.Detector, &st.RhoBase)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, fmt.Errorf("store: get gnss env state: %w", err)
	}
	st.BaselineDays = int(days)
	return st, nil
}

// SaveGNSSEnvState stores the analysis state; backfill_ns is managed by
// InsertGNSSHistory and TakeGNSSBackfill and left alone.
func (s *Store) SaveGNSSEnvState(ctx context.Context, st GNSSEnvState) error {
	det := st.Detector
	if len(det) == 0 {
		det = []byte(`{}`)
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO gnss_env_state (server_id, baseline_ns, baseline_days, cursor_ns, detector, rho_base) VALUES ($1,$2,$3,$4,$5,$6)
ON CONFLICT (server_id) DO UPDATE SET baseline_ns=EXCLUDED.baseline_ns, baseline_days=EXCLUDED.baseline_days,
  cursor_ns=EXCLUDED.cursor_ns, detector=EXCLUDED.detector, rho_base=EXCLUDED.rho_base`,
		st.ServerID, st.BaselineNs, int32(st.BaselineDays), st.CursorNs, det, st.RhoBase)
	if err != nil {
		return fmt.Errorf("store: save gnss env state: %w", err)
	}
	return nil
}

// TakeGNSSBackfill returns and clears the earliest history time inserted
// since the last call (0: none).
func (s *Store) TakeGNSSBackfill(ctx context.Context, serverID int64) (int64, error) {
	var ns int64
	err := s.pool.QueryRow(ctx, `
WITH old AS (SELECT backfill_ns FROM gnss_env_state WHERE server_id=$1 AND backfill_ns > 0 FOR UPDATE)
UPDATE gnss_env_state s SET backfill_ns = 0 FROM old WHERE s.server_id=$1 RETURNING old.backfill_ns`, serverID).Scan(&ns)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: take gnss backfill: %w", err)
	}
	return ns, nil
}

// GNSSEvent is one interference event: open while EndNs is nil.
type GNSSEvent struct {
	ID, ServerID int64
	StartNs      int64
	EndNs        *int64
	LastNs       int64
	WorstDB      float64
	Groups, Seen []string
	Kind         string
	LocksDropped bool
	UsedDropped  bool
	NObs         int
}

const gnssEventCols = `id, server_id, start_ns, end_ns, last_ns, worst_db, groups, groups_seen, kind, locks_dropped, used_dropped, n_obs`

func scanGNSSEvent(row pgx.Row) (GNSSEvent, error) {
	var e GNSSEvent
	var worst float32
	var n int32
	err := row.Scan(&e.ID, &e.ServerID, &e.StartNs, &e.EndNs, &e.LastNs, &worst, &e.Groups, &e.Seen, &e.Kind,
		&e.LocksDropped, &e.UsedDropped, &n)
	// real holds the 0.1 dB value only approximately: round it back.
	e.WorstDB, e.NObs = math.Round(float64(worst)*10)/10, int(n)
	return e, err
}

// SaveGNSSEvent inserts an event (ID 0) or updates it, and returns its id.
func (s *Store) SaveGNSSEvent(ctx context.Context, e GNSSEvent) (int64, error) {
	if e.Groups == nil {
		e.Groups = []string{}
	}
	if e.Seen == nil {
		e.Seen = []string{}
	}
	args := []any{e.ServerID, e.StartNs, e.EndNs, e.LastNs, float32(e.WorstDB), e.Groups, e.Seen, e.Kind,
		e.LocksDropped, e.UsedDropped, int32(e.NObs)}
	if e.ID == 0 {
		var id int64
		err := s.pool.QueryRow(ctx, `INSERT INTO gnss_event (server_id, start_ns, end_ns, last_ns, worst_db, groups, groups_seen,
  kind, locks_dropped, used_dropped, n_obs) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING id`, args...).Scan(&id)
		if err != nil {
			return 0, fmt.Errorf("store: insert gnss event: %w", err)
		}
		return id, nil
	}
	err := s.exec1(ctx, "update gnss event", `UPDATE gnss_event SET start_ns=$2, end_ns=$3, last_ns=$4, worst_db=$5, groups=$6,
  groups_seen=$7, kind=$8, locks_dropped=$9, used_dropped=$10, n_obs=$11 WHERE server_id=$1 AND id=$12`, append(args, e.ID)...)
	return e.ID, err
}

// GNSSEvents returns a server's events that were open at or after sinceNs,
// newest first, at most limit.
func (s *Store) GNSSEvents(ctx context.Context, serverID, sinceNs int64, limit int) ([]GNSSEvent, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+gnssEventCols+` FROM gnss_event
WHERE server_id=$1 AND (end_ns IS NULL OR end_ns >= $2) ORDER BY start_ns DESC, id DESC LIMIT $3`, serverID, sinceNs, limit)
	if err != nil {
		return nil, fmt.Errorf("store: gnss events: %w", err)
	}
	defer rows.Close()
	var out []GNSSEvent
	for rows.Next() {
		e, err := scanGNSSEvent(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan gnss event: %w", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ActiveGNSSEvent returns a server's open event, if any.
func (s *Store) ActiveGNSSEvent(ctx context.Context, serverID int64) (GNSSEvent, bool, error) {
	e, err := scanGNSSEvent(s.pool.QueryRow(ctx, `SELECT `+gnssEventCols+` FROM gnss_event
WHERE server_id=$1 AND end_ns IS NULL ORDER BY start_ns DESC LIMIT 1`, serverID))
	if errors.Is(err, pgx.ErrNoRows) {
		return GNSSEvent{}, false, nil
	}
	if err != nil {
		return GNSSEvent{}, false, fmt.Errorf("store: active gnss event: %w", err)
	}
	return e, true, nil
}

// SaveGNSSEnvMap stores the precomputed analysis of one window (JSON).
func (s *Store) SaveGNSSEnvMap(ctx context.Context, serverID int64, windowS int, computedNs int64, payload []byte) error {
	_, err := s.pool.Exec(ctx, `
INSERT INTO gnss_env_map (server_id, window_s, computed_ns, payload) VALUES ($1,$2,$3,$4)
ON CONFLICT (server_id, window_s) DO UPDATE SET computed_ns=EXCLUDED.computed_ns, payload=EXCLUDED.payload`,
		serverID, int32(windowS), computedNs, payload)
	if err != nil {
		return fmt.Errorf("store: save gnss env map: %w", err)
	}
	return nil
}

// GNSSEnvMap returns the precomputed analysis of one window.
func (s *Store) GNSSEnvMap(ctx context.Context, serverID int64, windowS int) (computedNs int64, payload []byte, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT computed_ns, payload FROM gnss_env_map WHERE server_id=$1 AND window_s=$2`,
		serverID, int32(windowS)).Scan(&computedNs, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, fmt.Errorf("store: gnss env map: %w", err)
	}
	return computedNs, payload, true, nil
}

// DeviceAPIMetricBuckets returns a metric's lowest value per bucket of
// bucketNs and index with from <= t_ns < to, oldest first.
func (s *Store) DeviceAPIMetricBuckets(ctx context.Context, serverID int64, key string, fromNs, toNs, bucketNs int64) ([]DeviceAPIPoint, error) {
	rows, err := s.pool.Query(ctx, `
SELECT (t_ns / $6) * $6 AS b, idx, min(value) FROM device_api_metric
WHERE server_id=$1 AND key=$2 AND t >= $3 AND t < $4 AND t_ns >= $5 AND t_ns < $7
GROUP BY 1, 2 ORDER BY 1, 2`,
		serverID, key, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, bucketNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: device api metric buckets: %w", err)
	}
	defer rows.Close()
	var out []DeviceAPIPoint
	for rows.Next() {
		var p DeviceAPIPoint
		if err := rows.Scan(&p.AtNs, &p.Idx, &p.Value); err != nil {
			return nil, fmt.Errorf("store: scan device api metric bucket: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EffectiveRetention returns the retention in force for one series (0 =
// forever).
func (s *Store) EffectiveRetention(ctx context.Context, series Series) (time.Duration, error) {
	r, err := s.effectiveRetention(ctx)
	if err != nil {
		return 0, err
	}
	return r[series], nil
}
