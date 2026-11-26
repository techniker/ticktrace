// Package snmptest provides a fake snmp.Session backed by a recorded
// net-snmp walk file.
package snmptest

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"sixtopia.net/ticktrace/internal/snmp"
)

type walkSession struct {
	rows  []snmp.VarBind // sorted in numeric OID order
	index map[string]int
}

// FromWalkFile loads a file produced by `snmpwalk -On -Oe -Ot`. Blank lines
// and lines starting with '#' are ignored. Get of an OID
// not in the file yields VBNoSuch.
//
// Parsed value forms: STRING with optional quotes (a single level of either
// "..." is stripped; \" is a literal quote, so the sysDescr value keeps the
// quotes the device returns),
// bare unquoted strings, `= ""` (empty string), INTEGER, Gauge32, Counter32,
// Unsigned32, Counter64, OID, Timeticks, untyped numbers (raw timeticks) and
// Hex-STRING (the bytes, as a string varbind, like an octet string from a
// device). Other types become VBOther with the text kept in Str.
func FromWalkFile(path string) (snmp.Session, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	s := &walkSession{index: map[string]int{}}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimRight(sc.Text(), "\r")
		if t := strings.TrimSpace(line); t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		vb, err := parseLine(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		s.rows = append(s.rows, vb)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(s.rows, func(i, j int) bool { return cmpOID(s.rows[i].OID, s.rows[j].OID) < 0 })
	for i, r := range s.rows {
		s.index[r.OID] = i
	}
	return s, nil
}

func parseLine(line string) (snmp.VarBind, error) {
	oid, rest, ok := strings.Cut(line, " = ")
	if !ok {
		return snmp.VarBind{}, fmt.Errorf("missing ' = ' separator")
	}
	vb := snmp.VarBind{OID: strings.TrimPrefix(strings.TrimSpace(oid), ".")}
	rest = strings.TrimSpace(rest)
	if rest == `""` {
		vb.Type = snmp.VBString
		return vb, nil
	}
	typ, val, typed := strings.Cut(rest, ": ")
	if !typed || strings.ContainsAny(typ, " \"") {
		// No type prefix: raw timeticks.
		u, err := strconv.ParseUint(rest, 10, 32)
		if err != nil {
			return vb, fmt.Errorf("untyped value %q is not a number", rest)
		}
		vb.Type, vb.Uint = snmp.VBTimeticks, u
		return vb, nil
	}
	var err error
	switch typ {
	case "STRING":
		vb.Type, vb.Str = snmp.VBString, unquote(val)
	case "INTEGER":
		vb.Type = snmp.VBInteger
		vb.Int, err = strconv.ParseInt(val, 10, 64)
	case "Gauge32", "Counter32", "Unsigned32":
		vb.Type = snmp.VBUnsigned
		vb.Uint, err = strconv.ParseUint(val, 10, 64)
	case "Counter64":
		vb.Type = snmp.VBCounter64
		vb.Uint, err = strconv.ParseUint(val, 10, 64)
	case "Hex-STRING":
		var b []byte
		for _, h := range strings.Fields(val) {
			var x uint64
			if x, err = strconv.ParseUint(h, 16, 8); err != nil {
				break
			}
			b = append(b, byte(x))
		}
		vb.Type, vb.Str = snmp.VBString, string(b)
	case "OID":
		vb.Type, vb.Str = snmp.VBOID, strings.TrimPrefix(val, ".")
	case "Timeticks":
		vb.Type = snmp.VBTimeticks
		// "(317181139) 36 days, ..." with -Ot this is normally untyped; accept both.
		v := strings.TrimPrefix(val, "(")
		v, _, _ = strings.Cut(v, ")")
		vb.Uint, err = strconv.ParseUint(v, 10, 64)
	default:
		vb.Type, vb.Str = snmp.VBOther, val
	}
	if err != nil {
		return vb, fmt.Errorf("bad %s value %q", typ, val)
	}
	return vb, nil
}

// unquote strips net-snmp's own delimiting quotes (`"x"` -> `x`) and turns
// the escaped literal quote `\"` into `"`. A device value that itself
// contains quote characters is printed as `\"x\"`, and so decodes to `"x"`.
func unquote(v string) string {
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		v = v[1 : len(v)-1]
	}
	return strings.ReplaceAll(v, `\"`, `"`)
}

// cmpOID compares dotted OIDs arc by arc, numerically.
func cmpOID(a, b string) int {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, _ := strconv.ParseUint(as[i], 10, 64)
		y, _ := strconv.ParseUint(bs[i], 10, 64)
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return len(as) - len(bs)
}

func (s *walkSession) Get(ctx context.Context, oids []string) ([]snmp.VarBind, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]snmp.VarBind, 0, len(oids))
	for _, o := range oids {
		o = strings.TrimPrefix(o, ".")
		if i, ok := s.index[o]; ok {
			out = append(out, s.rows[i])
		} else {
			out = append(out, snmp.VarBind{OID: o, Type: snmp.VBNoSuch})
		}
	}
	return out, nil
}

func (s *walkSession) Walk(ctx context.Context, root string) ([]snmp.VarBind, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root = strings.TrimPrefix(root, ".")
	var out []snmp.VarBind
	for _, r := range s.rows {
		if r.OID == root || strings.HasPrefix(r.OID, root+".") {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *walkSession) Close() error { return nil }
