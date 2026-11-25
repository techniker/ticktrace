package meinberg

import (
	"testing"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/snmp"
)

func TestDecodeUnknownEnumAndOID(t *testing.T) {
	v := Decode(snmp.VarBind{OID: OIDMbgLtNgRefclockType + ".1", Type: snmp.VBInteger, Int: 9999})
	require.Equal(t, "mbgLtNgRefclockType", v.Name)
	require.Equal(t, "1", v.Index)
	require.Equal(t, KindEnum, v.Kind)
	require.NotNil(t, v.Int)
	require.EqualValues(t, 9999, *v.Int)
	require.Equal(t, "unknown (9999)", v.Label)

	known := Decode(snmp.VarBind{OID: OIDMbgLtNgRefclockType + ".1", Type: snmp.VBInteger, Int: 30})
	require.NotEmpty(t, known.Label)
	require.NotContains(t, known.Label, "unknown")

	raw := snmp.VarBind{OID: "1.3.6.1.4.1.5597.30.0.99.1.0", Type: snmp.VBString, Str: "mystery"}
	u := Decode(raw)
	require.Equal(t, "", u.Name)
	require.Equal(t, KindOther, u.Kind)
	require.Equal(t, raw, u.Raw)
	require.NotNil(t, u.Str)
	require.Equal(t, "mystery", *u.Str)
}

func TestDecodeNoSuchIsNil(t *testing.T) {
	v := Decode(snmp.VarBind{OID: OIDMbgLtNgRefclockType + ".1", Type: snmp.VBNoSuch})
	require.Equal(t, "mbgLtNgRefclockType", v.Name)
	require.Equal(t, "1", v.Index)
	require.Nil(t, v.Int)
	require.Nil(t, v.Uint)
	require.Nil(t, v.Str)
	require.Empty(t, v.Label)
}

func TestDecodeKinds(t *testing.T) {
	v := Decode(snmp.VarBind{OID: OIDMbgLtNgRefclockIndex + ".1", Type: snmp.VBUnsigned, Uint: 1})
	require.Equal(t, KindUnsigned, v.Kind)
	require.NotNil(t, v.Uint)
	require.EqualValues(t, 1, *v.Uint)
	require.Nil(t, v.Int)
}

func TestDecodeKindMismatch(t *testing.T) {
	raw := snmp.VarBind{OID: OIDMbgLtNgRefclockType + ".1", Type: snmp.VBString, Str: "oops"}
	v := Decode(raw)
	require.Equal(t, raw, v.Raw)
	require.Equal(t, "", v.Label)
	require.NotNil(t, v.Str)
	require.Nil(t, v.Int)
}

func TestDecodeCounter64Exact(t *testing.T) {
	vb := snmp.VarBind{OID: "1.3.6.1.4.1.5597.30.0.99.1.0", Type: snmp.VBCounter64, Uint: 1<<64 - 1}
	v := Decode(vb)
	require.NotNil(t, v.Uint)
	require.Equal(t, uint64(1<<64-1), *v.Uint)
}
