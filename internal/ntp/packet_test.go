package ntp_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestEncodeRequestHeader(t *testing.T) {
	b := ntp.EncodeRequest(0x0102030405060708)
	require.Equal(t, byte(0x23), b[0]) // LI=0 VN=4 Mode=3
	require.Equal(t, []byte{1, 2, 3, 4, 5, 6, 7, 8}, b[40:48])
	require.Equal(t, make([]byte, 39), b[1:40])
}

func TestDecodeShort(t *testing.T) {
	_, err := ntp.Decode(make([]byte, 47))
	require.ErrorIs(t, err, ntp.ErrShortPacket)
}

func TestDecodeFields(t *testing.T) {
	b := make([]byte, 48+20) // trailing extension bytes are ignored
	b[0] = 3<<6 | 4<<3 | 4
	b[1], b[2], b[3] = 2, 6, 0xEC // stratum 2, poll 6, precision -20
	copy(b[4:8], []byte{0, 1, 0, 0})
	copy(b[8:12], []byte{0, 2, 0x80, 0})
	copy(b[12:16], "GPS\x00")
	copy(b[16:24], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	copy(b[24:32], []byte{9, 10, 11, 12, 13, 14, 15, 16})
	copy(b[32:40], []byte{17, 18, 19, 20, 21, 22, 23, 24})
	copy(b[40:48], []byte{25, 26, 27, 28, 29, 30, 31, 32})
	p, err := ntp.Decode(b)
	require.NoError(t, err)
	require.Equal(t, ntp.Packet{
		LI: 3, VN: 4, Mode: 4, Stratum: 2, Poll: 6, Precision: -20,
		RootDelay: 0x00010000, RootDispersion: 0x00028000,
		RefID:    [4]byte{'G', 'P', 'S', 0},
		RefTime:  0x0102030405060708,
		OrigTime: 0x090a0b0c0d0e0f10,
		RecvTime: 0x1112131415161718,
		XmitTime: 0x191a1b1c1d1e1f20,
	}, p)
}

func TestDecodeEncodeRequestRoundTrip(t *testing.T) {
	b := ntp.EncodeRequest(77)
	p, err := ntp.Decode(b[:])
	require.NoError(t, err)
	require.Equal(t, uint8(0), p.LI)
	require.Equal(t, uint8(4), p.VN)
	require.Equal(t, uint8(3), p.Mode)
	require.Equal(t, ntp.Time64(77), p.XmitTime)
}
