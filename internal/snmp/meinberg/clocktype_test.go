package meinberg

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// enumValue returns the numeric value of label in the named enum object.
func enumValue(t *testing.T, object, label string) int64 {
	t.Helper()
	o, ok := ObjectByName(object)
	require.True(t, ok, object)
	for v, l := range o.Enum {
		if l == label {
			return v
		}
	}
	t.Fatalf("%s has no enum label %q", object, label)
	return 0
}

func TestEveryRefclockTypeMapped(t *testing.T) {
	o, ok := ObjectByName("mbgLtNgRefclockType")
	require.True(t, ok)
	labels := make(map[string]bool, len(o.Enum))
	for _, l := range o.Enum {
		labels[l] = true
		_, mapped := refclockFamilies[l]
		assert.True(t, mapped, "refclock type %q has no family entry", l)
	}
	for l := range refclockFamilies {
		assert.True(t, labels[l], "family table key %q is not an mbgLtNgRefclockType label", l)
	}
}

func TestEverySubstateDecided(t *testing.T) {
	o, ok := ObjectByName("mbgLtNgRefclockSubstate")
	require.True(t, ok)
	labels := make(map[string]bool, len(o.Enum))
	for _, l := range o.Enum {
		labels[l] = true
		_, decided := substateSources[l]
		assert.True(t, decided, "substate %q is not decided", l)
	}
	for l := range substateSources {
		assert.True(t, labels[l], "substate table key %q is not an mbgLtNgRefclockSubstate label", l)
	}
}

func TestClassifiedHasSource(t *testing.T) {
	check := func(kind, label string, c Classification) {
		if c.Family == FamilyUnclassified {
			assert.Empty(t, c.Source, "%s %q is unclassified but has a source", kind, label)
			return
		}
		assert.NotEmpty(t, c.Family, "%s %q has an empty family", kind, label)
		assert.True(t, strings.HasPrefix(c.Source, "https://www.meinberg.de/") ||
			strings.HasPrefix(c.Source, "https://www.meinberg.com/"),
			"%s %q (%s) has source %q", kind, label, c.Family, c.Source)
	}
	for l, c := range refclockFamilies {
		check("refclock type", l, c)
	}
	for l, d := range substateSources {
		if d.active {
			check("substate", l, d.Classification)
			if d.Family != FamilyUnclassified {
				assert.Equal(t, mibSource, d.Source, "substate %q", l)
			}
		} else {
			assert.Equal(t, substateDecision{}, d, "inactive substate %q carries a family", l)
		}
	}
}

func TestSubstateOverrides(t *testing.T) {
	gps180 := enumValue(t, "mbgLtNgRefclockType", "gps180")
	pzf := enumValue(t, "mbgLtNgRefclockSubstate", "mrsDcf77PzfSync")
	assert.Equal(t, FamilyPZF, ActiveFamily(gps180, pzf))

	c, ok := SubstateSource(pzf)
	assert.True(t, ok)
	assert.Equal(t, FamilyPZF, c.Family)

	notAvail := enumValue(t, "mbgLtNgRefclockSubstate", "notAvailable")
	_, ok = SubstateSource(notAvail)
	assert.False(t, ok)
	assert.Equal(t, RefclockFamily(gps180).Family, ActiveFamily(gps180, notAvail))

	_, ok = SubstateSource(99999)
	assert.False(t, ok)
}

func TestRefclockModel(t *testing.T) {
	v := enumValue(t, "mbgLtNgRefclockType", "gns181uc")
	assert.Equal(t, "gns181uc", RefclockModel(v))
	assert.Equal(t, "unknown (99999)", RefclockModel(99999))
	assert.Equal(t, FamilyUnclassified, RefclockFamily(99999).Family)
	assert.Empty(t, RefclockFamily(99999).Source)
}

func TestFamilyByModelName(t *testing.T) {
	for l, c := range refclockFamilies {
		assert.Equal(t, c, FamilyByModelName(strings.ToUpper(l)), l)
	}
	assert.Equal(t, Classification{Family: FamilyUnclassified}, FamilyByModelName("no-such-card"))
}
