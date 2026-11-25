package snmp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/gosnmp/gosnmp"
)

const (
	maxOIDsPerGet  = 60
	maxRepetitions = 25
	defaultTimeout = 2 * time.Second
	defaultRetries = 1
)

// client is the subset of gosnmp.GoSNMP the session uses; it is a seam for tests.
type client interface {
	Get(oids []string) (*gosnmp.SnmpPacket, error)
	BulkWalkAll(rootOid string) ([]gosnmp.SnmpPDU, error)
}

type gosnmpSession struct {
	g     *gosnmp.GoSNMP
	c     client
	creds Credentials
}

// Dial opens a UDP gosnmp session to t.Addr. It does not contact the device
// until the first request.
func Dial(t Target) (Session, error) {
	g, err := newGoSNMP(t)
	if err != nil {
		return nil, err
	}
	if err := g.Connect(); err != nil {
		return nil, fmt.Errorf("snmp: connect %s: %w", t.Addr, scrub(err, t.Creds))
	}
	return &gosnmpSession{g: g, c: g, creds: t.Creds}, nil
}

// newGoSNMP maps Target onto a configured (unconnected) gosnmp client.
func newGoSNMP(t Target) (*gosnmp.GoSNMP, error) {
	if err := t.Creds.Validate(); err != nil {
		return nil, err
	}
	timeout, retries := t.Timeout, t.Retries
	if timeout == 0 {
		timeout = defaultTimeout
	}
	if retries == 0 {
		retries = defaultRetries
	}
	g := &gosnmp.GoSNMP{
		Target:         t.Addr.Addr().String(),
		Port:           t.Addr.Port(),
		Transport:      "udp",
		Timeout:        timeout,
		Retries:        retries,
		MaxRepetitions: maxRepetitions,
	}
	if t.Creds.Version == "2c" {
		g.Version = gosnmp.Version2c
		g.Community = t.Creds.Community
		return g, nil
	}
	auth := map[string]gosnmp.SnmpV3AuthProtocol{
		"SHA224": gosnmp.SHA224, "SHA256": gosnmp.SHA256,
		"SHA384": gosnmp.SHA384, "SHA512": gosnmp.SHA512,
	}[t.Creds.AuthProto]
	priv := map[string]gosnmp.SnmpV3PrivProtocol{
		"AES": gosnmp.AES, "AES192": gosnmp.AES192, "AES256": gosnmp.AES256,
	}[t.Creds.PrivProto]
	g.Version = gosnmp.Version3
	g.SecurityModel = gosnmp.UserSecurityModel
	g.MsgFlags = gosnmp.AuthPriv
	g.SecurityParameters = &gosnmp.UsmSecurityParameters{
		UserName:                 t.Creds.User,
		AuthenticationProtocol:   auth,
		AuthenticationPassphrase: t.Creds.AuthPass,
		PrivacyProtocol:          priv,
		PrivacyPassphrase:        t.Creds.PrivPass,
	}
	return g, nil
}

// scrub removes secrets from an error message in case a library echoes them.
func scrub(err error, c Credentials) error {
	return errors.New(ScrubSecrets(err.Error(), c))
}

// ScrubSecrets replaces the community and the auth and priv passphrases of c
// in text with "***".
func ScrubSecrets(text string, c Credentials) string {
	for _, s := range []string{c.Community, c.AuthPass, c.PrivPass} {
		if s != "" {
			text = strings.ReplaceAll(text, s, "***")
		}
	}
	return text
}

// Get checks ctx between chunk requests only: a cancel during an in-flight
// request waits up to Timeout x (Retries+1) before returning.
func (s *gosnmpSession) Get(ctx context.Context, oids []string) ([]VarBind, error) {
	out := make([]VarBind, 0, len(oids))
	for _, c := range chunk(oids, maxOIDsPerGet) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		pkt, err := s.c.Get(c)
		if err != nil {
			return nil, fmt.Errorf("snmp: get: %w", scrub(err, s.creds))
		}
		if pkt.Error != gosnmp.NoError {
			return nil, fmt.Errorf("snmp: get: agent error %s", pkt.Error)
		}
		if len(pkt.Variables) != len(c) {
			return nil, fmt.Errorf("snmp: get: expected %d varbinds, got %d", len(c), len(pkt.Variables))
		}
		for _, v := range pkt.Variables {
			out = append(out, convertPDU(v))
		}
	}
	return out, nil
}

// Walk checks ctx only before starting; once the bulk walk is running a
// cancel is not observed until it finishes (each request is bounded by
// Timeout x (Retries+1)).
func (s *gosnmpSession) Walk(ctx context.Context, root string) ([]VarBind, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// BulkWalkAll stops once a returned OID leaves the root subtree.
	pdus, err := s.c.BulkWalkAll("." + strings.TrimPrefix(root, "."))
	if err != nil {
		return nil, fmt.Errorf("snmp: walk %s: %w", root, scrub(err, s.creds))
	}
	out := make([]VarBind, 0, len(pdus))
	for _, p := range pdus {
		out = append(out, convertPDU(p))
	}
	return out, nil
}

func (s *gosnmpSession) Close() error {
	if s.g.Conn == nil {
		return nil
	}
	return s.g.Conn.Close()
}

func convertPDU(p gosnmp.SnmpPDU) VarBind {
	vb := VarBind{OID: strings.TrimPrefix(p.Name, ".")}
	// A value of a Go type the PDU type does not promise is VBOther: it has
	// no value, and absent is never shown as zero.
	switch p.Type {
	case gosnmp.Integer:
		if n, ok := toInt64(p.Value); ok {
			vb.Type, vb.Int = VBInteger, n
		} else {
			vb.Type = VBOther
		}
	case gosnmp.Gauge32, gosnmp.Counter32, gosnmp.Uinteger32:
		if n, ok := toUint64(p.Value); ok {
			vb.Type, vb.Uint = VBUnsigned, n
		} else {
			vb.Type = VBOther
		}
	case gosnmp.Counter64:
		if n, ok := toUint64(p.Value); ok {
			vb.Type, vb.Uint = VBCounter64, n
		} else {
			vb.Type = VBOther
		}
	case gosnmp.OctetString:
		switch v := p.Value.(type) {
		case []byte:
			vb.Type, vb.Str = VBString, string(v)
		case string:
			vb.Type, vb.Str = VBString, v
		default:
			vb.Type = VBOther
		}
	case gosnmp.ObjectIdentifier:
		if v, ok := p.Value.(string); ok {
			vb.Type, vb.Str = VBOID, strings.TrimPrefix(v, ".")
		} else {
			vb.Type = VBOther
		}
	case gosnmp.TimeTicks:
		if n, ok := toUint64(p.Value); ok {
			vb.Type, vb.Uint = VBTimeticks, n
		} else {
			vb.Type = VBOther
		}
	case gosnmp.NoSuchObject, gosnmp.NoSuchInstance, gosnmp.EndOfMibView:
		vb.Type = VBNoSuch
	default:
		vb.Type = VBOther
	}
	return vb
}

// toInt64 and toUint64 convert the Go value gosnmp decoded; ok is false for
// a type they do not know.
func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		return int64(x), true
	}
	return 0, false
}

func toUint64(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint:
		return uint64(x), true
	case uint8:
		return uint64(x), true
	case uint16:
		return uint64(x), true
	case uint32:
		return uint64(x), true
	case uint64:
		return x, true
	case int:
		return uint64(x), true
	case int32:
		return uint64(x), true
	case int64:
		return uint64(x), true
	}
	return 0, false
}
