package ntp_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func goodServerPacket() ntp.Packet {
	return ntp.Packet{
		LI: 0, VN: 4, Mode: 4, Stratum: 1,
		Poll: 6, Precision: -20,
		RefID:    [4]byte{'G', 'P', 'S', 0},
		RefTime:  0x0000000100000000,
		OrigTime: 0x0000000200000000,
		RecvTime: 0x0000000200000010,
		XmitTime: 0x0000000200000020,
	}
}

func TestCheckGood(t *testing.T) {
	p := goodServerPacket()
	require.Equal(t, ntp.Verdict{}, ntp.Check(p, p.OrigTime))
}

func TestCheckBogusOrigin(t *testing.T) {
	p := goodServerPacket()
	p.OrigTime = 99
	require.Equal(t, ntp.RejectBogusOrigin, ntp.Check(p, 42).Reason)
}

func TestCheckKiss(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 0
	copy(p.RefID[:], "RATE")
	v := ntp.Check(p, p.OrigTime)
	require.Equal(t, "RATE", v.Kiss)
	require.Equal(t, ntp.RejectNone, v.Reason)
}

func TestCheckKissTrimsNUL(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 0
	p.RefID = [4]byte{'X', 'Y', 0, 0}
	require.Equal(t, "XY", ntp.Check(p, p.OrigTime).Kiss)
}

func TestCheckStratum0NonASCIIRefID(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 0
	p.RefID = [4]byte{0xC0, 0xA8, 0, 1}
	v := ntp.Check(p, p.OrigTime)
	require.Equal(t, ntp.RejectStratum, v.Reason)
	require.Equal(t, "", v.Kiss)
}

func TestCheckKissWithBogusOriginIgnored(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 0
	copy(p.RefID[:], "DENY")
	p.OrigTime = 1
	v := ntp.Check(p, 2)
	require.Equal(t, "", v.Kiss)
	require.Equal(t, ntp.RejectBogusOrigin, v.Reason)
}

func TestCheckUnsyncFlagged(t *testing.T) {
	p := goodServerPacket()
	p.LI = 3
	v := ntp.Check(p, p.OrigTime)
	require.True(t, v.Unsync)
	require.Equal(t, ntp.RejectNone, v.Reason)
}

func TestCheckStratum16Unsync(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 16
	v := ntp.Check(p, p.OrigTime)
	require.True(t, v.Unsync)
	require.Equal(t, ntp.RejectNone, v.Reason)
}

func TestCheckStratum17Rejected(t *testing.T) {
	p := goodServerPacket()
	p.Stratum = 17
	require.Equal(t, ntp.RejectStratum, ntp.Check(p, p.OrigTime).Reason)
}

func TestCheckModeNotServer(t *testing.T) {
	p := goodServerPacket()
	p.Mode = 3
	require.Equal(t, ntp.RejectMode, ntp.Check(p, p.OrigTime).Reason)
}

func TestCheckZeroXmit(t *testing.T) {
	p := goodServerPacket()
	p.XmitTime = 0
	require.Equal(t, ntp.RejectZeroXmit, ntp.Check(p, p.OrigTime).Reason)
}

func TestCheckRootDistance(t *testing.T) {
	p := goodServerPacket()
	p.RootDispersion = 16 << 16 // 16 s
	require.Equal(t, ntp.RejectRootDistance, ntp.Check(p, p.OrigTime).Reason)

	p = goodServerPacket()
	p.RootDelay = 32 << 16 // 32 s / 2 = 16 s
	require.Equal(t, ntp.RejectRootDistance, ntp.Check(p, p.OrigTime).Reason)

	p = goodServerPacket()
	p.RootDispersion = 15 << 16
	require.Equal(t, ntp.RejectNone, ntp.Check(p, p.OrigTime).Reason)
}

func TestCheckNegativeDelay(t *testing.T) {
	// precision -20 ≈ 0.95 µs tolerance; -2 µs must be rejected, -500 ns tolerated
	require.Equal(t, ntp.RejectNegativeDelay, ntp.CheckDelay(-2000, -20))
	require.Equal(t, ntp.RejectNone, ntp.CheckDelay(-500, -20))
	require.Equal(t, ntp.RejectNone, ntp.CheckDelay(1000, -20))
}

func TestCheckDelayToleranceBounds(t *testing.T) {
	require.Equal(t, ntp.RejectNone, ntp.CheckDelay(-953, -20))
	require.Equal(t, ntp.RejectNegativeDelay, ntp.CheckDelay(-954, -20))
	require.Equal(t, ntp.RejectNone, ntp.CheckDelay(-1_000_000_000, 0))
	require.Equal(t, ntp.RejectNegativeDelay, ntp.CheckDelay(-1_000_000_001, 0))
	require.Equal(t, ntp.RejectNegativeDelay, ntp.CheckDelay(-1, -128))
	require.Equal(t, ntp.RejectNone, ntp.CheckDelay(math.MinInt64+1, 127))
}
