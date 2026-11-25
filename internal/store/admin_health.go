package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// SNMPErrorEvent is one failed SNMP poll. Error was scrubbed of credentials
// by the poller before it was stored.
type SNMPErrorEvent struct {
	ServerID int64
	Label    string
	TNs      int64
	Error    string
}

// RecentSNMPErrors returns the failed polls at or after sinceNs, newest
// first, at most limit.
func (s *Store) RecentSNMPErrors(ctx context.Context, sinceNs int64, limit int) ([]SNMPErrorEvent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT p.server_id, sv.label, p.t_ns, p.error FROM snmp_poll p JOIN server sv ON sv.id = p.server_id
WHERE NOT p.ok AND p.t >= $1 AND p.t_ns >= $2::bigint
ORDER BY p.t DESC, p.t_ns DESC LIMIT $3::int`, tsz(sinceNs).Add(-time.Microsecond), sinceNs, limit)
	if err != nil {
		return nil, fmt.Errorf("store: recent snmp errors: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (SNMPErrorEvent, error) {
		var e SNMPErrorEvent
		err := r.Scan(&e.ServerID, &e.Label, &e.TNs, &e.Error)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: recent snmp errors: %w", err)
	}
	return out, nil
}

// KoDEvent is one probe cycle that ended in a kiss-o'-death. ntp_cycle has
// no t_ns column; T is the cycle's timestamptz.
type KoDEvent struct {
	ServerID int64
	Label    string
	T        time.Time
	Epoch    int64
	Kiss     string
}

// RecentKoDEvents returns the kiss-o'-death cycles at or after sinceNs,
// newest first, at most limit.
func (s *Store) RecentKoDEvents(ctx context.Context, sinceNs int64, limit int) ([]KoDEvent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT c.server_id, sv.label, c.t, c.epoch, c.kiss FROM ntp_cycle c JOIN server sv ON sv.id = c.server_id
WHERE c.kiss <> '' AND c.t >= $1
ORDER BY c.t DESC LIMIT $2::int`, tsz(sinceNs), limit)
	if err != nil {
		return nil, fmt.Errorf("store: recent kod events: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (KoDEvent, error) {
		var e KoDEvent
		err := r.Scan(&e.ServerID, &e.Label, &e.T, &e.Epoch, &e.Kiss)
		e.T = e.T.UTC()
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: recent kod events: %w", err)
	}
	return out, nil
}
