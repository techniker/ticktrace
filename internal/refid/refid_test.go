package refid

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRefidMeaning(t *testing.T) {
	m, ok := Meaning(1, "GPS")
	assert.True(t, ok)
	assert.NotEmpty(t, m)

	m, ok = Meaning(1, "DCFa")
	assert.True(t, ok)
	assert.NotEmpty(t, m)

	m, ok = Meaning(2, "GPS")
	assert.False(t, ok)
	assert.Empty(t, m)

	m, ok = Meaning(1, "XYZ1")
	assert.False(t, ok)
	assert.Empty(t, m)

	m, ok = Meaning(1, "GPS\x00")
	assert.True(t, ok, "NUL padding of a three-octet code")
	assert.Equal(t, "Global Position System", m)

	// Meinberg local-clock refids; LCL also arrives NUL-padded on the wire.
	for _, id := range []string{"LCL", "LCL\x00", "LOCL"} {
		m, ok = Meaning(1, id)
		assert.True(t, ok, id)
		assert.Equal(t, "Undisciplined local clock", m, id)
	}
	_, ok = Meaning(2, "LOCL")
	assert.False(t, ok)

	// Reference identifiers are case-sensitive ASCII strings.
	_, ok = Meaning(1, "gps")
	assert.False(t, ok)
}
