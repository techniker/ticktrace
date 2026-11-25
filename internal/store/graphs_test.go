package store

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

func newGraphStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	_, err := s.pool.Exec(context.Background(), `TRUNCATE graph_definition, snmp_target`)
	require.NoError(t, err)
	return s
}

func addSNMP(t *testing.T, s *Store, serverID int64) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(), `INSERT INTO snmp_target (server_id) VALUES ($1)`, serverID)
	require.NoError(t, err)
}

func TestValidSlug(t *testing.T) {
	for slug, want := range map[string]bool{
		"a": true, "site-offset": true, "0": true, "-lead": true, "trail-": true, "--": true,
		strings.Repeat("a", 64): true, strings.Repeat("a", 65): false,
		"": false, "Upper": false, "snake_case": false, "dot.png": false, "sp ace": false,
		"ümlaut": false, "a/b": false, "a\n": false,
	} {
		require.Equal(t, want, ValidSlug(slug), "%q", slug)
	}
}

func TestGraphCRUD(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)

	g, err := s.CreateGraph(ctx, GraphInput{Slug: "main", Type: GraphOffset, ServerIDs: []int64{a, b}, Title: "Main", Public: true})
	require.NoError(t, err)
	require.Equal(t, "24h", g.DefaultRange)
	require.Equal(t, []int64{a, b}, g.ServerIDs)
	require.True(t, g.Public)
	require.Positive(t, g.CreatedNs)

	got, err := s.GetGraph(ctx, "main")
	require.NoError(t, err)
	require.Equal(t, g, got)
	_, err = s.GetGraph(ctx, "nope")
	require.ErrorIs(t, err, ErrGraphNotFound)

	up, err := s.UpdateGraph(ctx, "main", GraphInput{Type: GraphStability, ServerIDs: []int64{b}, DefaultRange: "7d", Title: "S"})
	require.NoError(t, err)
	require.Equal(t, g.ID, up.ID)
	require.Equal(t, "main", up.Slug)
	require.Equal(t, g.CreatedNs, up.CreatedNs)
	require.Equal(t, GraphStability, up.Type)
	require.False(t, up.Public)
	_, err = s.UpdateGraph(ctx, "nope", GraphInput{Type: GraphOffset, ServerIDs: []int64{a}})
	require.ErrorIs(t, err, ErrGraphNotFound)

	_, err = s.CreateGraph(ctx, GraphInput{Slug: "alpha", Type: GraphOffset, ServerIDs: []int64{a}})
	require.NoError(t, err)
	list, err := s.ListGraphs(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "alpha", list[0].Slug)

	require.NoError(t, s.DeleteGraph(ctx, "alpha"))
	require.ErrorIs(t, s.DeleteGraph(ctx, "alpha"), ErrGraphNotFound)
}

func TestGraphRenameKeepsDefinition(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	a := addTestServer(t, s, "a.example", false)
	g, err := s.CreateGraph(ctx, GraphInput{Slug: "old", Type: GraphOffset, ServerIDs: []int64{a}, DefaultRange: "7d", Title: "T", Public: true})
	require.NoError(t, err)
	_, err = s.CreateGraph(ctx, GraphInput{Slug: "taken", Type: GraphOffset, ServerIDs: []int64{a}})
	require.NoError(t, err)

	r, err := s.RenameGraph(ctx, "old", "new")
	require.NoError(t, err)
	want := g
	want.Slug = "new"
	require.Equal(t, want, r)
	_, err = s.GetGraph(ctx, "old")
	require.ErrorIs(t, err, ErrGraphNotFound)

	_, err = s.RenameGraph(ctx, "new", "taken")
	require.ErrorIs(t, err, ErrSlugExists)
	_, err = s.RenameGraph(ctx, "new", "Bad_Slug")
	require.ErrorIs(t, err, ErrInvalidSlug)
	_, err = s.RenameGraph(ctx, "missing", "free")
	require.ErrorIs(t, err, ErrGraphNotFound)
}

func TestGraphValidation(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	ref := addTestServer(t, s, "ref.example", true)
	addSNMP(t, s, a)

	_, err := s.CreateGraph(ctx, GraphInput{Slug: "ok", Type: GraphOffset, ServerIDs: []int64{a}})
	require.NoError(t, err)

	cases := []struct {
		name string
		in   GraphInput
		want error
	}{
		{"bad slug upper", GraphInput{Slug: "Ok", Type: GraphOffset, ServerIDs: []int64{a}}, ErrInvalidSlug},
		{"bad slug underscore", GraphInput{Slug: "a_b", Type: GraphOffset, ServerIDs: []int64{a}}, ErrInvalidSlug},
		{"slug 65", GraphInput{Slug: strings.Repeat("a", 65), Type: GraphOffset, ServerIDs: []int64{a}}, ErrInvalidSlug},
		{"empty slug", GraphInput{Type: GraphOffset, ServerIDs: []int64{a}}, ErrInvalidSlug},
		{"duplicate slug", GraphInput{Slug: "ok", Type: GraphOffset, ServerIDs: []int64{a}}, ErrSlugExists},
		{"bad type", GraphInput{Slug: "x", Type: "pie", ServerIDs: []int64{a}}, ErrInvalidType},
		{"bad range", GraphInput{Slug: "x", Type: GraphOffset, ServerIDs: []int64{a}, DefaultRange: "2h"}, ErrInvalidRange},
		{"long title", GraphInput{Slug: "x", Type: GraphOffset, ServerIDs: []int64{a}, Title: strings.Repeat("t", 201)}, ErrInvalidTitle},
		{"unknown server", GraphInput{Slug: "x", Type: GraphOffset, ServerIDs: []int64{a, 99999}}, ErrUnknownServer},
		{"no servers", GraphInput{Slug: "x", Type: GraphOffset}, ErrServerCount},
		{"duplicate server", GraphInput{Slug: "x", Type: GraphOffset, ServerIDs: []int64{a, a}}, ErrServerCount},
		{"too many", GraphInput{Slug: "x", Type: GraphOffset, ServerIDs: make([]int64, 17)}, ErrServerCount},
		{"stability two", GraphInput{Slug: "x", Type: GraphStability, ServerIDs: []int64{a, b}}, ErrServerCount},
		{"comparison only reference", GraphInput{Slug: "x", Type: GraphComparison, ServerIDs: []int64{ref}}, ErrNeedNonRefComp},
		{"temperature without snmp", GraphInput{Slug: "x", Type: GraphTemperature, ServerIDs: []int64{b}}, ErrNoSNMPServer},
		{"satellites one without snmp", GraphInput{Slug: "x", Type: GraphSatellites, ServerIDs: []int64{a, b}}, ErrNoSNMPServer},
	}
	for _, c := range cases {
		_, err := s.CreateGraph(ctx, c.in)
		require.ErrorIs(t, err, c.want, c.name)
	}
	n := count(t, s, `SELECT count(*) FROM graph_definition`)
	require.Equal(t, 1, n, "no rejected definition was stored")

	for _, in := range []GraphInput{
		{Slug: "cmp", Type: GraphComparison, ServerIDs: []int64{ref, a}},
		{Slug: "stab", Type: GraphStability, ServerIDs: []int64{b}},
		{Slug: "sat", Type: GraphSatellites, ServerIDs: []int64{a}},
		{Slug: "rr", Type: GraphReqRate, ServerIDs: []int64{a}},
		{Slug: "rc", Type: GraphRefclockOffset, ServerIDs: []int64{a}},
		{Slug: "tmp", Type: GraphTemperature, ServerIDs: []int64{a}},
	} {
		_, err := s.CreateGraph(ctx, in)
		require.NoError(t, err, in.Slug)
	}
	// An update is validated the same way.
	_, err = s.UpdateGraph(ctx, "ok", GraphInput{Type: GraphTemperature, ServerIDs: []int64{b}})
	require.ErrorIs(t, err, ErrNoSNMPServer)
}

// Removing a server drops it from every definition instead of failing.
func TestGraphServerDeleteRemovesId(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	_, err := s.CreateGraph(ctx, GraphInput{Slug: "both", Type: GraphOffset, ServerIDs: []int64{a, b}})
	require.NoError(t, err)
	_, err = s.CreateGraph(ctx, GraphInput{Slug: "only-b", Type: GraphOffset, ServerIDs: []int64{b}})
	require.NoError(t, err)

	require.NoError(t, s.RemoveServer(ctx, b))
	g, err := s.GetGraph(ctx, "both")
	require.NoError(t, err)
	require.Equal(t, []int64{a}, g.ServerIDs)
	g, err = s.GetGraph(ctx, "only-b")
	require.NoError(t, err)
	require.Empty(t, g.ServerIDs, "a definition may end up empty and then renders no data")
}

func TestGraphTypeCheckAcceptsAllTypes(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	for i, ty := range GraphTypes {
		_, err := s.pool.Exec(ctx, `INSERT INTO graph_definition (slug, type, created_ns) VALUES ($1, $2, 1)`, "t"+string(rune('a'+i)), ty)
		require.NoError(t, err, ty)
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO graph_definition (slug, type, created_ns) VALUES ('bad', 'pie', 1)`)
	require.Error(t, err)
	_, err = s.pool.Exec(ctx, `INSERT INTO graph_definition (slug, type, created_ns) VALUES ('Bad', 'offset', 1)`)
	require.Error(t, err)
	_, err = s.pool.Exec(ctx, `INSERT INTO graph_definition (slug, type, default_range, created_ns) VALUES ('r', 'offset', '5m', 1)`)
	require.Error(t, err)
}

func TestMigration0012UpDownIdempotent(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	p, err := newProvider(db, mustSub())
	require.NoError(t, err)
	exists := func() int {
		return count(t, s, `SELECT count(*) FROM information_schema.tables WHERE table_name='graph_definition'`)
	}
	_, err = p.DownTo(ctx, 11)
	require.NoError(t, err)
	require.Equal(t, 0, exists())
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM pg_trigger WHERE tgname='graph_definition_drop_server'`))
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, exists())
	// Re-running the Up body over existing objects must succeed. The store's
	// provider refuses a gap below the newest version, so re-apply 0012 alone.
	_, err = s.pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id = 12`)
	require.NoError(t, err)
	_, err = p.ApplyVersion(ctx, 12, true)
	require.NoError(t, err)
	require.Equal(t, 1, exists())
}

// The migration files are numbered 0001 to the newest without gaps or
// duplicates, so the provider needs no out-of-order switch.
func TestMigrationsContiguous(t *testing.T) {
	ents, err := fs.ReadDir(mustSub(), ".")
	require.NoError(t, err)
	var got []int
	for _, e := range ents {
		name := e.Name()
		require.True(t, strings.HasSuffix(name, ".sql"), name)
		n, err := strconv.Atoi(name[:strings.IndexByte(name, '_')])
		require.NoError(t, err, name)
		got = append(got, n)
	}
	require.GreaterOrEqual(t, len(got), 13)
	for i, n := range got {
		require.Equal(t, i+1, n, "migration %d", i+1)
	}
}

// A database that applied 0012 (graphs) before 0011 (auth), as development
// databases of the graphs branch did, has every version applied; the
// provider (without the out-of-order switch) starts on it and has nothing
// to do, and Open succeeds.
func TestMigrationEarlierOutOfOrderStillStarts(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	full := mustSub()
	t.Cleanup(func() { // whatever happened, leave the schema complete
		if p, err := goose.NewProvider(goose.DialectPostgres, db, full, goose.WithAllowOutofOrder(true)); err == nil {
			_, _ = p.Up(ctx)
		}
	})
	order := func() []int64 {
		rows, err := s.pool.Query(ctx, `SELECT version_id FROM goose_db_version WHERE version_id > 0 AND is_applied ORDER BY id`)
		require.NoError(t, err)
		out, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		require.NoError(t, err)
		return out
	}

	// Recreate that history: every migration but 0011, then 0011 last.
	without := fstest.MapFS{}
	ents, err := fs.ReadDir(full, ".")
	require.NoError(t, err)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), "0011_") {
			continue
		}
		b, err := fs.ReadFile(full, e.Name())
		require.NoError(t, err)
		without[e.Name()] = &fstest.MapFile{Data: b}
	}
	p, err := newProvider(db, full)
	require.NoError(t, err)
	_, err = p.DownTo(ctx, 10)
	require.NoError(t, err)
	old, err := newProvider(db, without)
	require.NoError(t, err)
	_, err = old.Up(ctx)
	require.NoError(t, err)
	// The store's provider refuses the missing lower version.
	_, err = p.Up(ctx)
	require.Error(t, err)
	ooo, err := goose.NewProvider(goose.DialectPostgres, db, full, goose.WithAllowOutofOrder(true))
	require.NoError(t, err)
	_, err = ooo.Up(ctx)
	require.NoError(t, err)
	got := order()
	require.Equal(t, int64(11), got[len(got)-1], "0011 applied last")

	// Every version applied: the provider has nothing pending and Up is a no-op.
	st, err := p.Status(ctx)
	require.NoError(t, err)
	for _, m := range st {
		require.NotEqual(t, goose.StatePending, m.State, "version %d pending", m.Source.Version)
	}
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, got, order())
	again, err := Open(ctx, os.Getenv("TICKTRACE_TEST_DB_URL"))
	require.NoError(t, err)
	again.Close()
}

// ModifyGraph and RenameGraphIf show the stored definition to their
// callback under the row lock, change nothing when it refuses, and return
// what was there before; RemoveGraph returns what it deleted.
func TestGraphModifyRenameRemoveReturnBefore(t *testing.T) {
	ctx := context.Background()
	s := newGraphStore(t)
	a := addTestServer(t, s, "a.example", false)
	g, err := s.CreateGraph(ctx, GraphInput{Slug: "g", Type: GraphOffset, ServerIDs: []int64{a}, Title: "One"})
	require.NoError(t, err)

	before, after, err := s.ModifyGraph(ctx, "g", func(cur Graph) (GraphInput, error) {
		require.Equal(t, g, cur)
		return GraphInput{Type: cur.Type, ServerIDs: cur.ServerIDs, DefaultRange: "7d", Title: "Two", Public: true}, nil
	})
	require.NoError(t, err)
	require.Equal(t, g, before)
	require.Equal(t, "Two", after.Title)
	require.Equal(t, "7d", after.DefaultRange)
	require.True(t, after.Public)
	require.Equal(t, g.ID, after.ID)

	refused := errors.New("refused")
	_, _, err = s.ModifyGraph(ctx, "g", func(Graph) (GraphInput, error) { return GraphInput{}, refused })
	require.ErrorIs(t, err, refused)
	_, _, err = s.ModifyGraph(ctx, "g", func(cur Graph) (GraphInput, error) {
		return GraphInput{Type: GraphTemperature, ServerIDs: cur.ServerIDs}, nil
	})
	require.ErrorIs(t, err, ErrNoSNMPServer)
	_, _, err = s.ModifyGraph(ctx, "nope", func(Graph) (GraphInput, error) { t.Fatal("called"); return GraphInput{}, nil })
	require.ErrorIs(t, err, ErrGraphNotFound)
	got, err := s.GetGraph(ctx, "g")
	require.NoError(t, err)
	require.Equal(t, after, got)

	// A second writer waits for the row lock and then sees the first
	// writer's result, so a version check inside fn cannot be raced.
	inFirst, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, _, err := s.ModifyGraph(ctx, "g", func(cur Graph) (GraphInput, error) {
			close(inFirst)
			<-release
			return GraphInput{Type: cur.Type, ServerIDs: cur.ServerIDs, Title: "Three"}, nil
		})
		done <- err
	}()
	<-inFirst
	saw := make(chan string, 1)
	go func() {
		_, _, _ = s.ModifyGraph(ctx, "g", func(cur Graph) (GraphInput, error) {
			saw <- cur.Title
			return GraphInput{}, refused
		})
	}()
	select {
	case title := <-saw:
		t.Fatalf("the second writer did not wait (saw %q)", title)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-done)
	require.Equal(t, "Three", <-saw)

	_, _, err = s.RenameGraphIf(ctx, "g", "h", func(Graph) error { return refused })
	require.ErrorIs(t, err, refused)
	b2, a2, err := s.RenameGraphIf(ctx, "g", "h", func(cur Graph) error {
		require.Equal(t, "Three", cur.Title)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, "g", b2.Slug)
	require.Equal(t, "h", a2.Slug)
	require.Equal(t, b2.ID, a2.ID)
	b3, a3, err := s.RenameGraphIf(ctx, "h", "h", nil)
	require.NoError(t, err)
	require.Equal(t, b3, a3)
	_, _, err = s.RenameGraphIf(ctx, "g", "x", nil)
	require.ErrorIs(t, err, ErrGraphNotFound)

	gone, err := s.RemoveGraph(ctx, "h")
	require.NoError(t, err)
	require.Equal(t, a2, gone)
	_, err = s.RemoveGraph(ctx, "h")
	require.ErrorIs(t, err, ErrGraphNotFound)
}
