package snmppoll

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/snmp/snmptest"
	"sixtopia.net/ticktrace/internal/store"
)

const (
	m400Walk  = "../snmp/meinberg/testdata/lantime-m400-fw7.10.walk"
	mbgosWalk = "../snmp/meinberg/testdata/mbgos-synthetic.walk"
	// microSyncWalk is recorded from a microSync trx (redacted).
	microSyncWalk = "../snmp/meinberg/testdata/microsync-trx.walk"
	community     = "public-secret-community"

	oidTotalRequests = meinberg.OIDMbgLtNgNtpCCTotalRequests + ".0"
)

type statusCall struct {
	ServerID int64
	Detected string
	OKNs     int64
	ErrText  string
	ErrNs    int64
}

type fakeStore struct {
	mu        sync.Mutex
	servers   []store.Server
	targets   []store.SNMPTarget
	polls     []store.SNMPPollRecord
	statuses  []statusCall
	insertErr error
}

func (f *fakeStore) ListServers(context.Context) ([]store.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Server(nil), f.servers...), nil
}

func (f *fakeStore) ListSNMPTargets(context.Context) ([]store.SNMPTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.SNMPTarget(nil), f.targets...), nil
}

func (f *fakeStore) InsertSNMPPoll(_ context.Context, r store.SNMPPollRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.insertErr != nil {
		return f.insertErr
	}
	f.polls = append(f.polls, r)
	return nil
}

func (f *fakeStore) SetSNMPStatus(_ context.Context, id int64, detected string, okNs int64, errText string, errNs int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.statuses = append(f.statuses, statusCall{id, detected, okNs, errText, errNs})
	return nil
}

func (f *fakeStore) pollsFor(id int64) []store.SNMPPollRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.SNMPPollRecord
	for _, p := range f.polls {
		if p.ServerID == id {
			out = append(out, p)
		}
	}
	return out
}

func (f *fakeStore) statusesFor(id int64) []statusCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []statusCall
	for _, s := range f.statuses {
		if s.ServerID == id {
			out = append(out, s)
		}
	}
	return out
}

// clock is a settable injected clock.
type clock struct{ ns atomic.Int64 }

func newClock(t time.Time) *clock    { c := &clock{}; c.ns.Store(t.UnixNano()); return c }
func (c *clock) Now() time.Time      { return time.Unix(0, c.ns.Load()) }
func (c *clock) Add(d time.Duration) { c.ns.Add(int64(d)) }

func newBox(t *testing.T) *secret.Box {
	t.Helper()
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	b, err := secret.New(key)
	require.NoError(t, err)
	return b
}

func v2Target(box *secret.Box, id int64) store.SNMPTarget {
	return store.SNMPTarget{
		ServerID: id, Enabled: true, Version: "2c", Port: 161, PollIntervalS: 60,
		CommunityEnc: box.Seal([]byte(community), secret.AAD(id, FieldCommunity)),
	}
}

func server(id int64, host string) store.Server {
	return store.Server{ID: id, Host: host, Port: 123, Enabled: true, State: "active"}
}

func walkSession(t *testing.T, path string) snmp.Session {
	t.Helper()
	s, err := snmptest.FromWalkFile(path)
	require.NoError(t, err)
	return s
}

// overrideSession replaces chosen OIDs in Get and Walk results.
type overrideSession struct {
	snmp.Session
	over map[string]snmp.VarBind
}

func (o overrideSession) fix(vbs []snmp.VarBind) []snmp.VarBind {
	for i, vb := range vbs {
		if r, ok := o.over[vb.OID]; ok {
			vbs[i] = r
		}
	}
	return vbs
}

func (o overrideSession) Get(ctx context.Context, oids []string) ([]snmp.VarBind, error) {
	vbs, err := o.Session.Get(ctx, oids)
	return o.fix(vbs), err
}

func (o overrideSession) Walk(ctx context.Context, root string) ([]snmp.VarBind, error) {
	vbs, err := o.Session.Walk(ctx, root)
	return o.fix(vbs), err
}

func newTestPoller(t *testing.T, st Store, box *secret.Box, dial func(snmp.Target) (snmp.Session, error), now func() time.Time) *Poller {
	t.Helper()
	p := New(Deps{Store: st, Box: box, Dial: dial, Now: now})
	return p
}

func TestPollerWritesSnapshotAndMetrics(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	var gotTarget snmp.Target
	p := newTestPoller(t, st, box, func(tg snmp.Target) (snmp.Session, error) {
		gotTarget = tg
		return walkSession(t, m400Walk), nil
	}, clk.Now)

	p.PollOnce(context.Background(), server(1, "192.0.2.10"), v2Target(box, 1))

	require.Equal(t, netip.MustParseAddrPort("192.0.2.10:161"), gotTarget.Addr)
	require.Equal(t, "2c", gotTarget.Creds.Version)
	require.Equal(t, community, gotTarget.Creds.Community)

	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	r := polls[0]
	require.True(t, r.OK)
	require.Empty(t, r.Err)
	require.Equal(t, string(meinberg.ProfileLTNG), r.Profile)
	require.Equal(t, clk.Now().UnixNano(), r.AtNs)
	require.NotEmpty(t, r.Metrics)
	require.NotEmpty(t, r.States)
	require.Nil(t, r.Rate, "no rate on the first poll")

	var snap meinberg.Snapshot
	require.NoError(t, json.Unmarshal(r.Snapshot, &snap))
	require.Equal(t, meinberg.ProfileLTNG, snap.Profile)
	require.NotNil(t, snap.TotalRequests)
	require.EqualValues(t, 248735, *snap.TotalRequests)

	// The counter is stored as a uint64 metric under its object name.
	var found bool
	for _, m := range r.Metrics {
		if m.Key == "mbgLtNgNtpCCTotalRequests" && m.Idx == "0" {
			require.NotNil(t, m.Uint)
			require.EqualValues(t, 248735, *m.Uint)
			found = true
		}
	}
	require.True(t, found)
	// Values of OIDs outside the Meinberg tables (sysDescr) keep their raw OID as key.
	var raw bool
	for _, m := range r.Metrics {
		if m.Key == "1.3.6.1.2.1.1.1.0" {
			require.NotNil(t, m.Text)
			raw = true
		}
	}
	require.True(t, raw)

	ss := st.statusesFor(1)
	require.Len(t, ss, 1)
	require.Equal(t, statusCall{ServerID: 1, Detected: "ltng", OKNs: r.AtNs}, ss[0])
}

// The microSync returns its BITS objects as binary octet strings (with NUL
// bytes, which PostgreSQL text rejects); they are stored as hex text.
func TestPollerMicroSyncTextIsStorable(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, microSyncWalk), nil
	}, newClock(time.Unix(1_800_000_000, 0)).Now)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), v2Target(box, 1))

	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	r := polls[0]
	require.True(t, r.OK, r.Err)
	require.Equal(t, string(meinberg.ProfileMbgOS), r.Profile)
	texts := map[string]string{}
	for _, m := range r.Metrics {
		if m.Text != nil {
			require.True(t, utf8.ValidString(*m.Text), m.Key)
			require.NotContains(t, *m.Text, "\x00", m.Key)
			texts[m.Key+"."+m.Idx] = *m.Text
		}
	}
	require.Equal(t, "00 7C", texts["mbgOsSysrefGlbStateMasterRefBits.0"])
	require.Equal(t, "1C 20 00 00", texts["mbgOsSysrefSrcStateBits.5"])
	require.Equal(t, "03 20 00 00", texts["mbgOsSysrefSrcStateBits.10"])
}

func TestPollerStateChangeDetection(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil
	}, clk.Now)

	tg := v2Target(box, 1)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	clk.Add(60 * time.Second)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)

	polls := st.pollsFor(1)
	require.Len(t, polls, 2)
	require.NotEmpty(t, polls[0].States)
	require.Empty(t, polls[1].States, "unchanged states are written once")

	count := func(r store.SNMPPollRecord) (num, text int) {
		for _, m := range r.Metrics {
			if m.Text != nil {
				text++
			} else {
				num++
			}
		}
		return
	}
	n0, t0 := count(polls[0])
	n1, t1 := count(polls[1])
	require.Positive(t, n0)
	require.Equal(t, n0, n1, "numerics are written every poll")
	require.Positive(t, t0)
	require.Zero(t, t1, "unchanged strings are written once")
	require.NotEmpty(t, polls[1].Snapshot)

	// Only the second poll's status keeps the profile already detected.
	ss := st.statusesFor(1)
	require.Len(t, ss, 2)
	require.Equal(t, "ltng", ss[0].Detected)
	require.Empty(t, ss[1].Detected, "profile is detected only on the first poll")
}

func TestPollerStateChangeWritesChangedEnum(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	var n atomic.Int32
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		s := walkSession(t, m400Walk)
		if n.Add(1) == 1 {
			return s, nil
		}
		// mbgLtNgNtpCurrentState.0 changes on the second poll.
		oid := meinberg.OIDMbgLtNgNtpCurrentState + ".0"
		return overrideSession{s, map[string]snmp.VarBind{oid: {OID: oid, Type: snmp.VBInteger, Int: 0}}}, nil
	}, clk.Now)
	tg := v2Target(box, 1)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	clk.Add(60 * time.Second)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)

	polls := st.pollsFor(1)
	require.Len(t, polls, 2)
	require.Len(t, polls[1].States, 1)
	require.Equal(t, "mbgLtNgNtpCurrentState", polls[1].States[0].Key)
	require.EqualValues(t, 0, polls[1].States[0].Value)
}

func TestPollerRateFromConsecutivePolls(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	var n atomic.Int32
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		s := walkSession(t, m400Walk)
		if n.Add(1) == 1 {
			return s, nil
		}
		return overrideSession{s, map[string]snmp.VarBind{
			oidTotalRequests: {OID: oidTotalRequests, Type: snmp.VBCounter64, Uint: 248735 + 600},
		}}, nil
	}, clk.Now)

	tg := v2Target(box, 1)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	clk.Add(60 * time.Second)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)

	polls := st.pollsFor(1)
	require.Len(t, polls, 2)
	require.Nil(t, polls[0].Rate)
	require.NotNil(t, polls[1].Rate)
	require.InDelta(t, 10.0, polls[1].Rate.PerSecond, 1e-9)
	require.Equal(t, int64(60*time.Second), polls[1].Rate.WindowNs)
	require.Equal(t, polls[1].AtNs, polls[1].Rate.AtNs)
}

func TestPollDoesNotCommitState(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil
	}, clk.Now)
	tg := v2Target(box, 1)
	srv := server(1, "192.0.2.10")

	r1, err := p.Poll(context.Background(), srv, tg)
	require.NoError(t, err)
	clk.Add(60 * time.Second)
	r2, err := p.Poll(context.Background(), srv, tg)
	require.NoError(t, err)
	require.True(t, r1.OK)
	require.Equal(t, len(r1.States), len(r2.States), "Poll leaves change-detection state alone")
	require.NotEmpty(t, r2.States)
	require.Empty(t, st.pollsFor(1), "Poll does not write")
	require.Empty(t, st.statusesFor(1))
	p.mu.Lock()
	require.Empty(t, p.state, "Poll on an unknown target leaves no state entry")
	p.mu.Unlock()
}

func TestPollerFailureRecordedAndIsolated(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{
		servers: []store.Server{server(1, "192.0.2.1"), server(2, "192.0.2.2")},
	}
	st.targets = []store.SNMPTarget{v2Target(box, 1), v2Target(box, 2)}
	dialErr := errors.New("snmp: connect 192.0.2.1:161: network unreachable")
	p := newTestPoller(t, st, box, func(tg snmp.Target) (snmp.Session, error) {
		if tg.Addr.Addr() == netip.MustParseAddr("192.0.2.1") {
			return nil, dialErr
		}
		return walkSession(t, m400Walk), nil
	}, time.Now)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()

	require.Eventually(t, func() bool {
		return len(st.pollsFor(2)) >= 1 && len(st.statusesFor(1)) >= 1
	}, 5*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	a := st.statusesFor(1)[0]
	require.Contains(t, a.ErrText, "network unreachable")
	require.Positive(t, a.ErrNs)
	require.Zero(t, a.OKNs)
	require.NotContains(t, a.ErrText, community)
	aPolls := st.pollsFor(1)
	require.NotEmpty(t, aPolls)
	require.False(t, aPolls[0].OK)
	require.Equal(t, a.ErrText, aPolls[0].Err)
	require.Empty(t, aPolls[0].Snapshot)

	b := st.pollsFor(2)[0]
	require.True(t, b.OK)
	require.Empty(t, st.statusesFor(2)[0].ErrText)
}

func TestPollerDNSFailureRecorded(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	p := New(Deps{Store: st, Box: box,
		Dial: func(snmp.Target) (snmp.Session, error) { t.Fatal("dial must not be reached"); return nil, nil },
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return nil, errors.New("lookup gm.example.org: no such host")
		},
	})
	p.PollOnce(context.Background(), server(1, "gm.example.org"), v2Target(box, 1))
	ss := st.statusesFor(1)
	require.Len(t, ss, 1)
	require.Contains(t, ss[0].ErrText, "no such host")
	require.False(t, st.pollsFor(1)[0].OK)
}

func TestPollerResolvesHostName(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	var got netip.AddrPort
	tg := v2Target(box, 1)
	tg.Port = 1161
	p := New(Deps{Store: st, Box: box,
		Dial: func(t snmp.Target) (snmp.Session, error) { got = t.Addr; return nil, errors.New("stop") },
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.7"), netip.MustParseAddr("192.0.2.8")}, nil
		},
	})
	p.PollOnce(context.Background(), server(1, "gm.example.org"), tg)
	require.Equal(t, netip.MustParseAddrPort("192.0.2.7:1161"), got)
}

func TestPollerUndecryptableSecretIsolated(t *testing.T) {
	box := newBox(t)
	other := newBox(t) // sealed with a different key: cannot be opened
	st := &fakeStore{servers: []store.Server{server(1, "192.0.2.1"), server(2, "192.0.2.2")}}
	bad := v2Target(other, 1)
	st.targets = []store.SNMPTarget{bad, v2Target(box, 2)}
	var dialed sync.Map
	p := newTestPoller(t, st, box, func(tg snmp.Target) (snmp.Session, error) {
		dialed.Store(tg.Addr.Addr().String(), true)
		return walkSession(t, m400Walk), nil
	}, time.Now)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	require.Eventually(t, func() bool {
		return len(st.pollsFor(2)) >= 1 && len(st.statusesFor(1)) >= 1
	}, 5*time.Second, 5*time.Millisecond)
	cancel()
	<-done

	a := st.statusesFor(1)[0]
	require.Contains(t, a.ErrText, "undecryptable")
	require.Contains(t, a.ErrText, FieldCommunity)
	require.NotContains(t, a.ErrText, community)
	_, ok := dialed.Load("192.0.2.1")
	require.False(t, ok, "no dial without credentials")
	require.True(t, st.pollsFor(2)[0].OK)
}

func TestPollerV3Credentials(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	tg := store.SNMPTarget{ServerID: 3, Enabled: true, Version: "3", Port: 161, PollIntervalS: 60,
		V3User: "mon", V3AuthProto: "SHA256", V3PrivProto: "AES",
		V3AuthPassEnc: box.Seal([]byte("auth-pass"), secret.AAD(3, FieldV3AuthPass)),
		V3PrivPassEnc: box.Seal([]byte("priv-pass"), secret.AAD(3, FieldV3PrivPass)),
	}
	var got snmp.Credentials
	p := New(Deps{Store: st, Box: box, Dial: func(t snmp.Target) (snmp.Session, error) {
		got = t.Creds
		return nil, errors.New("stop")
	}})
	p.PollOnce(context.Background(), server(3, "192.0.2.3"), tg)
	require.Equal(t, snmp.Credentials{Version: "3", User: "mon", AuthProto: "SHA256", AuthPass: "auth-pass",
		PrivProto: "AES", PrivPass: "priv-pass"}, got)
}

func TestPollerProfileOverrideSkipsDetection(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	tg := v2Target(box, 1)
	tg.ProfileOverride = "mbgos"
	p := New(Deps{Store: st, Box: box, Dial: func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, mbgosWalk), nil
	}})
	p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	require.True(t, polls[0].OK)
	require.Equal(t, "mbgos", polls[0].Profile)
	require.Empty(t, st.statusesFor(1)[0].Detected, "an override is not a detected profile")
}

func TestPollerRedetectsAfterFailure(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	var n atomic.Int32
	p := New(Deps{Store: st, Box: box, Dial: func(snmp.Target) (snmp.Session, error) {
		if n.Add(1) == 2 {
			return nil, errors.New("snmp: request timeout")
		}
		return walkSession(t, m400Walk), nil
	}})
	tg := v2Target(box, 1)
	for range 3 {
		p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	}
	ss := st.statusesFor(1)
	require.Len(t, ss, 3)
	require.Equal(t, "ltng", ss[0].Detected)
	require.NotEmpty(t, ss[1].ErrText)
	require.Equal(t, "ltng", ss[2].Detected, "detected again after a failed poll")
	require.Empty(t, ss[2].ErrText)
}

func TestPollerFailedWriteIsNotBuffered(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{insertErr: errors.New("db down")}
	p := New(Deps{Store: st, Box: box, Dial: func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil
	}})
	tg := v2Target(box, 1)
	p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	st.mu.Lock()
	st.insertErr = nil
	st.mu.Unlock()
	p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	polls := st.pollsFor(1)
	require.Len(t, polls, 1, "the failed write is dropped, not replayed")
	require.NotEmpty(t, polls[0].States, "state not committed after a failed write, so it is written again")
}

func TestPollerSkipsDisabled(t *testing.T) {
	box := newBox(t)
	disabledSrv := server(1, "192.0.2.1")
	disabledSrv.Enabled = false
	disabledTarget := v2Target(box, 2)
	disabledTarget.Enabled = false
	st := &fakeStore{
		servers: []store.Server{disabledSrv, server(2, "192.0.2.2"), server(3, "192.0.2.3")},
		targets: []store.SNMPTarget{v2Target(box, 1), disabledTarget, v2Target(box, 3), v2Target(box, 4)}, // 4 has no server
	}
	var mu sync.Mutex
	dialed := map[string]int{}
	p := newTestPoller(t, st, box, func(tg snmp.Target) (snmp.Session, error) {
		mu.Lock()
		dialed[tg.Addr.Addr().String()]++
		mu.Unlock()
		return walkSession(t, m400Walk), nil
	}, time.Now)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	require.Eventually(t, func() bool { return len(st.pollsFor(3)) >= 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, map[string]int{"192.0.2.3": dialed["192.0.2.3"]}, dialed)
	require.Empty(t, st.pollsFor(1))
	require.Empty(t, st.pollsFor(2))
}

// blockingSession blocks every Get until ctx ends or hold elapses, tracking
// concurrency per target.
type blockingSession struct {
	snmp.Session
	hold   time.Duration
	active *atomic.Int32
	max    *atomic.Int32
	global *atomic.Int32
	gmax   *atomic.Int32
}

func bumpMax(m *atomic.Int32, v int32) {
	for {
		cur := m.Load()
		if v <= cur || m.CompareAndSwap(cur, v) {
			return
		}
	}
}

func (b blockingSession) Get(ctx context.Context, oids []string) ([]snmp.VarBind, error) {
	bumpMax(b.max, b.active.Add(1))
	bumpMax(b.gmax, b.global.Add(1))
	defer b.active.Add(-1)
	defer b.global.Add(-1)
	select {
	case <-time.After(b.hold):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return b.Session.Get(ctx, oids)
}

func TestPollerNoSelfOverlap(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{
		servers: []store.Server{server(1, "192.0.2.1"), server(2, "192.0.2.2")},
		targets: []store.SNMPTarget{v2Target(box, 1), v2Target(box, 2)},
	}
	var active, max [3]atomic.Int32
	var global, gmax atomic.Int32
	var dials atomic.Int32
	p := newTestPoller(t, st, box, func(tg snmp.Target) (snmp.Session, error) {
		i := 1
		if tg.Addr.Addr() == netip.MustParseAddr("192.0.2.2") {
			i = 2
		}
		dials.Add(1)
		return blockingSession{Session: walkSession(t, m400Walk), hold: 30 * time.Millisecond,
			active: &active[i], max: &max[i], global: &global, gmax: &gmax}, nil
	}, time.Now)
	// 10 ms interval, 30 ms polls: each poll overruns its interval.
	p.unit = time.Millisecond
	for i := range st.targets {
		st.targets[i].PollIntervalS = 10
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	require.Eventually(t, func() bool { return dials.Load() >= 8 }, 10*time.Second, 5*time.Millisecond)
	cancel()
	<-done

	require.EqualValues(t, 1, max[1].Load(), "target 1 never overlaps itself")
	require.EqualValues(t, 1, max[2].Load(), "target 2 never overlaps itself")
	require.EqualValues(t, 2, gmax.Load(), "different targets poll concurrently")
}

func TestPollOnceSkipsWhileInFlight(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	var dials atomic.Int32
	p := New(Deps{Store: st, Box: box, Dial: func(snmp.Target) (snmp.Session, error) {
		if dials.Add(1) == 1 {
			entered <- struct{}{}
			<-release
		}
		return walkSession(t, m400Walk), nil
	}})
	tg := v2Target(box, 1)
	go p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	<-entered
	p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg) // returns at once
	require.EqualValues(t, 1, dials.Load())
	close(release)
	require.Eventually(t, func() bool { return len(st.pollsFor(1)) == 1 }, 5*time.Second, 5*time.Millisecond)
}

func TestIntervalClamp(t *testing.T) {
	for in, want := range map[int]int{0: 60, -5: 60, 5: 10, 10: 10, 60: 60, 600: 600, 601: 600} {
		require.Equal(t, want, intervalS(in), "in=%d", in)
	}
}

func TestErrorsNeverCarrySecrets(t *testing.T) {
	// The poll error text is built only from scrubbed snmp errors and field
	// names; this guards the formatting of the undecryptable path.
	box := newBox(t)
	st := &fakeStore{}
	tg := v2Target(box, 1)
	tg.CommunityEnc = []byte(community) // plaintext stored by mistake: still never echoed
	p := New(Deps{Store: st, Box: box, Dial: func(snmp.Target) (snmp.Session, error) { return nil, nil }})
	p.PollOnce(context.Background(), server(1, "192.0.2.1"), tg)
	ss := st.statusesFor(1)
	require.Len(t, ss, 1)
	require.False(t, strings.Contains(ss[0].ErrText, community))
	require.False(t, strings.Contains(st.pollsFor(1)[0].Err, community))
}

// gateSession blocks Get while gate is set, until ctx ends.
type gateSession struct {
	snmp.Session
	gate    *atomic.Bool
	entered chan<- struct{}
}

func (g gateSession) Get(ctx context.Context, oids []string) ([]snmp.VarBind, error) {
	if g.gate.Load() {
		select {
		case g.entered <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return g.Session.Get(ctx, oids)
}

func TestPollerForgetsTargetDisabledMidPoll(t *testing.T) {
	box := newBox(t)
	tg := v2Target(box, 1)
	tg.PollIntervalS = 10
	st := &fakeStore{servers: []store.Server{server(1, "192.0.2.1")}, targets: []store.SNMPTarget{tg}}
	var gate atomic.Bool
	entered := make(chan struct{}, 1)
	p := New(Deps{Store: st, Box: box, MinRateWindow: time.Nanosecond,
		Dial: func(snmp.Target) (snmp.Session, error) {
			return gateSession{Session: walkSession(t, m400Walk), gate: &gate, entered: entered}, nil
		}})
	p.unit = time.Millisecond
	p.reloadEvery = 5 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	defer func() { cancel(); <-done }()

	// Two written polls: state committed and a rate produced.
	require.Eventually(t, func() bool { return len(st.pollsFor(1)) >= 2 }, 5*time.Second, time.Millisecond)
	require.NotNil(t, st.pollsFor(1)[1].Rate, "the test needs a rate before the disable")

	// Disable while a poll is in flight.
	gate.Store(true)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("no poll in flight")
	}
	st.mu.Lock()
	st.targets[0].Enabled = false
	st.mu.Unlock()
	require.Eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		_, ok := p.state[1]
		return !ok
	}, 5*time.Second, time.Millisecond, "state dropped once the in-flight poll returned")

	before := len(st.pollsFor(1))
	gate.Store(false)
	st.mu.Lock()
	st.targets[0].Enabled = true
	st.mu.Unlock()
	require.Eventually(t, func() bool { return len(st.pollsFor(1)) > before }, 5*time.Second, time.Millisecond)

	first := st.pollsFor(1)[before]
	require.True(t, first.OK)
	require.NotEmpty(t, first.States, "first poll after re-enable writes all states")
	var texts int
	for _, m := range first.Metrics {
		if m.Text != nil {
			texts++
		}
	}
	require.Positive(t, texts, "first poll after re-enable writes all strings")
	require.Nil(t, first.Rate, "no rate spans the disabled period")
}

// panicSession panics on Get, as a third-party SNMP library bug might.
type panicSession struct {
	snmp.Session
	val any
}

func (p panicSession) Get(context.Context, []string) ([]snmp.VarBind, error) { panic(p.val) }

// errSession fails Get with a fixed error.
type errSession struct {
	snmp.Session
	err error
}

func (e errSession) Get(context.Context, []string) ([]snmp.VarBind, error) { return nil, e.err }

func TestPollerRateGapWiring(t *testing.T) {
	oidStarted := meinberg.OIDMbgLtNgNtpCCStartedAt + ".0"
	const base, started = 248735, 1_700_000_000
	type call struct {
		total, startedAt uint64
	}
	calls := []call{
		{base, started},            // 1: first sample
		{base + 600, started + 1},  // 2: CC restarted: no rate; replaces prev
		{base + 1200, started + 1}, // 3: normal: rate over 60 s from poll 2
		{base + 1250, started + 1}, // 4: only 5 s after poll 3: no rate, prev stays poll 3
		{base + 1850, started + 1}, // 5: rate over 65 s from poll 3
	}
	gaps := []time.Duration{0, 60 * time.Second, 60 * time.Second, 5 * time.Second, 60 * time.Second}

	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	var n atomic.Int32
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		c := calls[n.Add(1)-1]
		return overrideSession{walkSession(t, m400Walk), map[string]snmp.VarBind{
			oidTotalRequests: {OID: oidTotalRequests, Type: snmp.VBCounter64, Uint: c.total},
			oidStarted:       {OID: oidStarted, Type: snmp.VBCounter64, Uint: c.startedAt},
		}}, nil
	}, clk.Now)

	tg := v2Target(box, 1)
	for _, g := range gaps {
		clk.Add(g)
		p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	}
	polls := st.pollsFor(1)
	require.Len(t, polls, 5)
	for _, pl := range polls {
		require.True(t, pl.OK)
	}
	require.Nil(t, polls[0].Rate)
	require.Nil(t, polls[1].Rate, "no rate across a counter session restart")
	require.NotNil(t, polls[2].Rate, "the post-gap sample replaced prev, so the next poll has a rate")
	require.InDelta(t, 10.0, polls[2].Rate.PerSecond, 1e-9)
	require.Equal(t, int64(60*time.Second), polls[2].Rate.WindowNs)
	require.Nil(t, polls[3].Rate, "a window under MinRateWindow stores no rate")
	require.NotNil(t, polls[4].Rate)
	require.Equal(t, int64(65*time.Second), polls[4].Rate.WindowNs, "the short poll kept the older sample")
	require.InDelta(t, 10.0, polls[4].Rate.PerSecond, 1e-9)
}

func TestErrTextCutsStackAndCaps(t *testing.T) {
	dump := "snmp: get: recovered: boom Stack: goroutine 1 [running]:\nmain.main()\n" + strings.Repeat("x", 8000)
	require.Equal(t, "snmp: get: recovered: boom", errText(errors.New(dump)))

	long := strings.Repeat("a", 511) + "é" + strings.Repeat("b", 100) // é spans bytes 511-512
	got := capText(long)
	require.LessOrEqual(t, len(got), maxErrText)
	require.True(t, utf8.ValidString(got))
	require.Equal(t, strings.Repeat("a", 511), got)

	require.Equal(t, "short", capText("short"))
}

func TestPollerStoresCappedErrorWithoutStack(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	dump := "snmp: get: recovered: boom Stack: goroutine 1 [running]:\n" + strings.Repeat("x", 8000)
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return errSession{walkSession(t, m400Walk), errors.New(dump)}, nil
	}, time.Now)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), v2Target(box, 1))
	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	require.False(t, polls[0].OK)
	require.NotContains(t, polls[0].Err, "Stack:")
	require.NotContains(t, polls[0].Err, "goroutine")
	require.LessOrEqual(t, len(polls[0].Err), maxErrText)
	ss := st.statusesFor(1)
	require.Len(t, ss, 1)
	require.Equal(t, polls[0].Err, ss[0].ErrText)
}

func TestPollerRecoversSessionPanic(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	var n atomic.Int32
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		if n.Add(1) == 1 {
			return panicSession{walkSession(t, m400Walk), "kaboom Stack: goroutine 7\n" + strings.Repeat("y", 9000)}, nil
		}
		return walkSession(t, m400Walk), nil
	}, time.Now)
	tg := v2Target(box, 1)
	require.NotPanics(t, func() { p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg) })
	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	require.False(t, polls[0].OK)
	require.Contains(t, polls[0].Err, "internal error: panic")
	require.Contains(t, polls[0].Err, "kaboom")
	require.NotContains(t, polls[0].Err, "goroutine")
	require.Len(t, st.statusesFor(1), 1)
	require.Equal(t, polls[0].Err, st.statusesFor(1)[0].ErrText)

	// The target is not stuck busy: the next poll runs and succeeds.
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	polls = st.pollsFor(1)
	require.Len(t, polls, 2)
	require.True(t, polls[1].OK)
}

// panicStore panics on the first InsertSNMPPoll.
type panicStore struct {
	*fakeStore
	n atomic.Int32
}

func (s *panicStore) InsertSNMPPoll(ctx context.Context, r store.SNMPPollRecord) error {
	if s.n.Add(1) == 1 {
		panic("store exploded")
	}
	return s.fakeStore.InsertSNMPPoll(ctx, r)
}

func TestRunnerSurvivesPanicOutsideSession(t *testing.T) {
	box := newBox(t)
	fs := &fakeStore{servers: []store.Server{server(1, "192.0.2.10")}}
	fs.targets = []store.SNMPTarget{v2Target(box, 1)}
	st := &panicStore{fakeStore: fs}
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil
	}, time.Now)
	p.unit = time.Millisecond // 10 s minimum interval becomes 10 ms
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); p.Run(ctx) }()
	require.Eventually(t, func() bool { return len(fs.pollsFor(1)) >= 2 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	<-done
}

func TestPanicInLockedSectionDoesNotDeadlock(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil
	}, time.Now)
	tg := v2Target(box, 1)

	var once atomic.Bool
	rowsHook = func() {
		if once.CompareAndSwap(false, true) {
			panic("rows exploded")
		}
	}
	t.Cleanup(func() { rowsHook = nil })

	done := make(chan struct{})
	go func() {
		defer close(done)
		p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg) // panic is contained: failed poll
		p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg) // would block on a held p.mu
		p.forget(1)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock: p.mu left held after a panic in a locked section")
	}
	polls := st.pollsFor(1)
	require.Len(t, polls, 2)
	require.False(t, polls[0].OK)
	require.Contains(t, polls[0].Err, "rows exploded")
	require.True(t, polls[1].OK)
}

func TestRecoveredPanicTextIsScrubbed(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return panicSession{walkSession(t, m400Walk), "boom " + community + " end"}, nil
	}, time.Now)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), v2Target(box, 1))
	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	require.Contains(t, polls[0].Err, "boom *** end")
	require.NotContains(t, polls[0].Err, community)
	require.NotContains(t, st.statusesFor(1)[0].ErrText, community)
}

func TestPanicTextSurvivesPanicWhileScrubbing(t *testing.T) {
	box := newBox(t)
	p := newTestPoller(t, &fakeStore{}, &secret.Box{}, nil, time.Now) // zero Box: Open panics
	tg := v2Target(box, 1)
	require.Panics(t, func() { _, _ = p.credentials(tg) }, "precondition: credentials panics")
	var got string
	require.NotPanics(t, func() { got = p.panicText("boom "+community, tg) })
	require.Equal(t, "internal error: panic", got)
}

func TestPollerRefclockOffsetIntRowEveryPoll(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return walkSession(t, m400Walk), nil // offset "-0.001079" ms on both polls
	}, clk.Now)
	tg := v2Target(box, 1)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)
	clk.Add(60 * time.Second)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), tg)

	polls := st.pollsFor(1)
	require.Len(t, polls, 2)
	rowsOf := func(r store.SNMPPollRecord) (ints, texts int) {
		for _, m := range r.Metrics {
			if m.Key != "mbgLtNgNtpRefclockOffset" {
				continue
			}
			require.Equal(t, "0", m.Idx)
			if m.Int != nil {
				require.EqualValues(t, -1079, *m.Int)
				ints++
			}
			if m.Text != nil {
				texts++
			}
		}
		return
	}
	i0, t0 := rowsOf(polls[0])
	i1, t1 := rowsOf(polls[1])
	require.Equal(t, 1, i0)
	require.Equal(t, 1, i1, "an int row on every poll, also when the value is unchanged")
	require.Equal(t, 1, t0)
	require.Equal(t, 0, t1, "the text row stays change-only")
}

func TestPollerRefclockOffsetUnparseableWritesNoIntRow(t *testing.T) {
	box := newBox(t)
	st := &fakeStore{}
	clk := newClock(time.Unix(1_800_000_000, 0))
	oid := meinberg.OIDMbgLtNgNtpRefclockOffset + ".0"
	p := newTestPoller(t, st, box, func(snmp.Target) (snmp.Session, error) {
		return overrideSession{walkSession(t, m400Walk), map[string]snmp.VarBind{
			oid: {OID: oid, Type: snmp.VBString, Str: "n/a"}}}, nil
	}, clk.Now)
	p.PollOnce(context.Background(), server(1, "192.0.2.10"), v2Target(box, 1))
	polls := st.pollsFor(1)
	require.Len(t, polls, 1)
	for _, m := range polls[0].Metrics {
		if m.Key == "mbgLtNgNtpRefclockOffset" {
			require.Nil(t, m.Int)
			require.NotNil(t, m.Text, "the text row is still written")
		}
	}
}
