//go:build linux

package netmode

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// EthtoolDriver returns the kernel driver name of ifname via
// SIOCETHTOOL / ETHTOOL_GDRVINFO.
func EthtoolDriver(ifname string) (string, error) {
	if len(ifname) == 0 || len(ifname) >= unix.IFNAMSIZ {
		return "", fmt.Errorf("netmode: invalid interface name %q", ifname)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, 0)
	if err != nil {
		return "", fmt.Errorf("netmode: socket: %w", err)
	}
	defer unix.Close(fd)

	info, err := unix.IoctlGetEthtoolDrvinfo(fd, ifname)
	if err != nil {
		return "", fmt.Errorf("netmode: ethtool drvinfo %s: %w", ifname, err)
	}
	return unix.ByteSliceToString(info.Driver[:]), nil
}
