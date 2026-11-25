package ntp_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestToUnixNanoEra0(t *testing.T) {
	// 2026-11-23T21:23:56.5Z
	ns := time.Date(2026, 11, 23, 21, 23, 56, 500_000_000, time.UTC).UnixNano()
	require.Equal(t, ns, ntp.ToUnixNano(ntp.FromUnixNano(ns), ns))
}

func TestToUnixNanoEraRollover(t *testing.T) {
	// NTP seconds=0 near 2036-02-07T06:28:16Z belongs to era 1
	pivot := time.Date(2036, 3, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	want := time.Date(2036, 2, 7, 6, 28, 16, 0, time.UTC).UnixNano()
	require.Equal(t, want, ntp.ToUnixNano(ntp.Time64(0), pivot))
}

func TestRoundTripSubNanosecondError(t *testing.T) {
	// fraction resolution is 2^-32 s ≈ 0.233 ns; finer than 1 ns, so the round trip of an integer ns is exact
	for _, frac := range []int64{0, 1, 999_999_999, 123_456_789} {
		ns := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano() + frac
		got := ntp.ToUnixNano(ntp.FromUnixNano(ns), ns)
		require.Equal(t, ns, got)
	}
}

func TestFromUnixNanoRoundsFractionToNearest(t *testing.T) {
	// 1 ns = 4.29 fraction units, rounds to 4; 999_999_999 ns = 2^32-4.29
	// units, rounds to 2^32-4.
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	secs := uint64(base.Unix() + 2208988800)
	require.Equal(t, ntp.Time64(secs<<32|4), ntp.FromUnixNano(base.UnixNano()+1))
	require.Equal(t, ntp.Time64(secs<<32|0xfffffffc), ntp.FromUnixNano(base.UnixNano()+999_999_999))
}

func TestToUnixNanoRoundsToNearest(t *testing.T) {
	// 3 fraction units = 0.698 ns -> 1 ns; 2 units = 0.466 ns -> 0 ns.
	pivot := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	secs := uint64(pivot/1e9 + 2208988800)
	require.Equal(t, pivot+1, ntp.ToUnixNano(ntp.Time64(secs<<32|3), pivot))
	require.Equal(t, pivot, ntp.ToUnixNano(ntp.Time64(secs<<32|2), pivot))
}

func TestShortToNano(t *testing.T) {
	require.Equal(t, int64(1_000_000_000), ntp.ShortToNano(0x00010000))
	require.Equal(t, int64(500_000_000), ntp.ShortToNano(0x00008000))
}
