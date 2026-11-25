//go:build linux

package hwts

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The loopback interface has no PTP hardware clock: the live ioctl path
// must decode the kernel's reply to "not supported".
func TestDetectLoopback(t *testing.T) {
	c := Detect("lo")
	assert.Equal(t, NotSupported, c.Status, c.Detail)
	assert.Equal(t, NotUsedNote, c.Note)
}

func TestDetectMissingInterface(t *testing.T) {
	c := Detect("nonexistent0")
	assert.Equal(t, Unknown, c.Status)
	assert.Contains(t, c.Detail, "nonexistent0")
}
