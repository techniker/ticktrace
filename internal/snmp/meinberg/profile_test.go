package meinberg

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmp/snmptest"
)

const (
	m400Walk  = "testdata/lantime-m400-fw7.10.walk"
	mbgosWalk = "testdata/mbgos-synthetic.walk"
	// microSyncWalk is recorded from a microSync trx (redacted).
	microSyncWalk = "testdata/microsync-trx.walk"
)

// walkVariant writes the fixture with lines containing any of drop removed
// and extra appended, and returns a session over it.
func walkVariant(t *testing.T, path string, drop []string, extra ...string) snmp.Session {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var out []string
lines:
	for _, l := range strings.Split(string(b), "\n") {
		for _, d := range drop {
			if strings.Contains(l, d) {
				continue lines
			}
		}
		out = append(out, l)
	}
	out = append(out, extra...)
	p := filepath.Join(t.TempDir(), "v.walk")
	require.NoError(t, os.WriteFile(p, []byte(strings.Join(out, "\n")+"\n"), 0o600))
	s, err := snmptest.FromWalkFile(p)
	require.NoError(t, err)
	return s
}

func fixture(t *testing.T, path string) snmp.Session {
	t.Helper()
	s, err := snmptest.FromWalkFile(path)
	require.NoError(t, err)
	return s
}

func TestDetectFixture(t *testing.T) {
	ctx := context.Background()
	p, err := Detect(ctx, fixture(t, m400Walk))
	require.NoError(t, err)
	require.Equal(t, ProfileLTNG, p)

	p, err = Detect(ctx, fixture(t, mbgosWalk))
	require.NoError(t, err)
	require.Equal(t, ProfileMbgOS, p)

	p, err = Detect(ctx, fixture(t, microSyncWalk))
	require.NoError(t, err)
	require.Equal(t, ProfileMbgOS, p)

	empty := filepath.Join(t.TempDir(), "e.walk")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	s, err := snmptest.FromWalkFile(empty)
	require.NoError(t, err)
	_, err = Detect(ctx, s)
	require.Error(t, err)
}

func TestDetectLTRootIsNotLTNG(t *testing.T) {
	s := walkVariant(t, m400Walk, []string{"1.3.6.1.2.1.1.2.0"},
		".1.3.6.1.2.1.1.2.0 = OID: .1.3.6.1.4.1.5597.3")
	p, err := Detect(context.Background(), s)
	require.NoError(t, err)
	require.Equal(t, ProfileLT, p) // 5597.3 is not a prefix match for 5597.30
}

func TestDetectByProbeWhenSysObjectIDGeneric(t *testing.T) {
	generic := ".1.3.6.1.2.1.1.2.0 = OID: .1.3.6.1.4.1.8072.3.2.10"
	ctx := context.Background()
	p, err := Detect(ctx, walkVariant(t, m400Walk, []string{"1.3.6.1.2.1.1.2.0"}, generic))
	require.NoError(t, err)
	require.Equal(t, ProfileLTNG, p)

	p, err = Detect(ctx, walkVariant(t, mbgosWalk, []string{"1.3.6.1.2.1.1.2.0"}, generic))
	require.NoError(t, err)
	require.Equal(t, ProfileMbgOS, p)

	p, err = Detect(ctx, walkVariant(t, microSyncWalk, []string{"1.3.6.1.2.1.1.2.0"}, generic))
	require.NoError(t, err)
	require.Equal(t, ProfileMbgOS, p)

	lt := walkVariant(t, m400Walk, []string{"5597.30.0.0.2.0", "1.3.6.1.2.1.1.2.0"}, generic,
		".1.3.6.1.4.1.5597.3.0.1.0 = STRING: \"V5.34\"")
	p, err = Detect(ctx, lt)
	require.NoError(t, err)
	require.Equal(t, ProfileLT, p)
}

func TestCollectLTNGSharesAtNs(t *testing.T) {
	calls := 0
	now := func() time.Time { calls++; return time.Unix(1000, int64(calls)) }
	poll, err := Collect(context.Background(), fixture(t, m400Walk), ProfileLTNG, now)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, int64(1000_000_000_001), poll.AtNs)
	names := map[string]bool{}
	for _, v := range poll.Values {
		names[v.Name] = true
	}
	for _, n := range []string{"mbgLtNgNtpCCTotalRequests", "mbgLtNgSubagentTimeticks", "mbgLtNgNtpCCStartedAt",
		"mbgLtNgListOfPendingAlarms", "mbgLtNgRefclockType", "mbgLtNgRefclockGpsLatitude",
		"mbgLtNgSysPsStatus", "mbgLtNgEthPortLinkState", "mbgLtNgPtpIndex"} {
		require.True(t, names[n], n)
	}
}

func TestCollectUnknownProfile(t *testing.T) {
	_, err := Collect(context.Background(), fixture(t, m400Walk), Profile("x"), time.Now)
	require.Error(t, err)
}

func TestCollectLT(t *testing.T) {
	s := walkVariant(t, m400Walk, nil, ".1.3.6.1.4.1.5597.3.0.1.0 = STRING: \"V5.34\"")
	poll, err := Collect(context.Background(), s, ProfileLT, func() time.Time { return time.Unix(5, 0) })
	require.NoError(t, err)
	snap := BuildSnapshot(poll)
	require.Equal(t, ProfileLT, snap.Profile)
	require.Equal(t, "V5.34", *snap.Device.Firmware)
	require.Equal(t, `"Meinberg LANTIME M400 V7.10.016"`, *snap.Device.SysDescr)
	require.Empty(t, snap.Refclocks)
	require.Nil(t, snap.TempC)
	require.Nil(t, snap.Clients)
}
