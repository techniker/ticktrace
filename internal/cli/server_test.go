package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

type fakeStore struct {
	added   []store.Server
	addErr  error
	servers []store.Server
	removed []int64
	enabled map[int64]bool
}

func (f *fakeStore) AddServer(_ context.Context, s store.Server) (int64, error) {
	if f.addErr != nil {
		return 0, f.addErr
	}
	f.added = append(f.added, s)
	return int64(len(f.added)), nil
}
func (f *fakeStore) GetServer(_ context.Context, id int64) (store.Server, bool, error) {
	if id >= 1 && int(id) <= len(f.added) {
		s := f.added[id-1]
		s.ID = id
		return s, true, nil
	}
	for _, s := range f.servers {
		if s.ID == id {
			if e, ok := f.enabled[id]; ok {
				s.Enabled = e
			}
			return s, true, nil
		}
	}
	return store.Server{}, false, nil
}
func (f *fakeStore) ListServers(context.Context) ([]store.Server, error) { return f.servers, nil }
func (f *fakeStore) RemoveServer(_ context.Context, id int64) error {
	f.removed = append(f.removed, id)
	return nil
}
func (f *fakeStore) SetEnabled(_ context.Context, id int64, e bool) error {
	if f.enabled == nil {
		f.enabled = map[int64]bool{}
	}
	f.enabled[id] = e
	return nil
}

func run(st *fakeStore, args ...string) (string, error) {
	var out bytes.Buffer
	err := RunServer(context.Background(), st, testAudit(), args, &out)
	return out.String(), err
}

func TestAddRejectsInvalidInterval(t *testing.T) {
	st := &fakeStore{}
	_, err := run(st, "add", "--host", "h", "--label", "L", "--interval", "100")
	require.Error(t, err)
	for _, v := range []string{"1", "2", "4", "16", "32", "64", "128", "256", "512", "1024"} {
		assert.Contains(t, err.Error(), v)
	}
	assert.Empty(t, st.added)
}

func TestAddIntervalMapping(t *testing.T) {
	for iv, s := range map[string]int{"1": 1, "8": 8, "16": 16, "32": 32, "64": 64, "128": 128, "256": 256, "512": 512, "1024": 1024} {
		st := &fakeStore{}
		out, err := run(st, "add", "--host", "h", "--label", "L", "--interval", iv)
		require.NoError(t, err)
		assert.Equal(t, s, st.added[0].IntervalS)
		if s < 16 {
			assert.Contains(t, out, "only for servers you operate")
		} else {
			assert.NotContains(t, out, "warning")
		}
	}
}

func TestAddDefaultsAndFlags(t *testing.T) {
	st := &fakeStore{}
	out, err := run(st, "add", "--host", "pool.example", "--label", "Pool", "--public", "--reference")
	require.NoError(t, err)
	s := st.added[0]
	assert.Equal(t, uint16(123), s.Port)
	assert.Equal(t, 64, s.IntervalS)
	assert.True(t, s.Public)
	assert.True(t, s.IsReference)
	assert.True(t, s.Enabled)
	assert.Equal(t, "pool.example", s.Host)
	assert.Contains(t, out, "1")
}

func TestAddRequiresHostAndLabel(t *testing.T) {
	_, err := run(&fakeStore{}, "add", "--label", "L")
	assert.Error(t, err)
	_, err = run(&fakeStore{}, "add", "--host", "h")
	assert.Error(t, err)
}

func TestAddSecondReferenceError(t *testing.T) {
	st := &fakeStore{addErr: store.ErrReferenceExists}
	_, err := run(st, "add", "--host", "h", "--label", "L", "--reference")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reference")
}

func TestAddDuplicateServerError(t *testing.T) {
	st := &fakeStore{addErr: store.ErrServerExists}
	_, err := run(st, "add", "--host", "h", "--label", "L")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
}

func TestAddOtherErrorPropagates(t *testing.T) {
	st := &fakeStore{addErr: errors.New("boom")}
	_, err := run(st, "add", "--host", "h", "--label", "L")
	assert.ErrorContains(t, err, "boom")
}

func TestList(t *testing.T) {
	st := &fakeStore{servers: []store.Server{
		{ID: 7, Host: "a.example", Port: 123, Label: "Alpha", IsReference: true, Public: true, Enabled: true, IntervalS: 128, BackoffMult: 1, State: "active"},
	}}
	out, err := run(st, "list")
	require.NoError(t, err)
	for _, s := range []string{"ID", "LABEL", "Alpha", "a.example:123", "7", "128", "active"} {
		assert.Contains(t, out, s)
	}
}

func TestRemoveEnableDisable(t *testing.T) {
	st := &fakeStore{servers: []store.Server{{ID: 5, Host: "e.example", Port: 123, Label: "E", Enabled: true, State: "active"}}}
	_, err := run(st, "disable", "5")
	require.NoError(t, err)
	assert.False(t, st.enabled[5])
	_, err = run(st, "enable", "5")
	require.NoError(t, err)
	assert.True(t, st.enabled[5])
	_, err = run(st, "remove", "5")
	require.NoError(t, err)
	assert.Equal(t, []int64{5}, st.removed)
	_, err = run(st, "remove", "6")
	assert.ErrorContains(t, err, "no such server")
	_, err = run(st, "remove", "x")
	assert.Error(t, err)
	_, err = run(st, "remove")
	assert.Error(t, err)
	_, err = run(st, "bogus")
	assert.Error(t, err)
	_, err = run(st)
	assert.Error(t, err)
}

// server add, enable/disable and remove are audited as the admin area's
// server.create, server.update and server.delete; list is not.
func TestServerAudit(t *testing.T) {
	ctx := context.Background()
	st := &fakeStore{}
	au, rec := newTestAudit()
	require.NoError(t, RunServer(ctx, st, au, []string{"add", "--host", "ntp.example", "--label", "A", "--public"}, &bytes.Buffer{}))
	row := requirePair(t, rec, "server.create", "server:1", "success")
	require.Equal(t, map[string]any{"from": nil, "to": "ntp.example"}, row.Diff["host"])
	require.Contains(t, jsonOf(t, row.Diff["public"]), `"to":true`)

	st.servers = []store.Server{{ID: 9, Host: "b.example", Port: 123, Label: "B", Enabled: true, State: "active"}}
	require.NoError(t, RunServer(ctx, st, au, []string{"disable", "9"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "server.update", "server:9", "success")
	require.Equal(t, map[string]any{"enabled": map[string]any{"from": true, "to": false}}, normalize(t, row.Diff))

	require.NoError(t, RunServer(ctx, st, au, []string{"remove", "9"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "server.delete", "server:9", "success")
	require.Equal(t, map[string]any{"from": "b.example", "to": nil}, row.Diff["host"])

	// A failure is recorded as such.
	require.Error(t, RunServer(ctx, st, au, []string{"remove", "77"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "server.delete", "server:77", "failure")
	require.Contains(t, row.Reason, "no such server")

	n := len(rec.rows)
	require.NoError(t, RunServer(ctx, st, au, []string{"list"}, &bytes.Buffer{}))
	require.Error(t, RunServer(ctx, st, au, []string{"add", "--host", "h", "--label", "L", "--interval", "100"}, &bytes.Buffer{}))
	require.Len(t, rec.rows, n, "list and refused input write nothing")
}

func TestListShowsEffectiveInterval(t *testing.T) {
	st := &fakeStore{servers: []store.Server{
		{ID: 1, Host: "r.example", Port: 123, Label: "Ref", IsReference: true, Enabled: true, IntervalS: 256, BackoffMult: 2, State: "active"},
		{ID: 2, Host: "b.example", Port: 123, Label: "Bee", Enabled: true, IntervalS: 128, BackoffMult: 4, State: "active"},
		{ID: 3, Host: "c.example", Port: 123, Label: "Cee", Enabled: true, IntervalS: 1024, BackoffMult: 128, State: "active"},
	}}
	out, err := run(st, "list")
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	require.Len(t, lines, 4)
	assert.Contains(t, lines[1], " 128s ", "reference: 64 s x its backoff")
	assert.Contains(t, lines[2], " 512s ", "64 s x 2 x 4")
	assert.Contains(t, lines[3], " 8192s ", "capped at 128 epochs")
}
