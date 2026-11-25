package meinberg

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseDecimalNs(t *testing.T) {
	ok := []struct {
		in   string
		unit int64
		want int64
	}{
		{"-0.001079", 1_000_000, -1079},
		{"0", 1_000_000, 0},
		{"12.5", 1_000_000, 12_500_000},
		{"+3", 1, 3},
		{"1.0000000", 1_000_000, 1_000_000},
		{"0.000001", 1_000_000, 1},
		{"-9223372036854775808", 1, -9223372036854775808},
	}
	for _, c := range ok {
		got, err := ParseDecimalNs(c.in, c.unit)
		require.NoError(t, err, c.in)
		require.Equal(t, c.want, got, c.in)
	}
	bad := []struct {
		in   string
		unit int64
	}{
		{"1e-3", 1_000_000}, {"", 1_000_000}, {"1.0000001", 1_000_000}, {".5", 1},
		{"5.", 1}, {"-", 1}, {" 1", 1}, {"1 ", 1}, {"n/a", 1}, {"0x10", 1},
		{"9223372036854775808", 1}, {"9223372036854776", 1_000_000}, {"1", 0},
	}
	for _, c := range bad {
		_, err := ParseDecimalNs(c.in, c.unit)
		require.Error(t, err, c.in)
	}
}
