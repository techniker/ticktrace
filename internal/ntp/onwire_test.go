package ntp_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestOnWire(t *testing.T) {
	e := ntp.Exchange{T1: 100, T2: 150, T3: 151, T4: 120}
	require.Equal(t, int64(41), e.Offset()) // (50+31)/2 = 40.5 → 41
	require.Equal(t, int64(19), e.Delay())
	n := ntp.Exchange{T1: 100, T2: 50, T3: 51, T4: 120}
	require.Equal(t, int64(-60), n.Offset()) // (-50 + -69)/2 = -59.5 → -60
}

func TestOnWireLargeValuesNoOverflow(t *testing.T) {
	base := time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC).UnixNano()
	e := ntp.Exchange{T1: base, T2: base + 1_000_500, T3: base + 1_000_600, T4: base + 2_000}
	require.Equal(t, int64(999_550), e.Offset())
	require.Equal(t, int64(1_900), e.Delay())
}
