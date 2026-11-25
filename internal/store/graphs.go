package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Graph types. The identifiers equal internal/graph's Type constants (that
// package imports this one, so they are repeated here; a test keeps both in
// step).
const (
	GraphOffset         = "offset"
	GraphComparison     = "comparison"
	GraphReqRate        = "req_rate"
	GraphRefclockOffset = "refclock_offset"
	GraphTemperature    = "temperature"
	GraphSatellites     = "satellites"
	GraphStability      = "stability"
)

// GraphTypes lists every graph type.
var GraphTypes = []string{GraphOffset, GraphComparison, GraphReqRate, GraphRefclockOffset, GraphTemperature, GraphSatellites, GraphStability}

// GraphRanges are the dashboard ranges a graph may default to.
var GraphRanges = []string{"1h", "24h", "7d", "30d", "1y"}

// DefaultGraphRange is used when a definition names no range.
const DefaultGraphRange = "24h"

// Limits on a definition.
const (
	MaxGraphServers = 16
	MaxGraphTitle   = 200
)

// Validation sentinels. An admin API maps ErrGraphNotFound to 404,
// ErrSlugExists to 409 and the rest to 400.
var (
	ErrGraphNotFound  = errors.New("store: graph not found")
	ErrInvalidSlug    = errors.New("store: invalid graph slug (want 1-64 of a-z, 0-9, -)")
	ErrSlugExists     = errors.New("store: graph slug already exists")
	ErrInvalidType    = errors.New("store: invalid graph type")
	ErrInvalidRange   = errors.New("store: invalid graph range (want 1h, 24h, 7d, 30d or 1y)")
	ErrInvalidTitle   = errors.New("store: graph title too long")
	ErrUnknownServer  = errors.New("store: graph names an unknown server")
	ErrServerCount    = errors.New("store: wrong number of servers for this graph type")
	ErrNoSNMPServer   = errors.New("store: graph type needs servers with an SNMP target")
	ErrNeedNonRefComp = errors.New("store: comparison needs at least one non-reference server")
)

var slugRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// ValidSlug reports whether s is a valid graph slug. Leading and trailing
// hyphens are allowed (the table's CHECK is the same expression).
func ValidSlug(s string) bool { return slugRE.MatchString(s) }

// Graph is a stored graph definition.
type Graph struct {
	ID           int64
	Slug         string
	Type         string
	ServerIDs    []int64
	DefaultRange string
	Title        string
	Public       bool
	CreatedNs    int64
}

// GraphInput is the editable part of a definition (the slug changes only
// through RenameGraph). An empty DefaultRange means DefaultGraphRange.
type GraphInput struct {
	Slug         string // used by CreateGraph only
	Type         string
	ServerIDs    []int64
	DefaultRange string
	Title        string
	Public       bool
}

const graphCols = `id, slug, type, server_ids, default_range, title, public, created_ns`

func scanGraph(r pgx.Row) (Graph, error) {
	var g Graph
	err := r.Scan(&g.ID, &g.Slug, &g.Type, &g.ServerIDs, &g.DefaultRange, &g.Title, &g.Public, &g.CreatedNs)
	if g.ServerIDs == nil {
		g.ServerIDs = []int64{}
	}
	return g, err
}

// validateGraph checks in (type, range, title, servers) and fills defaults.
//
// SNMP-backed types (req_rate, refclock_offset, temperature, satellites)
// need an snmp_target row for every server. That a target is later removed
// or disabled is not tracked: such a graph renders "no data".
func (s *Store) validateGraph(ctx context.Context, in *GraphInput) error {
	return validateGraph(ctx, s.pool, in)
}

// rowQuerier is the pool or a transaction.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func validateGraph(ctx context.Context, q rowQuerier, in *GraphInput) error {
	if !slices.Contains(GraphTypes, in.Type) {
		return ErrInvalidType
	}
	if in.DefaultRange == "" {
		in.DefaultRange = DefaultGraphRange
	}
	if !slices.Contains(GraphRanges, in.DefaultRange) {
		return ErrInvalidRange
	}
	if len([]rune(in.Title)) > MaxGraphTitle {
		return ErrInvalidTitle
	}
	ids := slices.Clone(in.ServerIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	if len(ids) != len(in.ServerIDs) { // duplicates are rejected, not merged
		return fmt.Errorf("%w: duplicate server id", ErrServerCount)
	}
	if len(ids) == 0 || len(ids) > MaxGraphServers {
		return fmt.Errorf("%w: want 1-%d", ErrServerCount, MaxGraphServers)
	}
	if in.Type == GraphStability && len(ids) != 1 {
		return fmt.Errorf("%w: stability needs exactly one", ErrServerCount)
	}
	var known, nonRef, withSNMP int
	err := q.QueryRow(ctx, `
SELECT count(*), count(*) FILTER (WHERE NOT s.is_reference),
       count(*) FILTER (WHERE EXISTS (SELECT 1 FROM snmp_target t WHERE t.server_id = s.id))
FROM server s WHERE s.id = ANY($1::bigint[])`, ids).Scan(&known, &nonRef, &withSNMP)
	if err != nil {
		return fmt.Errorf("store: validate graph: %w", err)
	}
	if known != len(ids) {
		return ErrUnknownServer
	}
	switch in.Type {
	case GraphComparison:
		if nonRef < 1 {
			return ErrNeedNonRefComp
		}
	case GraphReqRate, GraphRefclockOffset, GraphTemperature, GraphSatellites:
		if withSNMP != len(ids) {
			return ErrNoSNMPServer
		}
	}
	return nil
}

func graphErr(what string, err error) error {
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" {
		return ErrSlugExists
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrGraphNotFound
	}
	return fmt.Errorf("store: %s: %w", what, err)
}

// CreateGraph validates and stores a new definition.
func (s *Store) CreateGraph(ctx context.Context, in GraphInput) (Graph, error) {
	if !ValidSlug(in.Slug) {
		return Graph{}, ErrInvalidSlug
	}
	if err := s.validateGraph(ctx, &in); err != nil {
		return Graph{}, err
	}
	g, err := scanGraph(s.pool.QueryRow(ctx, `
INSERT INTO graph_definition (slug, type, server_ids, default_range, title, public, created_ns)
VALUES ($1::text, $2::text, $3::bigint[], $4::text, $5::text, $6::bool, $7::bigint) RETURNING `+graphCols,
		in.Slug, in.Type, in.ServerIDs, in.DefaultRange, in.Title, in.Public, time.Now().UnixNano()))
	if err != nil {
		return Graph{}, graphErr("create graph", err)
	}
	return g, nil
}

// GetGraph returns the definition with the given slug (ErrGraphNotFound).
func (s *Store) GetGraph(ctx context.Context, slug string) (Graph, error) {
	g, err := scanGraph(s.pool.QueryRow(ctx, `SELECT `+graphCols+` FROM graph_definition WHERE slug = $1::text`, slug))
	if err != nil {
		return Graph{}, graphErr("get graph", err)
	}
	return g, nil
}

// ListGraphs returns all definitions ordered by slug.
func (s *Store) ListGraphs(ctx context.Context) ([]Graph, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+graphCols+` FROM graph_definition ORDER BY slug`)
	if err != nil {
		return nil, fmt.Errorf("store: list graphs: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Graph, error) { return scanGraph(r) })
	if err != nil {
		return nil, fmt.Errorf("store: list graphs: %w", err)
	}
	return out, nil
}

// lockGraph reads the definition with the given slug and locks its row
// until the transaction ends.
func lockGraph(ctx context.Context, tx pgx.Tx, what, slug string) (Graph, error) {
	g, err := scanGraph(tx.QueryRow(ctx, `SELECT `+graphCols+` FROM graph_definition WHERE slug = $1::text FOR UPDATE`, slug))
	if err != nil {
		return Graph{}, graphErr(what, err)
	}
	return g, nil
}

// ModifyGraph is a transactional read-modify-write of the definition with
// the given slug: fn sees the stored definition under its row lock and
// returns what replaces type, servers, range, title and visibility (id,
// slug and creation time are kept), or an error that leaves everything as
// it is. before is the definition fn saw, after the stored result.
func (s *Store) ModifyGraph(ctx context.Context, slug string, fn func(cur Graph) (GraphInput, error)) (before, after Graph, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if before, err = lockGraph(ctx, tx, "update graph", slug); err != nil {
			return err
		}
		in, err := fn(before)
		if err != nil {
			return err
		}
		if err := validateGraph(ctx, tx, &in); err != nil {
			return err
		}
		after, err = scanGraph(tx.QueryRow(ctx, `
UPDATE graph_definition SET type=$2::text, server_ids=$3::bigint[], default_range=$4::text, title=$5::text, public=$6::bool
WHERE id = $1::bigint RETURNING `+graphCols,
			before.ID, in.Type, in.ServerIDs, in.DefaultRange, in.Title, in.Public))
		if err != nil {
			return graphErr("update graph", err)
		}
		return nil
	})
	if err != nil {
		return Graph{}, Graph{}, err
	}
	return before, after, nil
}

// UpdateGraph replaces type, servers, range, title and visibility of the
// definition with the given slug; id, slug and creation time are kept.
func (s *Store) UpdateGraph(ctx context.Context, slug string, in GraphInput) (Graph, error) {
	_, after, err := s.ModifyGraph(ctx, slug, func(Graph) (GraphInput, error) { return in, nil })
	return after, err
}

// RenameGraphIf changes a slug; id and definition are kept. check (nil: no
// check) sees the stored definition under its row lock and can refuse the
// rename. before is the definition as it was, after as it is now; renaming
// to the same slug changes nothing. The old slug stops resolving (its
// embeds break), which the caller should tell the admin.
func (s *Store) RenameGraphIf(ctx context.Context, slug, newSlug string, check func(cur Graph) error) (before, after Graph, err error) {
	if !ValidSlug(newSlug) {
		return Graph{}, Graph{}, ErrInvalidSlug
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if before, err = lockGraph(ctx, tx, "rename graph", slug); err != nil {
			return err
		}
		if check != nil {
			if err := check(before); err != nil {
				return err
			}
		}
		if after = before; newSlug == slug {
			return nil
		}
		after, err = scanGraph(tx.QueryRow(ctx,
			`UPDATE graph_definition SET slug=$2::text WHERE id=$1::bigint RETURNING `+graphCols, before.ID, newSlug))
		if err != nil {
			return graphErr("rename graph", err)
		}
		return nil
	})
	if err != nil {
		return Graph{}, Graph{}, err
	}
	return before, after, nil
}

// RenameGraph is RenameGraphIf without a check, returning the result.
func (s *Store) RenameGraph(ctx context.Context, slug, newSlug string) (Graph, error) {
	_, after, err := s.RenameGraphIf(ctx, slug, newSlug, nil)
	return after, err
}

// RemoveGraph deletes a definition and returns what it deleted, read by
// the delete itself (ErrGraphNotFound if absent).
func (s *Store) RemoveGraph(ctx context.Context, slug string) (Graph, error) {
	g, err := scanGraph(s.pool.QueryRow(ctx, `DELETE FROM graph_definition WHERE slug = $1::text RETURNING `+graphCols, slug))
	if err != nil {
		return Graph{}, graphErr("delete graph", err)
	}
	return g, nil
}

// DeleteGraph removes a definition (ErrGraphNotFound if absent).
func (s *Store) DeleteGraph(ctx context.Context, slug string) error {
	_, err := s.RemoveGraph(ctx, slug)
	return err
}
