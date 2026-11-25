// Package store persists servers and measurements in TimescaleDB.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrationsFS embed.FS

var (
	// ErrReferenceExists is returned when a second reference server is added.
	ErrReferenceExists = errors.New("store: a reference server already exists")
	// ErrServerExists is returned when host and port are already registered.
	ErrServerExists = errors.New("store: server already exists")
)

// Store is the repository over a pgx connection pool.
type Store struct {
	pool *pgxpool.Pool
	log  *slog.Logger // nil means slog.Default()
	// applyRetentionHook replaces applyRetention in tests (failure injection).
	applyRetentionHook func(context.Context, Series, time.Duration) error
}

// SetLogger sets the logger for warnings about stored settings.
func (s *Store) SetLogger(l *slog.Logger) { s.log = l }

func (s *Store) logger() *slog.Logger {
	if s.log != nil {
		return s.log
	}
	return slog.Default()
}

// OpenOption configures Open.
type OpenOption func(*pgxpool.Config) error

// WithMaxConns sets the maximum size of the connection pool (n >= 1).
// Without it pgx picks max(4, number of CPUs).
func WithMaxConns(n int32) OpenOption {
	return func(c *pgxpool.Config) error {
		if n < 1 {
			return fmt.Errorf("store: max connections must be at least 1, got %d", n)
		}
		c.MaxConns = n
		return nil
	}
}

// Open connects to url, applies the embedded migrations and returns a Store.
func Open(ctx context.Context, url string, opts ...OpenOption) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("store: parse url: %w", err)
	}
	for _, o := range opts {
		if err := o(cfg); err != nil {
			return nil, err
		}
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("store: ping: %w", err)
	}
	if err := migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

// newProvider builds the migration provider. The versions are contiguous
// (0001 to the newest) and apply in ascending order; goose refuses a
// database that lacks a version below its newest applied one.
func newProvider(db *sql.DB, fsys fs.FS) (*goose.Provider, error) {
	return goose.NewProvider(goose.DialectPostgres, db, fsys)
}

func migrate(ctx context.Context, pool *pgxpool.Pool) error {
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close()
	provider, err := newProvider(db, mustSub())
	if err != nil {
		return fmt.Errorf("store: migrations: %w", err)
	}
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("store: migrate up: %w", err)
	}
	return nil
}

// Close releases the connection pool.
func (s *Store) Close() { s.pool.Close() }

// Ping checks database connectivity.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// tsz converts Unix nanoseconds to the timestamptz representation. The exact
// value is kept separately in the t_ns columns.
func tsz(ns int64) time.Time { return time.Unix(0, ns).UTC() }

func mustSub() fs.FS {
	sub, err := fs.Sub(migrationsFS, "migrations")
	if err != nil {
		panic(err)
	}
	return sub
}
