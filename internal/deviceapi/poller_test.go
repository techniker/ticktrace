package deviceapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

type fakeStore struct {
	mu      sync.Mutex
	servers []store.Server
	targets []store.DeviceAPITarget
	polls   []store.DeviceAPIPollRecord
	status  []struct {
		okNs       int64
		text, kind string
		errNs      int64
	}
	histFiles map[string]bool
	histObs   []store.GNSSObs
}

func (f *fakeStore) GNSSHistoryFiles(context.Context, int64) (map[string]bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]bool{}
	for k, v := range f.histFiles {
		out[k] = v
	}
	return out, nil
}
func (f *fakeStore) MarkGNSSHistoryFile(_ context.Context, _ int64, id string, complete bool, _ int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.histFiles == nil {
		f.histFiles = map[string]bool{}
	}
	f.histFiles[id] = complete
	return nil
}
func (f *fakeStore) InsertGNSSHistory(_ context.Context, _ int64, obs []store.GNSSObs) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.histObs = append(f.histObs, obs...)
	return len(obs), nil
}
func (f *fakeStore) EffectiveRetention(context.Context, store.Series) (time.Duration, error) {
	return 90 * 24 * time.Hour, nil
}

func (f *fakeStore) ListServers(context.Context) ([]store.Server, error) { return f.servers, nil }
func (f *fakeStore) ListDeviceAPITargets(context.Context) ([]store.DeviceAPITarget, error) {
	return f.targets, nil
}
func (f *fakeStore) InsertDeviceAPIPoll(_ context.Context, r store.DeviceAPIPollRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.polls = append(f.polls, r)
	return nil
}
func (f *fakeStore) SetDeviceAPIStatus(_ context.Context, _ int64, okNs int64, text, kind string, errNs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = append(f.status, struct {
		okNs       int64
		text, kind string
		errNs      int64
	}{okNs, text, kind, errNs})
	return nil
}

func testBox(t *testing.T) *secret.Box {
	b, err := secret.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	return b
}

func target(t *testing.T, box *secret.Box, url, pin string) store.DeviceAPITarget {
	return store.DeviceAPITarget{ServerID: 3, Enabled: true, BaseURL: url, Username: testUser,
		PasswordEnc: box.Seal([]byte(testPass), secret.AADFor(SecretTable, 3, FieldPassword)), TLSPinSHA256: pin,
		PollIntervalS: 60, PublicReceiver: true, PublicAntenna: true, PublicSystem: true, PublicSkyplot: true}
}

var fixedNow = func() time.Time { return time.Unix(1795515115, 0) }

func TestPollOnceWritesSnapshotAndStatus(t *testing.T) {
	d, srv := newDevice(t)
	box := testBox(t)
	fs := &fakeStore{}
	p := New(Deps{Store: fs, Box: box, Now: fixedNow})
	p.PollOnce(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	require.Len(t, fs.polls, 1)
	var s Snapshot
	require.NoError(t, json.Unmarshal(fs.polls[0].Snapshot, &s))
	assert.Equal(t, "clk1", s.Module)
	assert.Equal(t, "NORMAL OPERATION", s.Receiver.OperationMode)
	assert.NotNil(t, s.Skyplot)
	assert.NotEmpty(t, fs.polls[0].Metrics)
	require.Len(t, fs.status, 1)
	assert.Equal(t, fixedNow().UnixNano(), fs.status[0].okNs)
	assert.Empty(t, fs.status[0].text)
	// Exactly the allowed requests, in order.
	assert.Equal(t, []string{"GET /api/v5/state/modules", "GET /api/v5/state/references", "GET /api/v5/state/system",
		"POST /api/v5/commands/modules/clk1/receiver/satellitePositions"}, d.log())
}

func TestPollOnceFailureKinds(t *testing.T) {
	d, srv := newDevice(t)
	box := testBox(t)
	fs := &fakeStore{}
	p := New(Deps{Store: fs, Box: box, Now: fixedNow})
	d.status["/api/v5/state/modules"] = http.StatusUnauthorized
	p.PollOnce(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	require.Len(t, fs.status, 1)
	assert.Equal(t, "unauthorized", fs.status[0].kind)
	assert.Zero(t, fs.status[0].okNs)
	assert.NotContains(t, fs.status[0].text, testPass)
	assert.Empty(t, fs.polls)

	// Unpinned self-signed: tls.
	p.PollOnce(context.Background(), target(t, box, srv.URL, ""))
	assert.Equal(t, "tls", fs.status[1].kind)

	// Unreachable.
	srv2 := srv.URL
	srv.Close()
	p.PollOnce(context.Background(), target(t, box, srv2, serverPin(srv)))
	assert.Equal(t, "unreachable", fs.status[2].kind)
}

func TestPollSatellitePositionsOptional(t *testing.T) {
	d, srv := newDevice(t)
	d.status["/api/v5/commands/modules/clk1/receiver/satellitePositions"] = http.StatusForbidden
	box := testBox(t)
	fs := &fakeStore{}
	p := New(Deps{Store: fs, Box: box, Now: fixedNow})
	p.PollOnce(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	require.Len(t, fs.polls, 1, "the state is still written")
	var s Snapshot
	require.NoError(t, json.Unmarshal(fs.polls[0].Snapshot, &s))
	assert.Nil(t, s.Skyplot)
	require.Len(t, fs.status, 1)
	assert.NotZero(t, fs.status[0].okNs)
	assert.Contains(t, fs.status[0].text, "satellite positions")
}

func TestPollPasswordProblems(t *testing.T) {
	_, srv := newDevice(t)
	box := testBox(t)
	p := New(Deps{Store: &fakeStore{}, Box: box, Now: fixedNow})
	tg := target(t, box, srv.URL, serverPin(srv))
	tg.ServerID = 4 // sealed for server 3: does not open
	_, err := p.Poll(context.Background(), tg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "password")
	tg.PasswordEnc = nil
	_, err = p.Poll(context.Background(), tg)
	assert.Equal(t, KindUnauthorized, KindOf(err))
	p = New(Deps{Store: &fakeStore{}, Now: fixedNow})
	_, err = p.Poll(context.Background(), target(t, box, srv.URL, serverPin(srv)))
	assert.Contains(t, err.Error(), "no secret key")
}

func TestRunPollsEnabledTargetsOnly(t *testing.T) {
	_, srv := newDevice(t)
	box := testBox(t)
	on := target(t, box, srv.URL, serverPin(srv))
	off := on
	off.ServerID, off.Enabled = 4, false
	fs := &fakeStore{servers: []store.Server{{ID: 3, Enabled: true}, {ID: 4, Enabled: true}}, targets: []store.DeviceAPITarget{on, off}}
	p := New(Deps{Store: fs, Box: box, Now: fixedNow})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	require.Eventually(t, func() bool {
		fs.mu.Lock()
		defer fs.mu.Unlock()
		return len(fs.polls) >= 1
	}, 5*time.Second, 20*time.Millisecond)
	cancel()
	<-done
	for _, r := range fs.polls {
		assert.Equal(t, int64(3), r.ServerID)
	}
}

func TestIntervalS(t *testing.T) {
	assert.Equal(t, 60, IntervalS(0))
	assert.Equal(t, 10, IntervalS(3))
	assert.Equal(t, 600, IntervalS(6000))
	assert.Equal(t, 120, IntervalS(120))
}
