//go:build !linux

package hwts

import "errors"

func query(string) (TSInfo, error) {
	return TSInfo{}, errors.New("hardware timestamping detection needs Linux")
}
