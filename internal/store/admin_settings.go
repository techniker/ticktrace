package store

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetSettings stores several settings in one transaction: all or none.
func (s *Store) SetSettings(ctx context.Context, values map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	now := time.Now().UnixNano()
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, k := range slices.Sorted(maps.Keys(values)) {
			if _, err := tx.Exec(ctx, `
INSERT INTO setting (key, value, updated_ns) VALUES ($1, $2, $3::bigint)
ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_ns = EXCLUDED.updated_ns`, k, values[k], now); err != nil {
				return fmt.Errorf("store: set setting %q: %w", k, err)
			}
		}
		return nil
	})
}
