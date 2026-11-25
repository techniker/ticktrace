package snmp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
	"github.com/stretchr/testify/require"
)

func TestValidateCredentials(t *testing.T) {
	v3 := func(auth, priv, ap, pp string) Credentials {
		return Credentials{Version: "3", User: "u", AuthProto: auth, AuthPass: ap, PrivProto: priv, PrivPass: pp}
	}
	require.Error(t, Credentials{Version: "2c"}.Validate())
	require.NoError(t, Credentials{Version: "2c", Community: "public"}.Validate())
	require.Error(t, Credentials{Version: "1", Community: "x"}.Validate())
	require.Error(t, v3("MD5", "AES", "authpass12", "privpass12").Validate())
	require.Error(t, v3("SHA", "AES", "authpass12", "privpass12").Validate())
	require.Error(t, v3("SHA256", "DES", "authpass12", "privpass12").Validate())
	require.Error(t, v3("SHA256", "AES256", "", "privpass12").Validate())
	require.Error(t, v3("SHA256", "AES256", "authpass12", "").Validate())
	require.Error(t, Credentials{Version: "3", AuthProto: "SHA256", AuthPass: "a", PrivProto: "AES", PrivPass: "b"}.Validate())
	require.NoError(t, v3("SHA256", "AES256", "authpass12", "privpass12").Validate())
	for _, a := range []string{"SHA224", "SHA256", "SHA384", "SHA512"} {
		for _, p := range []string{"AES", "AES192", "AES256"} {
			require.NoError(t, v3(a, p, "authpass12", "privpass12").Validate())
		}
	}
}

func TestValidateErrorHidesSecrets(t *testing.T) {
	err := Credentials{Version: "3", User: "u", AuthProto: "MD5", AuthPass: "sekret-auth", PrivProto: "AES", PrivPass: "sekret-priv"}.Validate()
	require.Error(t, err)
	require.False(t, strings.Contains(err.Error(), "sekret"))
}

func TestGoSNMPMapping(t *testing.T) {
	g, err := newGoSNMP(Target{
		Creds: Credentials{Version: "3", User: "u", AuthProto: "SHA512", AuthPass: "aaaaaaaa", PrivProto: "AES192", PrivPass: "bbbbbbbb"},
	})
	require.NoError(t, err)
	require.Equal(t, gosnmp.Version3, g.Version)
	require.Equal(t, gosnmp.AuthPriv, g.MsgFlags&^gosnmp.Reportable)
	usm := g.SecurityParameters.(*gosnmp.UsmSecurityParameters)
	require.Equal(t, gosnmp.SHA512, usm.AuthenticationProtocol)
	require.Equal(t, gosnmp.AES192, usm.PrivacyProtocol)
	require.EqualValues(t, 25, g.MaxRepetitions)
	require.EqualValues(t, 2e9, int64(g.Timeout))
	require.Equal(t, 1, g.Retries)

	g, err = newGoSNMP(Target{Creds: Credentials{Version: "2c", Community: "public"}})
	require.NoError(t, err)
	require.Equal(t, gosnmp.Version2c, g.Version)
	require.Equal(t, "public", g.Community)

	_, err = newGoSNMP(Target{Creds: Credentials{Version: "2c"}})
	require.Error(t, err)
}

func TestConvertPDU(t *testing.T) {
	cases := []struct {
		pdu  gosnmp.SnmpPDU
		want VarBind
	}{
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Integer, Value: 5}, VarBind{OID: "1.2", Type: VBInteger, Int: 5}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Gauge32, Value: uint(7)}, VarBind{OID: "1.2", Type: VBUnsigned, Uint: 7}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Counter32, Value: uint(8)}, VarBind{OID: "1.2", Type: VBUnsigned, Uint: 8}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Uinteger32, Value: uint32(9)}, VarBind{OID: "1.2", Type: VBUnsigned, Uint: 9}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Counter64, Value: uint64(1) << 63}, VarBind{OID: "1.2", Type: VBCounter64, Uint: 1 << 63}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.OctetString, Value: []byte("hi")}, VarBind{OID: "1.2", Type: VBString, Str: "hi"}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.ObjectIdentifier, Value: ".1.3.6"}, VarBind{OID: "1.2", Type: VBOID, Str: "1.3.6"}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.TimeTicks, Value: uint32(100)}, VarBind{OID: "1.2", Type: VBTimeticks, Uint: 100}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.NoSuchObject}, VarBind{OID: "1.2", Type: VBNoSuch}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.NoSuchInstance}, VarBind{OID: "1.2", Type: VBNoSuch}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.EndOfMibView}, VarBind{OID: "1.2", Type: VBNoSuch}},
		{gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.IPAddress, Value: "1.2.3.4"}, VarBind{OID: "1.2", Type: VBOther}},
	}
	for _, c := range cases {
		require.Equal(t, c.want, convertPDU(c.pdu), c.pdu.Type.String())
	}
}

func TestConvertPDUUnexpectedValueTypeIsOther(t *testing.T) {
	for _, typ := range []gosnmp.Asn1BER{gosnmp.Integer, gosnmp.Gauge32, gosnmp.Counter32,
		gosnmp.Uinteger32, gosnmp.Counter64, gosnmp.TimeTicks, gosnmp.OctetString, gosnmp.ObjectIdentifier} {
		got := convertPDU(gosnmp.SnmpPDU{Name: ".1.2", Type: typ, Value: 3.5})
		require.Equal(t, VarBind{OID: "1.2", Type: VBOther}, got, typ.String())
	}
	// A nil value (no payload) is not zero either.
	require.Equal(t, VarBind{OID: "1.2", Type: VBOther},
		convertPDU(gosnmp.SnmpPDU{Name: ".1.2", Type: gosnmp.Counter64}))
}

func TestChunkOIDs(t *testing.T) {
	oids := make([]string, 130)
	chunks := chunk(oids, 60)
	require.Len(t, chunks, 3)
	require.Len(t, chunks[0], 60)
	require.Len(t, chunks[2], 10)
}

type failClient struct{ msg string }

func (f failClient) Get([]string) (*gosnmp.SnmpPacket, error) { return nil, errors.New(f.msg) }
func (f failClient) BulkWalkAll(string) ([]gosnmp.SnmpPDU, error) {
	return nil, errors.New(f.msg)
}

func TestSessionErrorsScrubSecrets(t *testing.T) {
	creds := Credentials{Version: "3", Community: "comm-secret", AuthPass: "auth-secret", PrivPass: "priv-secret"}
	s := &gosnmpSession{c: failClient{"boom comm-secret auth-secret priv-secret"}, creds: creds}
	_, err := s.Get(context.Background(), []string{"1.3"})
	require.Error(t, err)
	_, err2 := s.Walk(context.Background(), "1.3")
	require.Error(t, err2)
	for _, e := range []error{err, err2} {
		require.NotContains(t, e.Error(), "secret")
		require.Contains(t, e.Error(), "boom")
	}
}

func TestScrubSecrets(t *testing.T) {
	c := Credentials{Community: "comm-secret", AuthPass: "auth-secret", PrivPass: "priv-secret"}
	require.Equal(t, "x *** *** *** y", ScrubSecrets("x comm-secret auth-secret priv-secret y", c))
	require.Equal(t, "plain", ScrubSecrets("plain", Credentials{}))
}
