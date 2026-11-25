package ntp_test

import (
	"encoding/binary"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

// buildReply returns a valid mode-4 server reply to req: OrigTime is the
// request's XmitTime, RecvTime and XmitTime are the current wall clock.
func buildReply(req []byte) []byte {
	b := make([]byte, ntp.PacketSize)
	b[0] = 4<<3 | 4 // LI=0 VN=4 Mode=4
	b[1] = 1        // stratum 1
	b[3] = 0xEC     // precision -20
	copy(b[12:16], "TEST")
	now := uint64(ntp.FromUnixNano(time.Now().UnixNano()))
	binary.BigEndian.PutUint64(b[16:], now)
	copy(b[24:32], req[40:48])
	binary.BigEndian.PutUint64(b[32:], now)
	binary.BigEndian.PutUint64(b[40:], now)
	return b
}

// startEchoServer runs a UDP responder on 127.0.0.1 that answers every
// request with buildReply.
func startEchoServer(t *testing.T) netip.AddrPort {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	go func() {
		buf := make([]byte, 1024)
		for {
			n, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			if n < ntp.PacketSize {
				continue
			}
			_, _ = conn.WriteToUDPAddrPort(buildReply(buf[:n]), from)
		}
	}()
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

// blackholeAddr returns the address of a local UDP socket that never replies.
func blackholeAddr(t *testing.T) netip.AddrPort {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}
