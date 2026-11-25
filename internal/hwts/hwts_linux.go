//go:build linux

package hwts

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The kernel struct and its Go mirror must have the size DecodeRaw reads.
var _ [RawSize]byte = [unsafe.Sizeof(unix.EthtoolTsInfo{})]byte{}

// query runs ETHTOOL_GET_TS_INFO on ifname (no privileges needed) and
// decodes the kernel's reply with DecodeRaw.
func query(ifname string) (TSInfo, error) {
	if len(ifname) >= unix.IFNAMSIZ {
		return TSInfo{}, fmt.Errorf("hwts: invalid interface name %q", ifname)
	}
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return TSInfo{}, fmt.Errorf("hwts: socket: %w", err)
	}
	defer unix.Close(fd)
	info, err := unix.IoctlGetEthtoolTsInfo(fd, ifname)
	if err != nil {
		return TSInfo{}, fmt.Errorf("hwts: ethtool ts info %s: %w", ifname, err)
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(info)), RawSize)
	return DecodeRaw(raw, binary.NativeEndian)
}
