package netmode_test

import (
	"errors"
	"net"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/netmode"
)

// fakeConn is a connected UDP socket that only reports its local address.
type fakeConn struct {
	net.Conn
	local net.Addr
}

func (c fakeConn) LocalAddr() net.Addr { return c.local }
func (c fakeConn) Close() error        { return nil }

// fakeNet routes udp4/udp6 dials to the given local addresses (nil: the
// dial fails, as without a route of that family).
type fakeNet struct {
	v4, v6 net.IP
	dials  []string
	ifaces []net.Interface
	addrs  map[string][]net.Addr
}

func (f *fakeNet) dial(network, addr string) (net.Conn, error) {
	f.dials = append(f.dials, network+" "+addr)
	ip := f.v4
	if network == "udp6" {
		ip = f.v6
	}
	if ip == nil {
		return nil, errors.New("connect: network is unreachable")
	}
	return fakeConn{local: &net.UDPAddr{IP: ip, Port: 40000}}, nil
}

func (f *fakeNet) interfaces() ([]net.Interface, error) { return f.ifaces, nil }

func (f *fakeNet) addrsOf(i net.Interface) ([]net.Addr, error) { return f.addrs[i.Name], nil }

func cidr(s string) *net.IPNet {
	ip, n, err := net.ParseCIDR(s)
	if err != nil {
		panic(err)
	}
	n.IP = ip
	return n
}

func newFakeNet() *fakeNet {
	return &fakeNet{
		ifaces: []net.Interface{{Index: 1, Name: "lo"}, {Index: 2, Name: "eth0"}, {Index: 3, Name: "enp3s0"}},
		addrs: map[string][]net.Addr{
			"lo":     {cidr("127.0.0.1/8"), cidr("::1/128")},
			"eth0":   {cidr("172.17.0.2/16")},
			"enp3s0": {cidr("192.168.1.10/24"), cidr("2001:db8::10/64"), cidr("fe80::1/64")},
		},
	}
}

func drivers(m map[string]string) func(string) (string, error) {
	return func(ifn string) (string, error) {
		d, ok := m[ifn]
		if !ok {
			return "", errors.New("netmode: no such device")
		}
		return d, nil
	}
}

func TestDetectEgressIPv4Veth(t *testing.T) {
	f := newFakeNet()
	f.v4 = net.ParseIP("172.17.0.2")
	m, ifn, err := netmode.DetectEgress(f.dial, f.interfaces, f.addrsOf, drivers(map[string]string{"eth0": "veth"}))
	require.NoError(t, err)
	require.Equal(t, netmode.Isolated, m)
	require.Equal(t, "eth0", ifn)
	require.Equal(t, []string{"udp4 1.1.1.1:123"}, f.dials)
}

func TestDetectEgressIPv6OnlyPhysical(t *testing.T) {
	f := newFakeNet()
	f.v6 = net.ParseIP("2001:db8::10")
	m, ifn, err := netmode.DetectEgress(f.dial, f.interfaces, f.addrsOf, drivers(map[string]string{"enp3s0": "igb"}))
	require.NoError(t, err)
	require.Equal(t, netmode.Host, m)
	require.Equal(t, "enp3s0", ifn)
	require.Equal(t, []string{"udp4 1.1.1.1:123", "udp6 [2606:4700:4700::1111]:123"}, f.dials)
}

func TestDetectEgressNoRoute(t *testing.T) {
	f := newFakeNet()
	m, ifn, err := netmode.DetectEgress(f.dial, f.interfaces, f.addrsOf, drivers(nil))
	require.ErrorIs(t, err, netmode.ErrNoEgress)
	require.Equal(t, netmode.Unknown, m)
	require.Empty(t, ifn)
}

func TestDetectEgressLocalAddrOnNoInterface(t *testing.T) {
	f := newFakeNet()
	f.v4 = net.ParseIP("10.9.9.9") // not on any listed interface
	_, _, err := netmode.DetectEgress(f.dial, f.interfaces, f.addrsOf, drivers(nil))
	require.ErrorIs(t, err, netmode.ErrNoEgress)
}

func TestEnvDetectPrefersEgress(t *testing.T) {
	f := newFakeNet()
	f.v4 = net.ParseIP("192.168.1.10")
	env := netmode.Env{
		Dial: f.dial, Interfaces: f.interfaces, Addrs: f.addrsOf,
		DriverOf: drivers(map[string]string{"enp3s0": "igb", "eth0": "veth"}),
		// The main table would say eth0; the kernel's egress choice wins.
		FS: fsWith(routeTableDefaultVia("eth0")),
	}
	m, ifn, err := env.Detect()
	require.NoError(t, err)
	require.Equal(t, netmode.Host, m)
	require.Equal(t, "enp3s0", ifn)
}

func TestEnvDetectFallsBackToRouteTable(t *testing.T) {
	f := newFakeNet() // both dials fail
	env := netmode.Env{
		Dial: f.dial, Interfaces: f.interfaces, Addrs: f.addrsOf,
		DriverOf: drivers(map[string]string{"eth0": "veth"}),
		FS:       fsWith(routeTableDefaultVia("eth0")),
	}
	m, ifn, err := env.Detect()
	require.NoError(t, err)
	require.Equal(t, netmode.Isolated, m)
	require.Equal(t, "eth0", ifn)
}

func TestEnvDetectFallbackUnknown(t *testing.T) {
	f := newFakeNet()
	env := netmode.Env{
		Dial: f.dial, Interfaces: f.interfaces, Addrs: f.addrsOf,
		DriverOf: drivers(nil),
		FS:       fstest.MapFS{},
	}
	m, ifn, err := env.Detect()
	require.Error(t, err)
	require.Equal(t, netmode.Unknown, m)
	require.Empty(t, ifn)
}
