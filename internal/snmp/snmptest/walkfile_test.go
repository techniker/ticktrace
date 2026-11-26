package snmptest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/snmp"
)

func TestWalkFileParse(t *testing.T) {
	p := filepath.Join(t.TempDir(), "w.walk")
	data := `.1.3.6.1.2.1.1.1.0 = STRING: \"Meinberg LANTIME M400 V7.10.016\"
.1.3.6.1.2.1.1.2.0 = OID: .1.3.6.1.4.1.5597.30
.1.3.6.1.2.1.1.3.0 = 317181139
.1.3.6.1.2.1.1.4.0 = STRING: admin@example.org
.1.3.6.1.2.1.1.5.0 = STRING: "x"
.1.3.6.1.2.1.1.6.0 = STRING: Example Location
.1.3.6.1.2.1.1.7.0 = INTEGER: 2
.1.3.6.1.2.1.1.8.0 = ""
.1.3.6.1.2.1.1.9.0 = Gauge32: 58
.1.3.6.1.2.1.1.10.0 = Counter64: 248735
.1.3.6.1.2.1.1.11.0 = Counter64: 18446744073709551615
.1.3.6.1.2.1.1.12.0 = Hex-STRING: 1C 20 00 00 
`
	require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
	s, err := FromWalkFile(p)
	require.NoError(t, err)
	get := func(oid string) snmp.VarBind {
		vbs, err := s.Get(context.Background(), []string{oid})
		require.NoError(t, err)
		require.Len(t, vbs, 1)
		return vbs[0]
	}
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.1.0", Type: snmp.VBString, Str: `"Meinberg LANTIME M400 V7.10.016"`}, get("1.3.6.1.2.1.1.1.0"))
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.2.0", Type: snmp.VBOID, Str: "1.3.6.1.4.1.5597.30"}, get("1.3.6.1.2.1.1.2.0"))
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.3.0", Type: snmp.VBTimeticks, Uint: 317181139}, get("1.3.6.1.2.1.1.3.0"))
	require.Equal(t, "admin@example.org", get("1.3.6.1.2.1.1.4.0").Str)
	require.Equal(t, "x", get("1.3.6.1.2.1.1.5.0").Str)
	require.Equal(t, "Example Location", get("1.3.6.1.2.1.1.6.0").Str)
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.7.0", Type: snmp.VBInteger, Int: 2}, get("1.3.6.1.2.1.1.7.0"))
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.8.0", Type: snmp.VBString, Str: ""}, get("1.3.6.1.2.1.1.8.0"))
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.9.0", Type: snmp.VBUnsigned, Uint: 58}, get("1.3.6.1.2.1.1.9.0"))
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.10.0", Type: snmp.VBCounter64, Uint: 248735}, get("1.3.6.1.2.1.1.10.0"))
	require.Equal(t, uint64(18446744073709551615), get("1.3.6.1.2.1.1.11.0").Uint)
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.2.1.1.12.0", Type: snmp.VBString, Str: "\x1c\x20\x00\x00"}, get("1.3.6.1.2.1.1.12.0"))
}

func TestWalkFileWalkAndGet(t *testing.T) {
	s, err := FromWalkFile("../meinberg/testdata/lantime-m400-fw7.10.walk")
	require.NoError(t, err)
	ctx := context.Background()
	rows, err := s.Walk(ctx, "1.3.6.1.4.1.5597.30.0.1.2")
	require.NoError(t, err)
	require.Len(t, rows, 11)
	require.Equal(t, "1.3.6.1.4.1.5597.30.0.1.2.1.1.1", rows[0].OID)
	require.Equal(t, snmp.VBUnsigned, rows[0].Type)
	require.EqualValues(t, 1, rows[0].Uint)
	require.Equal(t, "1.3.6.1.4.1.5597.30.0.1.2.1.2.1", rows[1].OID)
	require.EqualValues(t, 30, rows[1].Int)
	for i := 1; i < len(rows); i++ {
		require.NotEqual(t, rows[i-1].OID, rows[i].OID)
	}
	// sibling prefix must not leak: ".1.2" must not match ".1.20"
	none, err := s.Walk(ctx, "1.3.6.1.4.1.5597.30.0.1.2.1.1.10")
	require.NoError(t, err)
	require.Empty(t, none)

	vbs, err := s.Get(ctx, []string{"1.3.6.1.4.1.5597.30.0.1.2.1.2.1", "1.3.6.1.4.1.5597.30.0.99.1.0", ".1.3.6.1.2.1.1.5.0"})
	require.NoError(t, err)
	require.Len(t, vbs, 3)
	require.Equal(t, snmp.VBInteger, vbs[0].Type)
	require.Equal(t, snmp.VarBind{OID: "1.3.6.1.4.1.5597.30.0.99.1.0", Type: snmp.VBNoSuch}, vbs[1])
	require.Equal(t, snmp.VBString, vbs[2].Type)
	require.NoError(t, s.Close())
}

func TestWalkFileSkipsCommentLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.walk")
	data := "# synthetic header\n\n  # indented comment\n.1.3.6.1.2.1.1.9.0 = Gauge32: 58\n"
	require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
	s, err := FromWalkFile(p)
	require.NoError(t, err)
	vbs, err := s.Walk(context.Background(), "1.3.6.1.2.1.1")
	require.NoError(t, err)
	require.Len(t, vbs, 1)
	require.EqualValues(t, 58, vbs[0].Uint)
}

func TestWalkFileQuoteHandling(t *testing.T) {
	p := filepath.Join(t.TempDir(), "q.walk")
	data := ".1.3.6.1.2.1.1.1.0 = STRING: \\\"x y\\\"\n.1.3.6.1.2.1.1.5.0 = STRING: \"plain\"\n.1.3.6.1.2.1.1.6.0 = STRING: bare\n"
	require.NoError(t, os.WriteFile(p, []byte(data), 0o600))
	s, err := FromWalkFile(p)
	require.NoError(t, err)
	vbs, err := s.Get(context.Background(), []string{"1.3.6.1.2.1.1.1.0", "1.3.6.1.2.1.1.5.0", "1.3.6.1.2.1.1.6.0"})
	require.NoError(t, err)
	require.Equal(t, `"x y"`, vbs[0].Str)
	require.Equal(t, "plain", vbs[1].Str)
	require.Equal(t, "bare", vbs[2].Str)
}
