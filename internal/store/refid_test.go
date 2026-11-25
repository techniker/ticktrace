package store

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRenderRefID(t *testing.T) {
	cases := []struct {
		name    string
		stratum uint8
		id      [4]byte
		want    string
	}{
		{"stratum0 kiss", 0, [4]byte{'R', 'A', 'T', 'E'}, "RATE"},
		{"stratum1 ascii", 1, [4]byte{'G', 'P', 'S', 0}, "GPS"},
		{"stratum1 full", 1, [4]byte{'P', 'P', 'S', '1'}, "PPS1"},
		{"stratum1 all nul", 1, [4]byte{}, ""},
		{"stratum1 nonprintable", 1, [4]byte{'G', 0x01, 'S', 0}, "0x47015300"},
		{"stratum1 high byte", 1, [4]byte{0xC0, 0, 2, 1}, "0xc0000201"},
		{"stratum1 nul inside", 1, [4]byte{'G', 0, 'S', 'X'}, "0x47005358"},
		{"stratum2 ipv4", 2, [4]byte{192, 168, 1, 7}, "192.168.1.7"},
		{"stratum15 ipv4", 15, [4]byte{10, 0, 0, 1}, "10.0.0.1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, renderRefID(c.stratum, c.id))
		})
	}
}
