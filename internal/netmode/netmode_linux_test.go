//go:build linux

package netmode

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEthtoolDriverNoPanic(t *testing.T) {
	for _, ifn := range []string{"eth0", "lo"} {
		drv, err := EthtoolDriver(ifn)
		t.Logf("%s: driver=%q err=%v", ifn, drv, err)
		if err != nil {
			require.Contains(t, err.Error(), "netmode:")
		}
	}
	_, err := EthtoolDriver("doesnotexist0")
	require.Error(t, err)
}

func TestSystemDetectLive(t *testing.T) {
	m, ifn, err := SystemEnv().Detect()
	t.Logf("system detect: mode=%s interface=%q err=%v", m, ifn, err)
	rm, rifn, rerr := Detect(SystemEnv().FS, EthtoolDriver)
	t.Logf("route table only: mode=%s interface=%q err=%v", rm, rifn, rerr)
	if _, _, eerr := DetectEgress(SystemEnv().Dial, SystemEnv().Interfaces, SystemEnv().Addrs, EthtoolDriver); eerr == nil {
		require.NotEmpty(t, ifn, "egress found, so an interface must be reported")
	}
}
