//go:build !linux

package netmode

import "errors"

// EthtoolDriver is only available on Linux.
func EthtoolDriver(string) (string, error) {
	return "", errors.New("netmode: ethtool driver query unsupported on this platform")
}
