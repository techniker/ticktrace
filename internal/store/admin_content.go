package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ErrOrderMismatch is returned by ReorderLinks and ReorderTexts when the
// given ids are not exactly the existing ones, each once.
var ErrOrderMismatch = errors.New("store: the order must list every item exactly once")

// GetLink returns one link; ok is false when it does not exist.
func (s *Store) GetLink(ctx context.Context, id int64) (Link, bool, error) {
	var l Link
	err := s.pool.QueryRow(ctx, `SELECT id, position, title, url FROM dashboard_link WHERE id = $1::bigint`, id).
		Scan(&l.ID, &l.Position, &l.Title, &l.URL)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, false, nil
	}
	if err != nil {
		return Link{}, false, fmt.Errorf("store: get link: %w", err)
	}
	return l, true, nil
}

// UpdateLink replaces a link's title and URL; pgx.ErrNoRows if it does not
// exist. The caller validates the URL (adminval.LinkURL).
func (s *Store) UpdateLink(ctx context.Context, id int64, title, url string) error {
	return s.exec1(ctx, "update link", `UPDATE dashboard_link SET title = $2::text, url = $3::text WHERE id = $1::bigint`, id, title, url)
}

// GetText returns one text block; ok is false when it does not exist.
func (s *Store) GetText(ctx context.Context, id int64) (Text, bool, error) {
	var t Text
	err := s.pool.QueryRow(ctx, `SELECT id, position, markdown FROM dashboard_text WHERE id = $1::bigint`, id).
		Scan(&t.ID, &t.Position, &t.Markdown)
	if errors.Is(err, pgx.ErrNoRows) {
		return Text{}, false, nil
	}
	if err != nil {
		return Text{}, false, fmt.Errorf("store: get text: %w", err)
	}
	return t, true, nil
}

// UpdateText replaces a text block's Markdown; pgx.ErrNoRows if it does
// not exist.
func (s *Store) UpdateText(ctx context.Context, id int64, markdown string) error {
	return s.exec1(ctx, "update text", `UPDATE dashboard_text SET markdown = $2::text WHERE id = $1::bigint`, id, markdown)
}

// ReorderLinks sets the link positions to 1..n in the order of ids, which
// must list every link exactly once (else ErrOrderMismatch, nothing changed).
func (s *Store) ReorderLinks(ctx context.Context, ids []int64) error {
	return s.reorder(ctx, "dashboard_link", ids)
}

// ReorderTexts is ReorderLinks for the text blocks.
func (s *Store) ReorderTexts(ctx context.Context, ids []int64) error {
	return s.reorder(ctx, "dashboard_text", ids)
}

// positionLock serializes everything that assigns positions in table (a
// constant of this package): adds and reorders. SHARE ROW EXCLUSIVE
// conflicts with itself and with row changes by other transactions, but
// not with reads, so the public page is never blocked.
func positionLock(ctx context.Context, tx pgx.Tx, table string) error {
	_, err := tx.Exec(ctx, `LOCK TABLE `+table+` IN SHARE ROW EXCLUSIVE MODE`)
	return err
}

// reorder renumbers table (a constant of this file) in one transaction
// under the table's position lock, so a concurrent add, remove or reorder
// either happened before (and an add or remove makes the list incomplete)
// or waits.
func (s *Store) reorder(ctx context.Context, table string, ids []int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := positionLock(ctx, tx, table); err != nil {
			return fmt.Errorf("store: reorder %s: %w", table, err)
		}
		rows, err := tx.Query(ctx, `SELECT id FROM `+table+` ORDER BY id`)
		if err != nil {
			return fmt.Errorf("store: reorder %s: %w", table, err)
		}
		existing, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("store: reorder %s: %w", table, err)
		}
		if len(ids) != len(existing) || len(ids) == 0 {
			return ErrOrderMismatch
		}
		have := make(map[int64]bool, len(existing))
		for _, id := range existing {
			have[id] = true
		}
		for _, id := range ids {
			if !have[id] {
				return ErrOrderMismatch // unknown or repeated
			}
			delete(have, id)
		}
		// One statement: position = index in the given array.
		_, err = tx.Exec(ctx, `UPDATE `+table+` t SET position = o.pos
FROM unnest($1::bigint[]) WITH ORDINALITY AS o(id, pos) WHERE t.id = o.id`, ids)
		if err != nil {
			return fmt.Errorf("store: reorder %s: %w", table, err)
		}
		return nil
	})
}
