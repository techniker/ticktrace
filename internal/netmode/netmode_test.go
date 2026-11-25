package netmode_test

import (
	"errors"
	"fmt"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/netmode"
)

const routeHeader = "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\n"

func routeTableDefaultVia(ifname string) string {
	return routeHeader +
		fmt.Sprintf("%s\t00000000\t0100A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n", ifname) +
		fmt.Sprintf("%s\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n", ifname)
}

func fsWith(route string) fstest.MapFS {
	return fstest.MapFS{"proc/net/route": {Data: []byte(route)}}
}

func detectWith(t *testing.T, driver string) (netmode.Mode, string) {
	t.Helper()
	m, ifn, err := netmode.Detect(fsWith(routeTableDefaultVia("eth0")), func(string) (string, error) { return driver, nil })
	require.NoError(t, err)
	return m, ifn
}

func TestDetectVethIsIsolated(t *testing.T) {
	m, ifn := detectWith(t, "veth")
	require.Equal(t, netmode.Isolated, m)
	require.Equal(t, "eth0", ifn)
}

func TestDetectPhysicalIsHost(t *testing.T) {
	m, ifn := detectWith(t, "igb")
	require.Equal(t, netmode.Host, m)
	require.Equal(t, "eth0", ifn)
}

func TestDetectMacvlanIpvlanIsolated(t *testing.T) {
	for _, d := range []string{"macvlan", "ipvlan"} {
		m, _ := detectWith(t, d)
		require.Equal(t, netmode.Isolated, m, d)
	}
}

func TestDetectEmptyDriverIsUnknown(t *testing.T) {
	m, _ := detectWith(t, "")
	require.Equal(t, netmode.Unknown, m)
}

func TestDetectNoDefaultRoute(t *testing.T) {
	route := routeHeader + "eth0\t0000A8C0\t00000000\t0001\t0\t0\t100\t00FFFFFF\t0\t0\t0\n"
	called := false
	m, ifn, err := netmode.Detect(fsWith(route), func(string) (string, error) { called = true; return "x", nil })
	require.NoError(t, err)
	require.Equal(t, netmode.Unknown, m)
	require.Empty(t, ifn)
	require.False(t, called)
}

func TestDetectLowestMetricAndUpFlag(t *testing.T) {
	route := routeHeader +
		"wlan0\t00000000\t0100A8C0\t0003\t0\t0\t600\t00000000\t0\t0\t0\n" +
		"down0\t00000000\t0100A8C0\t0002\t0\t0\t1\t00000000\t0\t0\t0\n" +
		"eth1\t00000000\t0100A8C0\t0003\t0\t0\t100\t00000000\t0\t0\t0\n"
	_, ifn, err := netmode.Detect(fsWith(route), func(string) (string, error) { return "igb", nil })
	require.NoError(t, err)
	require.Equal(t, "eth1", ifn)
}

func TestDetectDriverError(t *testing.T) {
	boom := errors.New("boom")
	m, ifn, err := netmode.Detect(fsWith(routeTableDefaultVia("eth0")), func(string) (string, error) { return "", boom })
	require.ErrorIs(t, err, boom)
	require.Equal(t, netmode.Unknown, m)
	require.Equal(t, "eth0", ifn)
}

func TestDetectMissingRouteFile(t *testing.T) {
	m, _, err := netmode.Detect(fstest.MapFS{}, func(string) (string, error) { return "igb", nil })
	require.Error(t, err)
	require.Equal(t, netmode.Unknown, m)
}
