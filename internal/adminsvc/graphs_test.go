package adminsvc

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// Every graph sentinel of the store has its HTTP class: 404, 409 or a 400
// that names the field.
func TestGraphErrMapping(t *testing.T) {
	require.NoError(t, graphErr(nil))
	assert.ErrorIs(t, graphErr(store.ErrGraphNotFound), ErrNotFound)
	assert.ErrorIs(t, graphErr(store.ErrSlugExists), ErrConflict)
	for field, errs := range map[string][]error{
		"slug":          {store.ErrInvalidSlug},
		"type":          {store.ErrInvalidType},
		"default_range": {store.ErrInvalidRange},
		"title":         {store.ErrInvalidTitle},
		"server_ids": {store.ErrUnknownServer, store.ErrNoSNMPServer, store.ErrNeedNonRefComp,
			fmt.Errorf("%w: stability needs exactly one", store.ErrServerCount)},
	} {
		for _, e := range errs {
			var ve *adminval.Error
			require.ErrorAs(t, graphErr(e), &ve, e.Error())
			assert.Equal(t, field, ve.Field, e.Error())
			assert.NotContains(t, ve.Msg, "store:", e.Error())
		}
	}
	other := errors.New("connection lost")
	assert.Same(t, other, graphErr(other), "anything else stays internal")
}

func TestGraphTitle(t *testing.T) {
	got, err := graphTitle("  Lab offset ")
	require.NoError(t, err)
	assert.Equal(t, "Lab offset", got)
	// Ordinary non-ASCII text stays allowed.
	for _, ok := range []string{"Zeitabweichung Köln", "Décalage (µs)", "偏移", "שעון"} {
		got, err := graphTitle(ok)
		require.NoError(t, err, ok)
		assert.Equal(t, ok, got)
	}
	// Unicode format characters reorder or hide text without showing: the
	// bidi overrides and isolates, marks, zero-width characters, the BOM.
	for _, bad := range []string{"a\nb", "a\x00b", "tab\there", string(make([]rune, store.MaxGraphTitle+1)),
		"evil\u202Egnp.exe", "a\u202Ab", "a\u2066b\u2069", "a\u200Fb", "a\u200Bb", "\uFEFFa", "a\u00ADb", "a\u2028b"} {
		_, err := graphTitle(bad)
		assert.Error(t, err, "%q", bad)
	}
}
