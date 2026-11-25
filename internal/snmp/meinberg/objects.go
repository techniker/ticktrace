// Package meinberg holds the Meinberg SNMP object tables.
//
// objects_gen.go is generated from the official MIBs; regenerate it with
// go generate ./internal/snmp/meinberg/.
package meinberg

import (
	"fmt"
	"strings"
)

// Kind is the value class of an SNMP object.
type Kind uint8

const (
	KindInteger Kind = iota + 1
	KindUnsigned
	KindCounter64
	KindString
	KindEnum
	KindOID
	KindTimeticks
	KindOther
)

// Object describes one scalar or table column from a Meinberg MIB.
type Object struct {
	Name        string           // e.g. "mbgLtNgNtpCCTotalRequests"
	Module      string           // e.g. "MBG-SNMP-LTNG-MIB"
	OID         string           // dotted, no leading dot
	Kind        Kind             //
	Enum        map[int64]string // nil unless KindEnum
	Description string           // DESCRIPTION clause, whitespace-normalised
}

var (
	byOID  = make(map[string]*Object, len(generatedObjects))
	byName = make(map[string]*Object, len(generatedObjects))
)

func init() {
	for i := range generatedObjects {
		o := &generatedObjects[i]
		byOID[o.OID] = o
		byName[o.Name] = o
	}
}

// Lookup resolves an OID (with or without a leading dot) to the object with
// the longest matching arc prefix. index is the remaining arcs without a
// leading dot ("" if oid names the object itself).
func Lookup(oid string) (obj *Object, index string, ok bool) {
	oid = strings.TrimPrefix(oid, ".")
	for p := oid; p != ""; {
		if o, found := byOID[p]; found {
			return o, strings.TrimPrefix(oid[len(p):], "."), true
		}
		i := strings.LastIndexByte(p, '.')
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return nil, "", false
}

// Label returns the enum label for v, or "unknown (N)".
func (o *Object) Label(v int64) string {
	if name, ok := o.Enum[v]; ok {
		return name
	}
	return fmt.Sprintf("unknown (%d)", v)
}

// ObjectByName returns the object with the given MIB name.
func ObjectByName(name string) (*Object, bool) {
	o, ok := byName[name]
	return o, ok
}
