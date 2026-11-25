package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Link is an admin-defined dashboard link. Position orders the list (ties
// by ID).
type Link struct {
	ID       int64
	Position int
	Title    string
	URL      string
}

// Text is an admin-defined Markdown block shown on the dashboard.
type Text struct {
	ID       int64
	Position int
	Markdown string
}

// AddLink appends a link after the last one and returns its id. The caller
// validates the URL; the table also requires http(s).
func (s *Store) AddLink(ctx context.Context, title, url string) (int64, error) {
	var id int64
	// The position lock keeps concurrent adds from taking the same position.
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := positionLock(ctx, tx, "dashboard_link"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
INSERT INTO dashboard_link (position, title, url)
VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM dashboard_link), $1::text, $2::text) RETURNING id`,
			title, url).Scan(&id)
	})
	if err != nil {
		return 0, fmt.Errorf("store: add link: %w", err)
	}
	return id, nil
}

// ListLinks returns all links in display order.
func (s *Store) ListLinks(ctx context.Context) ([]Link, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, position, title, url FROM dashboard_link ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list links: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Link, error) {
		var l Link
		err := r.Scan(&l.ID, &l.Position, &l.Title, &l.URL)
		return l, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list links: %w", err)
	}
	return out, nil
}

// RemoveLink deletes a link; pgx.ErrNoRows if it does not exist.
func (s *Store) RemoveLink(ctx context.Context, id int64) error {
	return s.exec1(ctx, "remove link", `DELETE FROM dashboard_link WHERE id = $1::bigint`, id)
}

// MoveLink sets a link's position; pgx.ErrNoRows if it does not exist.
func (s *Store) MoveLink(ctx context.Context, id int64, pos int) error {
	return s.exec1(ctx, "move link", `UPDATE dashboard_link SET position = $2::int WHERE id = $1::bigint`, id, pos)
}

// AddText appends a Markdown block after the last one and returns its id.
func (s *Store) AddText(ctx context.Context, markdown string) (int64, error) {
	var id int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := positionLock(ctx, tx, "dashboard_text"); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `
INSERT INTO dashboard_text (position, markdown)
VALUES ((SELECT COALESCE(MAX(position), 0) + 1 FROM dashboard_text), $1::text) RETURNING id`,
			markdown).Scan(&id)
	})
	if err != nil {
		return 0, fmt.Errorf("store: add text: %w", err)
	}
	return id, nil
}

// ListTexts returns all text blocks in display order.
func (s *Store) ListTexts(ctx context.Context) ([]Text, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, position, markdown FROM dashboard_text ORDER BY position, id`)
	if err != nil {
		return nil, fmt.Errorf("store: list texts: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Text, error) {
		var t Text
		err := r.Scan(&t.ID, &t.Position, &t.Markdown)
		return t, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: list texts: %w", err)
	}
	return out, nil
}

// RemoveText deletes a text block; pgx.ErrNoRows if it does not exist.
func (s *Store) RemoveText(ctx context.Context, id int64) error {
	return s.exec1(ctx, "remove text", `DELETE FROM dashboard_text WHERE id = $1::bigint`, id)
}

// MoveText sets a text block's position; pgx.ErrNoRows if it does not exist.
func (s *Store) MoveText(ctx context.Context, id int64, pos int) error {
	return s.exec1(ctx, "move text", `UPDATE dashboard_text SET position = $2::int WHERE id = $1::bigint`, id, pos)
}
