package adminsvc

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

type fakeProber struct {
	host  string
	port  uint16
	cr    ntp.CycleResult
	err   error
	block chan struct{}
}

func (p *fakeProber) Probe(ctx context.Context, host string, port uint16) (ntp.CycleResult, error) {
	p.host, p.port = host, port
	if p.block != nil {
		select {
		case <-p.block:
		case <-ctx.Done():
			return ntp.CycleResult{Best: -1}, ctx.Err()
		}
	}
	return p.cr, p.err
}

// leakyPoller echoes the target's own credentials (opened with the box,
// as the real poller does) everywhere a library might: error text, metric
// text, state labels and the snapshot.
type leakyPoller struct {
	box   *secret.Box
	calls int
	got   store.SNMPTarget
	fail  bool
}

func (p *leakyPoller) Poll(_ context.Context, srv store.Server, t store.SNMPTarget) (store.SNMPPollRecord, error) {
	p.calls++
	p.got = t
	open := func(b []byte, field string) string {
		if len(b) == 0 {
			return ""
		}
		pt, err := p.box.Open(b, secret.AAD(t.ServerID, field))
		if err != nil {
			panic(err)
		}
		return string(pt)
	}
	creds := []string{open(t.CommunityEnc, snmppoll.FieldCommunity), open(t.V3AuthPassEnc, snmppoll.FieldV3AuthPass),
		open(t.V3PrivPassEnc, snmppoll.FieldV3PrivPass)}
	leak := "x " + strings.Join(creds, " ")
	quoted, _ := json.Marshal(leak)
	txt := "sysDescr " + leak
	rec := store.SNMPPollRecord{
		ServerID: srv.ID, AtNs: 1_700_000_000_000_000_000, DurationNs: 5e6, Profile: "ltng", OK: !p.fail,
		Metrics:  []store.SNMPMetricRow{{Key: "sysDescr", Text: &txt}},
		States:   []store.SNMPStateRow{{Key: "state", Value: 1, Label: leak}},
		Snapshot: []byte(`{"model":"M400","note":` + string(quoted) + `,"nested":{"k":[` + string(quoted) + `]}}`),
	}
	if p.fail {
		rec.Err = "snmp: auth failure for " + leak
		return rec, errors.New(rec.Err)
	}
	return rec, nil
}

func sampleCycle() ntp.CycleResult {
	base := int64(1_700_000_000_000_000_000)
	r := ntp.RequestRecord{T1: base, T2: base + 1000, T3: base + 2000, T4: base + 3000, OffsetNs: 0, DelayNs: 2000,
		Stratum: 1, Precision: -20, RefID: [4]byte{'G', 'P', 'S', 0}, TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel,
		HasHeader: true, HasTimes: true}
	k := ntp.RequestRecord{Kiss: "RATE", Reject: ntp.RejectReason("kiss"), HasHeader: true}
	return ntp.CycleResult{Addr: netip.MustParseAddrPort("192.0.2.1:123"), Requests: []ntp.RequestRecord{r, k}, Best: 0, Kiss: "RATE"}
}

func newTester(t *testing.T) (*Tester, *Servers, *fakeStore, *fakeProber, *leakyPoller) {
	s, f := newServers(t)
	p := &fakeProber{cr: sampleCycle()}
	lp := &leakyPoller{box: testBox(t)}
	return NewTester(f, p, lp, testBox(t)), s, f, p, lp
}

func TestTestNowRunsBurstAndPollScrubbed(t *testing.T) {
	ctx := context.Background()
	tn, s, f, p, lp := newTester(t)
	in := baseInput()
	in.Port = 1123
	v, _, _ := s.Create(ctx, in)
	_, _, err := s.SetSNMP(ctx, v.ID, v3in(), "")
	require.NoError(t, err)
	before := f.targets[v.ID]

	res, err := tn.TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, "ntp1.example.org", p.host)
	assert.Equal(t, uint16(1123), p.port)
	require.NotNil(t, res.NTP)
	assert.Equal(t, "192.0.2.1:123", res.NTP.Addr)
	assert.Equal(t, 0, res.NTP.Best)
	assert.Equal(t, "RATE", res.NTP.Kiss)
	require.Len(t, res.NTP.Requests, 2)
	assert.Equal(t, "2023-11-14T22:13:20Z", res.NTP.Requests[0].T1)
	assert.Equal(t, "2023-11-14T22:13:20.000003Z", res.NTP.Requests[0].T4)
	assert.Equal(t, "GPS", res.NTP.Requests[0].RefID)
	assert.Equal(t, "kernel", res.NTP.Requests[0].TxSrc)
	assert.Empty(t, res.NTP.Requests[1].T2, "absent times stay empty")

	require.NotNil(t, res.SNMP)
	assert.True(t, res.SNMP.OK)
	assert.Equal(t, "ltng", res.SNMP.Profile)
	require.Len(t, res.SNMP.Metrics, 1)
	assert.Contains(t, res.SNMP.Metrics[0].Value, "sysDescr")
	assert.NotEmpty(t, res.SNMP.Snapshot)
	secretscan.AssertNone(t, res, allSecrets...)

	assert.Equal(t, 1, lp.calls)
	assert.Equal(t, before, f.targets[v.ID], "the test changes no stored state")
	assert.Equal(t, 1, f.servers[v.ID].BackoffMult, "a RATE in a test is shown, not applied")
}

func TestTestNowScrubsFailedPoll(t *testing.T) {
	ctx := context.Background()
	tn, s, _, _, lp := newTester(t)
	lp.fail = true
	v, _, _ := s.Create(ctx, baseInput())
	_, _, _ = s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	res, err := tn.TestNow(ctx, v.ID)
	require.NoError(t, err, "a failed poll is a result, not an error")
	require.NotNil(t, res.SNMP)
	assert.False(t, res.SNMP.OK)
	assert.Contains(t, res.SNMP.Error, "auth failure")
	secretscan.AssertNone(t, res, allSecrets...)
}

func TestTestNowWithoutSNMP(t *testing.T) {
	ctx := context.Background()
	tn, s, _, p, lp := newTester(t)
	p.err = errors.New("resolve: no such host")
	v, _, _ := s.Create(ctx, baseInput())
	res, err := tn.TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Nil(t, res.SNMP)
	assert.Equal(t, 0, lp.calls)
	assert.Contains(t, res.NTP.Error, "no such host")
	_, err = tn.TestNow(ctx, 999)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestTestNowTimeoutAndBusy(t *testing.T) {
	ctx := context.Background()
	tn, s, _, p, _ := newTester(t)
	tn.timeout = 50 * time.Millisecond
	p.block = make(chan struct{})
	v, _, _ := s.Create(ctx, baseInput())

	var wg sync.WaitGroup
	wg.Add(1)
	start := time.Now()
	var res TestResult
	var err1 error
	go func() { defer wg.Done(); res, err1 = tn.TestNow(ctx, v.ID) }()
	// While the first test runs, a second one for the same server is refused.
	require.Eventually(t, func() bool { return tn.isBusy(v.ID) }, time.Second, time.Millisecond)
	_, err := tn.TestNow(ctx, v.ID)
	require.ErrorIs(t, err, ErrBusy)
	wg.Wait()
	require.NoError(t, err1)
	assert.Less(t, time.Since(start), 2*time.Second, "bounded by the timeout")
	assert.Contains(t, res.NTP.Error, "deadline")
	assert.False(t, tn.isBusy(v.ID))
}

func TestBurstProberResolvesAndBursts(t *testing.T) {
	tr := &countingTransport{}
	bp := BurstProber{
		Transport: tr,
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("::ffff:192.0.2.7")}, nil
		},
		Burst: ntp.BurstConfig{Count: 2, Spacing: time.Millisecond, Timeout: time.Millisecond,
			Nonce: func() ntp.Time64 { return 1 }, Sleep: func(context.Context, time.Duration) error { return nil }},
	}
	cr, err := bp.Probe(context.Background(), "ntp.example", 123)
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.7:123", cr.Addr.String())
	assert.Equal(t, 2, tr.n)
	_, err = BurstProber{Transport: tr, Resolve: func(context.Context, string) ([]netip.Addr, error) { return nil, nil }}.
		Probe(context.Background(), "ntp.example", 123)
	require.Error(t, err)
}

type countingTransport struct{ n int }

func (c *countingTransport) Exchange(context.Context, netip.AddrPort, [ntp.PacketSize]byte, time.Duration) (ntp.Result, error) {
	c.n++
	return ntp.Result{}, ntp.ErrTimeout
}
