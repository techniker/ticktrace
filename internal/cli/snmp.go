package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// SNMPStore is the subset of the repository the snmp commands use.
type SNMPStore interface {
	UpsertSNMPTarget(ctx context.Context, t store.SNMPTarget) error
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error)
	SetSNMPEnabled(ctx context.Context, serverID int64, enabled bool) error
	RemoveSNMPTarget(ctx context.Context, serverID int64) error
	ListServers(ctx context.Context) ([]store.Server, error)
}

// SNMPPoller computes one poll without storing anything.
type SNMPPoller interface {
	Poll(ctx context.Context, srv store.Server, t store.SNMPTarget) (store.SNMPPollRecord, error)
}

// SNMPDeps are the collaborators of the snmp commands.
type SNMPDeps struct {
	Store  SNMPStore
	Box    *secret.Box
	Poller SNMPPoller
	Audit  Audit // records set, enable, disable and remove
}

// RunSNMP executes `ticktrace snmp <args...>`. Secrets are read from in, one
// per line, and never accepted as flags or printed.
func RunSNMP(ctx context.Context, d SNMPDeps, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: ticktrace snmp <set|show|enable|disable|remove|test> ...")
	}
	switch args[0] {
	case "set":
		return snmpSet(ctx, d, args[1:], in, out)
	case "show":
		return snmpShow(ctx, d, args[1:], out)
	case "enable", "disable":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = d.Audit.run(ctx, "server.snmp.set", objectID("server", id), func() (change, error) {
			before, err := snmpTarget(ctx, d.Store, id)
			if err != nil {
				return change{}, err
			}
			if err := d.Store.SetSNMPEnabled(ctx, id, args[0] == "enable"); err != nil {
				return change{}, err
			}
			after, err := snmpTarget(ctx, d.Store, id)
			if err != nil {
				return change{}, err
			}
			return change{before: snmpAudit(before, false), after: snmpAudit(after, false)}, nil
		})
		if err != nil {
			return fmt.Errorf("%s snmp target %d: %w", args[0], id, err)
		}
		fmt.Fprintf(out, "%sd snmp target %d\n", args[0], id)
		return nil
	case "remove":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = d.Audit.run(ctx, "server.snmp.remove", objectID("server", id), func() (change, error) {
			before, err := snmpTarget(ctx, d.Store, id)
			if err != nil {
				return change{}, err
			}
			if err := d.Store.RemoveSNMPTarget(ctx, id); err != nil {
				return change{}, err
			}
			return change{before: snmpAudit(before, false), after: snmpAudit(nil, false)}, nil
		})
		if err != nil {
			return fmt.Errorf("remove snmp target %d: %w", id, err)
		}
		fmt.Fprintf(out, "removed snmp target %d\n", id)
		return nil
	case "test":
		return snmpTest(ctx, d, args[1:], out)
	default:
		return fmt.Errorf("unknown snmp command %q (want set|show|enable|disable|remove|test)", args[0])
	}
}

// snmpTarget returns the SNMP block of server id, or an error when it has
// none.
func snmpTarget(ctx context.Context, st SNMPStore, id int64) (*store.SNMPTarget, error) {
	t, ok, err := st.GetSNMPTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("server %d has no snmp target", id)
	}
	return &t, nil
}

// readSecrets reads one non-empty line per name; errors name the missing
// secret without echoing any input.
func readSecrets(in io.Reader, names ...string) ([]string, error) {
	sc := bufio.NewScanner(in)
	var vals []string
	for _, n := range names {
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return nil, fmt.Errorf("read %s from stdin: %w", n, err)
			}
			return nil, fmt.Errorf("missing %s on stdin", n)
		}
		line := sc.Text()
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if line == "" {
			return nil, fmt.Errorf("empty %s on stdin", n)
		}
		vals = append(vals, line)
	}
	return vals, nil
}

func snmpSet(ctx context.Context, d SNMPDeps, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("snmp set: expected a server ID")
	}
	id, err := parseID(args[:1])
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("snmp set", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	version := fs.String("version", "", "SNMP version: 2c or 3 (required)")
	port := fs.Int("port", 161, "agent UDP port")
	profile := fs.String("profile", "auto", "device profile: auto|ltng|mbgos|lt")
	interval := fs.Int("interval", 60, "poll interval in seconds (10-600)")
	showPos := fs.Bool("show-position", false, "publish the GPS position")
	showIDs := fs.Bool("show-identifiers", false, "publish serial, firmware, sysDescr, MAC and PTP identities")
	user := fs.String("user", "", "v3 user name")
	auth := fs.String("auth", "", "v3 auth protocol: SHA224|SHA256|SHA384|SHA512")
	priv := fs.String("priv", "", "v3 privacy protocol: AES|AES192|AES256")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("snmp set: %w", err)
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("snmp set: unexpected argument %q", fs.Arg(0))
	}
	// The admin API's rules (internal/adminval).
	if _, err := adminval.SNMPPort(*port); err != nil {
		return fmt.Errorf("snmp set: invalid --port %d", *port)
	}
	if err := adminval.SNMPInterval(*interval); err != nil {
		return fmt.Errorf("snmp set: invalid --interval %d: must be %d-%d seconds", *interval, adminval.MinSNMPInterval, adminval.MaxSNMPInterval)
	}
	if *profile == "" {
		return fmt.Errorf("snmp set: invalid --profile %q (want auto|ltng|mbgos|lt)", *profile)
	}
	override, err := adminval.SNMPProfile(*profile)
	if err != nil {
		return fmt.Errorf("snmp set: invalid --profile %q (want auto|ltng|mbgos|lt)", *profile)
	}

	// Validate everything but the secrets first so a bad flag never
	// consumes stdin; then Credentials.Validate checks the rules.
	cred := snmp.Credentials{Version: *version, User: *user, AuthProto: *auth, PrivProto: *priv}
	switch *version {
	case "2c":
		v, err := readSecrets(in, "community")
		if err != nil {
			return fmt.Errorf("snmp set: %w", err)
		}
		cred.Community = v[0]
	case "3":
		if cred.User == "" || cred.AuthProto == "" || cred.PrivProto == "" {
			return errors.New("snmp set: v3 requires --user, --auth and --priv")
		}
		// Protocol rules are checked with placeholder passphrases before
		// reading stdin.
		probe := cred
		probe.AuthPass, probe.PrivPass = "x", "x"
		if err := probe.Validate(); err != nil {
			return fmt.Errorf("snmp set: %w", err)
		}
		v, err := readSecrets(in, "authentication passphrase", "privacy passphrase")
		if err != nil {
			return fmt.Errorf("snmp set: %w", err)
		}
		cred.AuthPass, cred.PrivPass = v[0], v[1]
	default:
		return errors.New("snmp set: --version must be 2c or 3")
	}
	if err := cred.Validate(); err != nil {
		return fmt.Errorf("snmp set: %w", err)
	}
	// Credential lengths and characters, as the admin API checks them.
	if *version == "2c" {
		err = adminval.SNMPCommunity(cred.Community)
	} else if err = adminval.SNMPV3User(cred.User); err == nil {
		if err = adminval.SNMPPassphrase("snmp.v3_auth_pass", cred.AuthPass); err == nil {
			err = adminval.SNMPPassphrase("snmp.v3_priv_pass", cred.PrivPass)
		}
	}
	if err != nil {
		return fmt.Errorf("snmp set: %w", err)
	}

	servers, err := d.Store.ListServers(ctx)
	if err != nil {
		return fmt.Errorf("list servers: %w", err)
	}
	found := false
	for _, s := range servers {
		if s.ID == id {
			found = true
		}
	}
	if !found {
		return fmt.Errorf("snmp set: server %d does not exist", id)
	}

	t := store.SNMPTarget{
		ServerID: id, Enabled: true, Version: *version, Port: *port,
		ProfileOverride: override, PollIntervalS: *interval, HidePosition: !*showPos,
		HideIdentifiers: !*showIDs,
	}
	if *version == "2c" {
		t.CommunityEnc = d.Box.Seal([]byte(cred.Community), secret.AAD(id, snmppoll.FieldCommunity))
	} else {
		t.V3User, t.V3AuthProto, t.V3PrivProto = cred.User, cred.AuthProto, cred.PrivProto
		t.V3AuthPassEnc = d.Box.Seal([]byte(cred.AuthPass), secret.AAD(id, snmppoll.FieldV3AuthPass))
		t.V3PrivPassEnc = d.Box.Seal([]byte(cred.PrivPass), secret.AAD(id, snmppoll.FieldV3PrivPass))
	}
	err = d.Audit.run(ctx, "server.snmp.set", objectID("server", id), func() (change, error) {
		cur, ok, err := d.Store.GetSNMPTarget(ctx, id)
		if err != nil {
			return change{}, err
		}
		var before *store.SNMPTarget
		if ok {
			before = &cur
		}
		if err := d.Store.UpsertSNMPTarget(ctx, t); err != nil {
			return change{}, err
		}
		return change{before: snmpAudit(before, false), after: snmpAudit(&t, true)}, nil
	})
	if err != nil {
		return fmt.Errorf("save snmp target: %w", err)
	}
	fmt.Fprintf(out, "configured snmp target for server %d\n", id)
	return nil
}

func snmpShow(ctx context.Context, d SNMPDeps, args []string, out io.Writer) error {
	var targets []store.SNMPTarget
	if len(args) == 0 {
		all, err := d.Store.ListSNMPTargets(ctx)
		if err != nil {
			return fmt.Errorf("list snmp targets: %w", err)
		}
		sort.Slice(all, func(i, j int) bool { return all[i].ServerID < all[j].ServerID })
		targets = all
	} else {
		id, err := parseID(args)
		if err != nil {
			return err
		}
		t, ok, err := d.Store.GetSNMPTarget(ctx, id)
		if err != nil {
			return fmt.Errorf("get snmp target %d: %w", id, err)
		}
		if !ok {
			return fmt.Errorf("server %d has no snmp target", id)
		}
		targets = []store.SNMPTarget{t}
	}
	for _, t := range targets {
		prof := t.ProfileOverride
		if prof == "" {
			prof = t.DetectedProfile
		}
		if prof == "" {
			prof = "auto (not yet detected)"
		}
		lastOK := "never"
		if t.LastOKNs != 0 {
			lastOK = time.Unix(0, t.LastOKNs).UTC().Format(time.RFC3339)
		}
		lastErr := t.LastError
		if lastErr == "" {
			lastErr = "none"
		}
		fmt.Fprintf(out, "server %d\n  version: %s\n  port: %d\n  profile: %s\n  interval: %ds\n  hide_position: %s\n  hide_identifiers: %s\n  enabled: %s\n  last OK: %s\n  last error: %s\n",
			t.ServerID, t.Version, t.Port, prof, t.PollIntervalS, yn(t.HidePosition), yn(t.HideIdentifiers), yn(t.Enabled), lastOK, lastErr)
		if t.V3User != "" {
			fmt.Fprintf(out, "  v3 user: %s\n", t.V3User)
		}
	}
	return nil
}

func snmpTest(ctx context.Context, d SNMPDeps, args []string, out io.Writer) error {
	id, err := parseID(args)
	if err != nil {
		return err
	}
	t, ok, err := d.Store.GetSNMPTarget(ctx, id)
	if err != nil {
		return fmt.Errorf("get snmp target %d: %w", id, err)
	}
	if !ok {
		return fmt.Errorf("server %d has no snmp target", id)
	}
	servers, err := d.Store.ListServers(ctx)
	if err != nil {
		return fmt.Errorf("list servers: %w", err)
	}
	var srv store.Server
	found := false
	for _, s := range servers {
		if s.ID == id {
			srv, found = s, true
		}
	}
	if !found {
		return fmt.Errorf("server %d does not exist", id)
	}
	rec, perr := d.Poller.Poll(ctx, srv, t)
	if perr != nil {
		return fmt.Errorf("snmp test of server %d failed: %w", id, perr)
	}
	name := func(k, idx string) string {
		if idx != "" {
			return k + "." + idx
		}
		return k
	}
	for _, m := range rec.Metrics {
		switch {
		case m.Int != nil:
			fmt.Fprintf(out, "%s = %d\n", name(m.Key, m.Idx), *m.Int)
		case m.Uint != nil:
			fmt.Fprintf(out, "%s = %s\n", name(m.Key, m.Idx), strconv.FormatUint(*m.Uint, 10))
		case m.Text != nil:
			fmt.Fprintf(out, "%s = %s\n", name(m.Key, m.Idx), *m.Text)
		}
	}
	for _, s := range rec.States {
		v := s.Label
		if v == "" {
			v = strconv.FormatInt(s.Value, 10)
		}
		fmt.Fprintf(out, "%s = %s\n", name(s.Key, s.Idx), v)
	}
	if len(rec.Snapshot) > 0 {
		fmt.Fprintf(out, "snapshot: %s\n", rec.Snapshot)
	}
	return nil
}
