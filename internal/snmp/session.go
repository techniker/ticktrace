// Package snmp defines the SNMP session abstraction used by TickTrace. The
// production backend is gosnmp (see gosnmp.go); tests use the walk-file fake
// in the snmptest package.
package snmp

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

// Credentials selects the SNMP version and its secrets. Secrets are never
// included in error messages or logs.
type Credentials struct {
	Version   string // "2c" | "3"
	Community string
	// v3 (authPriv only). AuthProto: SHA224|SHA256|SHA384|SHA512;
	// PrivProto: AES|AES192|AES256.
	User, AuthProto, AuthPass, PrivProto, PrivPass string
}

// Validate rejects anything but v2c or v3 authPriv with SHA-2 and AES.
// MD5, SHA-1 and DES are rejected.
func (c Credentials) Validate() error {
	switch c.Version {
	case "2c":
		if c.Community == "" {
			return errors.New("snmp: v2c requires a community")
		}
		return nil
	case "3":
		if c.User == "" {
			return errors.New("snmp: v3 requires a user name")
		}
		switch c.AuthProto {
		case "SHA224", "SHA256", "SHA384", "SHA512":
		default:
			return errors.New("snmp: v3 auth protocol must be one of SHA224, SHA256, SHA384, SHA512")
		}
		switch c.PrivProto {
		case "AES", "AES192", "AES256":
		default:
			return errors.New("snmp: v3 privacy protocol must be one of AES, AES192, AES256")
		}
		if c.AuthPass == "" {
			return errors.New("snmp: v3 requires an authentication passphrase")
		}
		if c.PrivPass == "" {
			return errors.New("snmp: v3 requires a privacy passphrase")
		}
		return nil
	default:
		return errors.New("snmp: version must be \"2c\" or \"3\"")
	}
}

// Target is an SNMP agent. Zero Timeout selects 2 s; Retries 0 means the
// default of 1 (zero retries cannot be requested).
type Target struct {
	Addr    netip.AddrPort
	Creds   Credentials
	Timeout time.Duration
	Retries int
}

// VBType is the wire-level class of a varbind value.
type VBType uint8

const (
	VBInteger VBType = iota + 1
	VBUnsigned
	VBCounter64
	VBString
	VBOID
	VBTimeticks
	VBNoSuch
	VBOther
)

// VarBind is one decoded response binding. OID has no leading dot. For
// VBOID the dotted OID value is in Str. Counter64 is always Uint.
type VarBind struct {
	OID  string
	Type VBType
	Int  int64
	Uint uint64
	Str  string
}

// Session is an SNMP conversation with one agent.
//
// The context is checked between requests only; cancelling during an
// in-flight request waits up to Timeout x (Retries+1).
type Session interface {
	// Get chunks the request into at most 60 OIDs per PDU and preserves order.
	Get(ctx context.Context, oids []string) ([]VarBind, error)
	// Walk uses GETBULK (max-repetitions 25) and stays inside the root subtree.
	Walk(ctx context.Context, root string) ([]VarBind, error)
	Close() error
}

func chunk(oids []string, n int) [][]string {
	var out [][]string
	for len(oids) > n {
		out = append(out, oids[:n])
		oids = oids[n:]
	}
	if len(oids) > 0 {
		out = append(out, oids)
	}
	return out
}
