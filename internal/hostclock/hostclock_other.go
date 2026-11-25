//go:build !linux

package hostclock

// Read is not supported off Linux.
func Read() (Reading, error) { return Reading{}, ErrUnsupported }
