package meinberg

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"sixtopia.net/ticktrace/internal/snmp"
)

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
//   - An octet string of a BITS object (KindOther), or one that is not
//     printable text (invalid UTF-8 or a control character such as NUL), is
//     shown as hex bytes, "1C 20 00 00", like net-snmp's Hex-STRING. Raw
//     keeps the bytes. Text with a NUL byte cannot be stored (PostgreSQL
//     rejects it), and a MEINBERG-OS device returns its BITS objects
//     (mbgOsSysrefGlbStateMasterRefBits, mbgOsSysrefSrcStateBits) as such
//     binary octet strings.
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
	case snmp.VBString:
		s := vb.Str
		if (ok && obj.Kind == KindOther) || !isText(s) {
			s = hexOctets(s)
		}
		v.Str = &s
	case snmp.VBOID:
		s := vb.Str
		v.Str = &s
	}
	if ok && obj.Kind == KindEnum && vb.Type == snmp.VBInteger {
		v.Label = obj.Label(vb.Int)
	}
	return v
}

// isText reports whether s is valid UTF-8 without control characters other
// than tab, line feed and carriage return.
func isText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if (r < 0x20 && r != '\t' && r != '\n' && r != '\r') || r == 0x7f {
			return false
		}
	}
	return true
}

// hexOctets formats the bytes of s as upper-case hex pairs separated by
// spaces.
func hexOctets(s string) string {
	parts := make([]string, len(s))
	for i := 0; i < len(s); i++ {
		parts[i] = fmt.Sprintf("%02X", s[i])
	}
	return strings.Join(parts, " ")
}
