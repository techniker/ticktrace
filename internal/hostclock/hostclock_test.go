//go:build linux

package hostclock

import (
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestDecodeSynced(t *testing.T) {
	// STA_NANO set: offset field in ns; freq is scaled ppm (2^-16) -> FreqPPB = freq*1000/65536
	r := decode(unix.Timex{Status: unix.STA_PLL | unix.STA_NANO, Offset: 1500, Freq: 65536, Maxerror: 20, Esterror: 3, Tai: 37}, 42)
	require.True(t, r.Synced)
	require.Equal(t, int64(1500), r.OffsetNs)
	require.InDelta(t, 1000.0, r.FreqPPB, 1e-9)
	require.Equal(t, int64(20), r.MaxErrorUs)
	require.Equal(t, int64(3), r.EstErrorUs)
	require.Equal(t, int32(37), r.TAI)
	require.Equal(t, int64(42), r.AtNs)
	require.Equal(t, int32(unix.STA_PLL|unix.STA_NANO), r.Status)
}

func TestDecodeUnsync(t *testing.T) {
	// STA_UNSYNC set -> not synced; without STA_NANO the offset is in microseconds.
	r := decode(unix.Timex{Status: unix.STA_UNSYNC, Offset: 7, Freq: -32768}, 5)
	require.False(t, r.Synced)
	require.Equal(t, int64(7000), r.OffsetNs)
	require.InDelta(t, -500.0, r.FreqPPB, 1e-9)
}

func TestReadLive(t *testing.T) {
	r, err := Read()
	require.NoError(t, err)
	require.Positive(t, r.AtNs)
}
