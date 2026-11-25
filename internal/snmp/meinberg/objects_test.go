package meinberg

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKnownObjects(t *testing.T) {
	assert.Equal(t, "1.3.6.1.4.1.5597.30.0.2.8.4", OIDMbgLtNgNtpCCTotalRequests)
	o, ok := ObjectByName("mbgLtNgNtpCCTotalRequests")
	require.True(t, ok)
	assert.Equal(t, KindCounter64, o.Kind)
	assert.Equal(t, "MBG-SNMP-LTNG-MIB", o.Module)
	assert.Nil(t, o.Enum)

	assert.Equal(t, "1.3.6.1.4.1.5597.30.0.1.2.1.2", OIDMbgLtNgRefclockType)
	o, ok = ObjectByName("mbgLtNgRefclockType")
	require.True(t, ok)
	assert.Equal(t, KindEnum, o.Kind)
	assert.Len(t, o.Enum, 150)

	o, ok = ObjectByName("mbgLtNgRefclockSubstate")
	require.True(t, ok)
	assert.Equal(t, KindEnum, o.Kind)
	assert.Len(t, o.Enum, 35)
	assert.Equal(t, OIDMbgLtNgRefclockSubstate, o.OID)

	assert.Equal(t, "1.3.6.1.4.1.5597.30.0.7.2", OIDMbgLtNgListOfPendingAlarms)
	o, _ = ObjectByName("mbgLtNgListOfPendingAlarms")
	assert.Equal(t, KindString, o.Kind)

	assert.Equal(t, "1.3.6.1.4.1.5597.7.2.3.1.1.6", OIDMbgOsReceiverGoodSv)
	o, _ = ObjectByName("mbgOsReceiverGoodSv")
	assert.Equal(t, KindInteger, o.Kind)
	assert.Equal(t, "MEINBERG-OS-MIB", o.Module)
	assert.NotEmpty(t, o.Description)
	assert.NotContains(t, o.Description, "\n")

	_, ok = ObjectByName("noSuchObject")
	assert.False(t, ok)
}

func TestLookupIndex(t *testing.T) {
	o, idx, ok := Lookup("1.3.6.1.4.1.5597.30.0.1.2.1.2.1")
	require.True(t, ok)
	assert.Equal(t, "mbgLtNgRefclockType", o.Name)
	assert.Equal(t, "1", idx)

	o, idx, ok = Lookup(".1.3.6.1.4.1.5597.30.0.2.8.4.0")
	require.True(t, ok)
	assert.Equal(t, "mbgLtNgNtpCCTotalRequests", o.Name)
	assert.Equal(t, "0", idx)

	_, _, ok = Lookup("1.3.6.1.2.1.1.1.0")
	assert.False(t, ok)
	// Must not match on a partial arc ("...2.1.2" vs "...2.1.20").
	_, _, ok = Lookup("1.3.6.1.4.1.5597.99.9")
	assert.False(t, ok)

	// "...2.1.20" must not match the object at "...2.1.2".
	// No shorter prefix of it is a registered object, so this is a miss.
	_, _, ok = Lookup(OIDMbgLtNgRefclockType + "0")
	assert.False(t, ok)
	o, idx, ok = Lookup(OIDMbgLtNgRefclockType + ".0")
	require.True(t, ok)
	assert.Equal(t, "mbgLtNgRefclockType", o.Name)
	assert.Equal(t, "0", idx)
}

func TestLabelUnknown(t *testing.T) {
	o, _ := ObjectByName("mbgLtNgRefclockType")
	require.NotNil(t, o)
	assert.Equal(t, "unknown (9999)", o.Label(9999))
	for v, name := range o.Enum {
		assert.Equal(t, name, o.Label(v))
		break
	}
	c, _ := ObjectByName("mbgLtNgNtpCCTotalRequests")
	assert.Equal(t, "unknown (5)", c.Label(5))
}

func TestFixtureOIDsResolve(t *testing.T) {
	f, err := os.Open("testdata/lantime-m400-fw7.10.walk")
	require.NoError(t, err)
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		oid, _, ok := strings.Cut(sc.Text(), " = ")
		if !ok || !strings.HasPrefix(oid, ".1.3.6.1.4.1.5597.30.0.") {
			continue
		}
		n++
		o, _, found := Lookup(oid)
		if assert.True(t, found, oid) {
			assert.Equal(t, "MBG-SNMP-LTNG-MIB", o.Module, oid)
		}
	}
	require.NoError(t, sc.Err())
	assert.Greater(t, n, 100)
}

func TestGeneratedIsFresh(t *testing.T) {
	out := filepath.Join(t.TempDir(), "objects_gen.go")
	cmd := exec.Command("go", "run", "./gen", "-out", out)
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=auto")
	b, err := cmd.CombinedOutput()
	require.NoError(t, err, string(b))
	want, err := os.ReadFile(out)
	require.NoError(t, err)
	got, err := os.ReadFile("objects_gen.go")
	require.NoError(t, err)
	assert.True(t, string(want) == string(got), "objects_gen.go is stale; run go generate ./internal/snmp/meinberg/")
}

// The shipped binary may link the meinberg package but must never link the
// MIB parser, which is generator-only.
func TestBinaryDoesNotDependOnGosmi(t *testing.T) {
	cmd := exec.Command("go", "list", "-deps", "sixtopia.net/ticktrace/cmd/ticktrace")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=auto")
	b, err := cmd.CombinedOutput()
	require.NoError(t, err, string(b))
	assert.NotContains(t, string(b), "gosmi")
}
