package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/store"
)

// APIStore is the subset of the repository the api commands use.
type APIStore interface {
	adminsvc.DeviceAPIStore
	ListDeviceAPITargets(ctx context.Context) ([]store.DeviceAPITarget, error)
	SetDeviceAPIEnabled(ctx context.Context, serverID int64, enabled bool) error
}

// APIDeps are the collaborators of the api commands.
type APIDeps struct {
	Store APIStore
	// Service validates, seals and tests exactly as the admin area does.
	Service *adminsvc.DeviceAPI
	Audit   Audit // records set, enable, disable and remove (server.api.*)
}

const apiUsage = "usage: ticktrace api <set|show|enable|disable|remove|test> <server-id> ..."

// RunAPI executes `ticktrace api <args...>`: the meinbergOS REST API source
// of a server. The password is read from in (one line), never from a flag,
// and never printed.
func RunAPI(ctx context.Context, d APIDeps, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(apiUsage)
	}
	switch args[0] {
	case "set":
		return apiSet(ctx, d, args[1:], in, out)
	case "show":
		return apiShow(ctx, d, args[1:], out)
	case "enable", "disable":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = d.Audit.run(ctx, "server.api.set", objectID("server", id), func() (change, error) {
			before, err := apiView(ctx, d, id)
			if err != nil {
				return change{}, err
			}
			if err := d.Store.SetDeviceAPIEnabled(ctx, id, args[0] == "enable"); err != nil {
				return change{}, err
			}
			after, err := apiView(ctx, d, id)
			if err != nil {
				return change{}, err
			}
			return change{before: apiAudit(before), after: apiAudit(after)}, nil
		})
		if err != nil {
			return fmt.Errorf("%s device api of server %d: %w", args[0], id, err)
		}
		fmt.Fprintf(out, "%sd device api of server %d\n", args[0], id)
		return nil
	case "remove":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = d.Audit.run(ctx, "server.api.remove", objectID("server", id), func() (change, error) {
			ch, err := d.Service.Remove(ctx, id)
			return change{before: ch.Before, after: ch.After}, err
		})
		if err != nil {
			return fmt.Errorf("remove device api of server %d: %w", id, err)
		}
		fmt.Fprintf(out, "removed device api of server %d\n", id)
		return nil
	case "test":
		return apiTest(ctx, d, args[1:], out)
	default:
		return fmt.Errorf("unknown api command %q (want set|show|enable|disable|remove|test)", args[0])
	}
}

// apiView returns the API block of server id, or an error when it has none.
func apiView(ctx context.Context, d APIDeps, id int64) (*adminsvc.DeviceAPIView, error) {
	v, err := d.Service.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if v == nil {
		return nil, fmt.Errorf("server %d has no device api", id)
	}
	return v, nil
}

// apiAudit is the API block for the audit diff, as the admin area writes it.
func apiAudit(v *adminsvc.DeviceAPIView) map[string]any {
	if v == nil {
		return map[string]any{"api": nil}
	}
	return map[string]any{"api": map[string]any{
		"enabled": v.Enabled, "base_url": v.BaseURL, "username": v.Username, "password": v.Password,
		"tls_pin_sha256": v.TLSPinSHA256, "interval_s": v.IntervalS, "public_receiver": v.PublicReceiver,
		"public_antenna": v.PublicAntenna, "public_system": v.PublicSystem, "public_skyplot": v.PublicSkyplot,
		"public_signal_env": v.PublicSignalEnv,
	}}
}

// apiGroups are the data groups --private can name.
var apiGroups = []string{"receiver", "antenna", "system", "skyplot", "signal-env"}

func apiSet(ctx context.Context, d APIDeps, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("api set: expected a server ID")
	}
	id, err := parseID(args[:1])
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("api set", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	baseURL := fs.String("url", "", "base URL, https://host[:port] (default https://<server host>)")
	user := fs.String("user", "", "API user name (required)")
	pin := fs.String("pin", "", "SHA-256 fingerprint of the device certificate to accept (see `api test`); \"none\" removes a pin")
	interval := fs.Int("interval", 60, "poll interval in seconds (10-600)")
	private := fs.String("private", "", "comma list of data groups kept out of the public API: receiver,antenna,system,skyplot,signal-env")
	keep := fs.Bool("keep-password", false, "keep the stored password (same base URL only) instead of reading one from stdin")
	disabled := fs.Bool("disabled", false, "store the settings with polling off")
	if err := fs.Parse(args[1:]); err != nil {
		return fmt.Errorf("api set: %w", err)
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("api set: unexpected argument %q", fs.Arg(0))
	}
	priv := map[string]bool{}
	if *private != "" {
		for _, g := range strings.Split(*private, ",") {
			g = strings.TrimSpace(g)
			ok := false
			for _, k := range apiGroups {
				ok = ok || k == g
			}
			if !ok {
				return fmt.Errorf("api set: unknown group %q in --private (want %s)", g, strings.Join(apiGroups, ","))
			}
			priv[g] = true
		}
	}
	pub := func(g string) *bool { v := !priv[g]; return &v }
	input := adminsvc.DeviceAPIInput{Enabled: !*disabled, BaseURL: *baseURL, Username: *user, IntervalS: *interval,
		PublicReceiver: pub("receiver"), PublicAntenna: pub("antenna"), PublicSystem: pub("system"), PublicSkyplot: pub("skyplot"),
		PublicSignalEnv: pub("signal-env")}
	switch *pin {
	case "":
		// keep the stored pin (same base URL only)
	case "none":
		empty := ""
		input.TLSPinSHA256 = &empty
	default:
		p := *pin
		input.TLSPinSHA256 = &p
	}
	if *user == "" {
		return errors.New("api set: --user is required")
	}
	if !*keep {
		v, err := readSecrets(in, "password")
		if err != nil {
			return fmt.Errorf("api set: %w", err)
		}
		input.Password = adminsvc.NewSecret(v[0])
	}
	err = d.Audit.run(ctx, "server.api.set", objectID("server", id), func() (change, error) {
		_, ch, err := d.Service.Set(ctx, id, input, "")
		return change{before: ch.Before, after: ch.After}, err
	})
	if err != nil {
		return fmt.Errorf("api set: %w", err)
	}
	fmt.Fprintf(out, "configured device api for server %d\n", id)
	return nil
}

func apiShow(ctx context.Context, d APIDeps, args []string, out io.Writer) error {
	var ids []int64
	if len(args) == 0 {
		all, err := d.Store.ListDeviceAPITargets(ctx)
		if err != nil {
			return fmt.Errorf("list device api targets: %w", err)
		}
		for _, t := range all {
			ids = append(ids, t.ServerID)
		}
	} else {
		id, err := parseID(args)
		if err != nil {
			return err
		}
		ids = []int64{id}
	}
	for _, id := range ids {
		v, err := apiView(ctx, d, id)
		if err != nil {
			return err
		}
		pin := v.TLSPinSHA256
		if pin == "" {
			pin = "none (certificate chain and host name verified)"
		}
		var priv []string
		for g, p := range map[string]bool{"receiver": v.PublicReceiver, "antenna": v.PublicAntenna, "system": v.PublicSystem, "skyplot": v.PublicSkyplot,
			"signal-env": v.PublicSignalEnv} {
			if !p {
				priv = append(priv, g)
			}
		}
		privText := "none"
		if len(priv) > 0 {
			privText = strings.Join(slices.Sorted(slices.Values(priv)), ",")
		}
		lastOK := "never"
		if v.LastOK != "" {
			lastOK = v.LastOK
		}
		lastErr := "none"
		if v.LastError != "" {
			lastErr = fmt.Sprintf("%s (%s, %s)", v.LastError, v.LastErrorKind, v.LastErrorAt)
		}
		fmt.Fprintf(out, "server %d\n  base URL: %s\n  user: %s\n  password: %s\n  certificate pin: %s\n  interval: %ds\n  private groups: %s\n  enabled: %s\n  status: %s\n  last OK: %s\n  last error: %s\n",
			id, v.BaseURL, v.Username, v.Password, pin, v.IntervalS, privText, yn(v.Enabled), v.Status, lastOK, lastErr)
	}
	return nil
}

func apiTest(ctx context.Context, d APIDeps, args []string, out io.Writer) error {
	id, err := parseID(args)
	if err != nil {
		return err
	}
	r, err := d.Service.Test(ctx, id)
	if err != nil {
		var cd *adminsvc.CooldownError
		if errors.As(err, &cd) {
			return fmt.Errorf("api test: tested a moment ago; try again in %s", cd.RetryAfter.Round(time.Second))
		}
		return fmt.Errorf("api test: %w", err)
	}
	if fp := r.TLS.FingerprintSHA256; fp != "" {
		fmt.Fprintf(out, "certificate SHA-256: %s\n  subject: %s\n  valid until: %s\n  chain verified: %s\n", fp, r.TLS.Subject, r.TLS.NotAfter, yn(r.TLS.ChainVerified))
		if r.TLS.Pinned {
			fmt.Fprintf(out, "  matches the pin: %s\n", yn(r.TLS.PinMatches))
		} else if !r.TLS.ChainVerified {
			fmt.Fprintf(out, "  not trusted; after checking the fingerprint on the device, accept it with:\n    ticktrace api set %d --user <user> --keep-password --pin %s\n", id, fp)
		}
	}
	for _, p := range r.Partial {
		fmt.Fprintf(out, "note: %s\n", p)
	}
	if !r.OK {
		return fmt.Errorf("api test of server %d failed (%s): %s", id, r.ErrorKind, r.Error)
	}
	var pretty map[string]any
	if json.Unmarshal(r.Snapshot, &pretty) == nil {
		b, _ := json.MarshalIndent(pretty, "", "  ")
		fmt.Fprintf(out, "snapshot: %s\n", b)
	}
	return nil
}
