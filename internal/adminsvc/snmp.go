package adminsvc

import (
	"strings"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// checkSecret validates a provided credential with check (adminval's
// rules). Messages never contain it.
func checkSecret(field string, s Secret, check func(string) error) (string, bool, error) {
	v, ok := s.Value()
	if !ok {
		return "", false, nil
	}
	if v == "" {
		return "", true, adminval.Invalid(field, "must not be empty; omit it to keep the stored value")
	}
	if err := check(v); err != nil {
		return "", true, err
	}
	return v, true, nil
}

// validSNMP checks in against the stored target prev (nil if none) and
// returns the target to store, with the sealed credentials it keeps, and
// the new plaintext credentials to seal, by field. Every invalid field is
// reported (adminval.Errors).
//
// A stored credential is kept only while the agent's address is the same:
// same version and same SNMP port. With another port the request goes to
// another agent on the host, so the credentials must be entered again,
// just as after a host change.
func validSNMP(serverID int64, in SNMPInput, prev *store.SNMPTarget) (store.SNMPTarget, map[string]string, error) {
	t := store.SNMPTarget{ServerID: serverID, Enabled: in.Enabled, Version: in.Version}
	if in.Version != "2c" && in.Version != "3" {
		return t, nil, adminval.Invalid("snmp.version", "want 2c or 3")
	}
	var errs []error
	port := in.Port
	if port == 0 {
		port = 161
	}
	if _, err := adminval.SNMPPort(port); err != nil {
		errs = append(errs, err)
	}
	t.Port = port
	iv := in.IntervalS
	if iv == 0 {
		iv = 60
	}
	errs = append(errs, adminval.SNMPInterval(iv))
	t.PollIntervalS = iv
	prof, err := adminval.SNMPProfile(in.Profile)
	errs = append(errs, err)
	t.ProfileOverride = prof
	t.HidePosition, t.HideIdentifiers = !in.ShowPosition, !in.ShowIdentifiers
	if prev != nil {
		t.DetectedProfile, t.LastOKNs, t.LastError, t.LastErrorNs = prev.DetectedProfile, prev.LastOKNs, prev.LastError, prev.LastErrorNs
	}

	sameVersion := prev != nil && prev.Version == in.Version
	samePort := prev != nil && prev.Port == port
	plain := map[string]string{}
	// need takes a provided credential, or keeps the stored one of the
	// same version and port, or fails.
	need := func(field, name string, s Secret, check func(string) error, stored []byte) []byte {
		v, ok, err := checkSecret("snmp."+field, s, check)
		switch {
		case err != nil:
			errs = append(errs, err)
		case ok:
			plain[field] = v
		case sameVersion && samePort && len(stored) > 0:
			return stored
		case sameVersion && !samePort && len(stored) > 0:
			errs = append(errs, adminval.Invalid("snmp."+field, "the %s must be entered again: the SNMP port changed", name))
		default:
			errs = append(errs, adminval.Invalid("snmp."+field, "the %s is required", name))
		}
		return nil
	}
	switch in.Version {
	case "2c":
		var stored []byte
		if prev != nil {
			stored = prev.CommunityEnc
		}
		t.CommunityEnc = need(snmppoll.FieldCommunity, "community", in.Community, adminval.SNMPCommunity, stored)
	case "3":
		errs = append(errs, adminval.SNMPV3User(in.V3User))
		// Protocol rules (SHA-2 and AES only) with placeholder passphrases;
		// snmp's messages are fixed texts.
		probe := snmp.Credentials{Version: "3", User: "probe", AuthProto: in.V3AuthProto, PrivProto: in.V3PrivProto,
			AuthPass: "x", PrivPass: "x"}
		if err := probe.Validate(); err != nil {
			field := "snmp.v3_auth_proto"
			if strings.Contains(err.Error(), "privacy") {
				field = "snmp.v3_priv_proto"
			}
			errs = append(errs, adminval.Invalid(field, "%s", strings.TrimPrefix(err.Error(), "snmp: ")))
		}
		t.V3User, t.V3AuthProto, t.V3PrivProto = in.V3User, in.V3AuthProto, in.V3PrivProto
		var sa, sp []byte
		if prev != nil {
			sa, sp = prev.V3AuthPassEnc, prev.V3PrivPassEnc
		}
		t.V3AuthPassEnc = need(snmppoll.FieldV3AuthPass, "authentication passphrase", in.V3AuthPass, passphrase("snmp.v3_auth_pass"), sa)
		t.V3PrivPassEnc = need(snmppoll.FieldV3PrivPass, "privacy passphrase", in.V3PrivPass, passphrase("snmp.v3_priv_pass"), sp)
	}
	if err := adminval.Join(errs...); err != nil {
		return t, nil, err
	}
	return t, plain, nil
}

func passphrase(field string) func(string) error {
	return func(v string) error { return adminval.SNMPPassphrase(field, v) }
}
