package adminsvc

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/hwts"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/store"
)

func TestAuditPage(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	for i := range 5 {
		ts := base.Add(-time.Duration(i) * time.Second)
		f.audit = append(f.audit, store.AuditEntry{ID: int64(100 - i), T: ts, TNs: ts.UnixNano(), ActorID: 3,
			ActorName: "alice", IP: "192.0.2.1", Action: "server.update", Object: "server:1", Result: "success",
			Diff: json.RawMessage(`{"snmp":{"community":"<changed>"}}`)})
	}
	a := NewAudit(f)
	p, err := a.Page(ctx, AuditQuery{Limit: 2, Actor: "alice", Action: "server.update", Result: "success",
		From: base.Add(-time.Hour), To: base.Add(time.Hour)})
	require.NoError(t, err)
	require.Len(t, p.Entries, 2)
	assert.NotEmpty(t, p.NextCursor)
	assert.Equal(t, "2026-11-24T10:00:00Z", p.Entries[0].Time)
	assert.Equal(t, 3, f.lastAF.Limit, "one extra row tells whether a next page exists")
	assert.Equal(t, "alice", f.lastAF.ActorName)
	assert.Equal(t, base.Add(-time.Hour).UnixNano(), f.lastAF.FromNs)
	assert.Equal(t, base.Add(time.Hour).UnixNano(), f.lastAF.ToNs)

	var all []AuditEntryView
	all = append(all, p.Entries...)
	for p.NextCursor != "" {
		p, err = a.Page(ctx, AuditQuery{Limit: 2, Cursor: p.NextCursor})
		require.NoError(t, err)
		all = append(all, p.Entries...)
	}
	require.Len(t, all, 5)
	assert.Equal(t, int64(96), all[4].ID)

	var ve *adminval.Error
	_, err = a.Page(ctx, AuditQuery{Cursor: "!!garbage"})
	require.ErrorAs(t, err, &ve)
	_, err = a.Page(ctx, AuditQuery{Result: "maybe"})
	require.ErrorAs(t, err, &ve)
	_, err = a.Page(ctx, AuditQuery{Limit: 10_000})
	require.ErrorAs(t, err, &ve)
	_, err = a.Page(ctx, AuditQuery{From: base, To: base.Add(-time.Second)})
	require.ErrorAs(t, err, &ve)
	p, err = a.Page(ctx, AuditQuery{})
	require.NoError(t, err)
	assert.Equal(t, DefaultAuditPage+1, f.lastAF.Limit)
}

func TestHealth(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	f.hc = &hostclock.Reading{AtNs: 1_700_000_000_000_000_000, Synced: true, MaxErrorUs: 120, EstErrorUs: 3, OffsetNs: -1500, FreqPPB: 12.5, TAI: 37, Status: 0x2001}
	f.tx, f.rx = "kernel", "kernel"
	f.snmpErrs = []store.SNMPErrorEvent{{ServerID: 1, Label: "M400", TNs: 1_700_000_000_000_000_000, Error: "timeout"}}
	f.kods = []store.KoDEvent{{ServerID: 2, Label: "pool", T: time.Unix(1_700_000_000, 0), Epoch: 5, Kiss: "RATE"}}
	f.servers[1] = store.Server{ID: 1, Label: "M400", IntervalS: 64, BackoffMult: 1, State: "active", Enabled: true}
	f.servers[2] = store.Server{ID: 2, Label: "pool", IntervalS: 64, BackoffMult: 4, State: "active", Enabled: true}
	f.servers[3] = store.Server{ID: 3, Label: "deny", IntervalS: 64, BackoffMult: 1, State: "refused", Enabled: true}

	var asked string
	h := NewHealth(HealthDeps{Store: f, NetworkMode: "host", Interface: "eth0",
		HWTS: func(ifn string) hwts.Capability {
			asked = ifn
			return hwts.Capability{Status: hwts.Supported, Note: hwts.NotUsedNote}
		}})
	v, err := h.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, "eth0", asked)
	assert.True(t, v.HostClock.Available)
	assert.True(t, v.HostClock.Synced)
	assert.Equal(t, int64(-1500), v.HostClock.OffsetNs)
	assert.Equal(t, "2023-11-14T22:13:20Z", v.HostClock.At)
	assert.Equal(t, "kernel", v.Timestamping.TX)
	assert.Equal(t, "host", v.NetworkMode)
	assert.Equal(t, "eth0", v.Interface)
	assert.Equal(t, "supported", v.HardwareTimestamping.Status)
	assert.Equal(t, "not used in this version", v.HardwareTimestamping.Note)
	assert.Equal(t, "supported / not supported — not used in this version", HWTSLabelForm)
	require.Len(t, v.SNMPErrors, 1)
	assert.Equal(t, "2023-11-14T22:13:20Z", v.SNMPErrors[0].Time)
	require.Len(t, v.KoDEvents, 1)
	assert.Equal(t, "RATE", v.KoDEvents[0].Kiss)
	require.Len(t, v.BackedOff, 2, "rate-limited and refused servers are listed for the RATE reset")
	assert.Equal(t, int64(2), v.BackedOff[0].ID)
	assert.Equal(t, 4, v.BackedOff[0].BackoffMult)
	assert.Equal(t, 256, v.BackedOff[0].EffectiveIntervalS)
	assert.Equal(t, "refused", v.BackedOff[1].State)

	// No interface known: unknown, without asking the kernel.
	asked = "untouched"
	h = NewHealth(HealthDeps{Store: f, HWTS: func(ifn string) hwts.Capability { asked = ifn; return hwts.Capability{} }})
	v, err = h.Get(ctx)
	require.NoError(t, err)
	assert.Equal(t, "untouched", asked)
	assert.Equal(t, "unknown", v.HardwareTimestamping.Status)
	assert.Equal(t, "unknown", v.NetworkMode)

	f.hc = nil
	v, _ = h.Get(ctx)
	assert.False(t, v.HostClock.Available)
	secretscan.AssertNone(t, v, allSecrets...)
}
