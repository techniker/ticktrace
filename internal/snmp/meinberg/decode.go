package meinberg

import "sixtopia.net/ticktrace/internal/snmp"

// Value is a varbind resolved against the generated Meinberg object tables.
type Value struct {
	Name, Index string
	Kind        Kind
	Int         *int64
	Uint        *uint64
	Str         *string
	Label       string // enum label or "unknown (N)"; empty for non-enums
	Raw         snmp.VarBind
}

// Decode resolves vb. Rules:
//   - Unknown OID: Name "" and Kind KindOther; the value is placed in the
//     pointer matching the raw type.
//   - VBNoSuch: all value pointers nil (Name/Index set if the OID resolves).
//   - Kind/type mismatch (e.g. a string returned for an integer object): no
//     panic; Raw is kept, pointers follow the raw type, Label stays empty.
//   - Counter64 is always uint64.
func Decode(vb snmp.VarBind) Value {
	v := Value{Raw: vb, Kind: KindOther}
	obj, index, ok := Lookup(vb.OID)
	if ok {
		v.Name, v.Index, v.Kind = obj.Name, index, obj.Kind
	}
	if vb.Type == snmp.VBNoSuch {
		return v
	}
	switch vb.Type {
	case snmp.VBInteger:
		i := vb.Int
		v.Int = &i
	case snmp.VBUnsigned, snmp.VBCounter64, snmp.VBTimeticks:
		u := vb.Uint
		v.Uint = &u
	case snmp.VBString, snmp.VBOID:
		s := vb.Str
		v.Str = &s
	}
	if ok && obj.Kind == KindEnum && vb.Type == snmp.VBInteger {
		v.Label = obj.Label(vb.Int)
	}
	return v
}
