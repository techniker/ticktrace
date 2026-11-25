//go:build !linux

package hostclock

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReadUnsupported(t *testing.T) {
	_, err := Read()
	require.ErrorIs(t, err, ErrUnsupported)
}
