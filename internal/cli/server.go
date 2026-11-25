// Package cli implements the `ticktrace server` management subcommands.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"text/tabwriter"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// Store is the subset of the repository the server commands use.
type Store interface {
	AddServer(ctx context.Context, s store.Server) (int64, error)
	GetServer(ctx context.Context, id int64) (store.Server, bool, error)
	ListServers(ctx context.Context) ([]store.Server, error)
	RemoveServer(ctx context.Context, id int64) error
	SetEnabled(ctx context.Context, id int64, enabled bool) error
}

// RunServer executes `ticktrace server <args...>` against st, writing normal
// output to out. Changes are audited with au.
func RunServer(ctx context.Context, st Store, au Audit, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: ticktrace server <add|list|remove|enable|disable> ...")
	}
	switch args[0] {
	case "add":
		return add(ctx, st, au, args[1:], out)
	case "list":
		return list(ctx, st, out)
	case "remove":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = au.run(ctx, "server.delete", objectID("server", id), func() (change, error) {
			cur, err := getServer(ctx, st, id)
			if err != nil {
				return change{}, err
			}
			if err := st.RemoveServer(ctx, id); err != nil {
				return change{}, err
			}
			return change{before: serverAudit(cur), after: map[string]any{}}, nil
		})
		if err != nil {
			return fmt.Errorf("remove server %d: %w", id, err)
		}
		fmt.Fprintf(out, "removed server %d\n", id)
		return nil
	case "enable", "disable":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		en := args[0] == "enable"
		err = au.run(ctx, "server.update", objectID("server", id), func() (change, error) {
			cur, err := getServer(ctx, st, id)
			if err != nil {
				return change{}, err
			}
			if err := st.SetEnabled(ctx, id, en); err != nil {
				return change{}, err
			}
			after, err := getServer(ctx, st, id)
			if err != nil {
				return change{}, err
			}
			return change{before: serverAudit(cur), after: serverAudit(after)}, nil
		})
		if err != nil {
			return fmt.Errorf("%s server %d: %w", args[0], id, err)
		}
		fmt.Fprintf(out, "%sd server %d\n", args[0], id)
		return nil
	default:
		return fmt.Errorf("unknown server command %q (want add|list|remove|enable|disable)", args[0])
	}
}

// errNoServer is the error of a command on a server id that does not exist.
var errNoServer = errors.New("no such server")

func getServer(ctx context.Context, st Store, id int64) (store.Server, error) {
	s, ok, err := st.GetServer(ctx, id)
	if err != nil {
		return store.Server{}, err
	}
	if !ok {
		return store.Server{}, errNoServer
	}
	return s, nil
}

func parseID(args []string) (int64, error) {
	if len(args) != 1 {
		return 0, errors.New("expected exactly one server ID")
	}
	id, err := strconv.ParseInt(args[0], 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid server ID %q", args[0])
	}
	return id, nil
}

func add(ctx context.Context, st Store, au Audit, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("server add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	host := fs.String("host", "", "NTP server host name or address (required)")
	port := fs.Uint("port", 123, "NTP server UDP port")
	label := fs.String("label", "", "display label (required)")
	public := fs.Bool("public", false, "expose on the public API")
	reference := fs.Bool("reference", false, "mark as the reference server")
	interval := fs.Int("interval", 64, "poll interval in seconds ("+adminval.AllowedIntervals+")")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("server add: %w", err)
	}
	if *host == "" || *label == "" {
		return errors.New("server add: --host and --label are required")
	}
	// The admin API's rules (internal/adminval).
	h, err := adminval.Host(*host)
	if err != nil {
		return fmt.Errorf("server add: %w", err)
	}
	if *port > 65535 {
		return fmt.Errorf("server add: invalid --port %d", *port)
	}
	p, err := adminval.Port(int(*port))
	if err != nil {
		return fmt.Errorf("server add: invalid --port %d", *port)
	}
	l, err := adminval.Label(*label)
	if err != nil {
		return fmt.Errorf("server add: %w", err)
	}
	iv, err := adminval.IntervalS(*interval)
	if err != nil {
		return fmt.Errorf("invalid --interval %d: allowed values are %s", *interval, adminval.AllowedIntervals)
	}
	if iv < adminval.MinPoliteIntervalS {
		fmt.Fprintf(out, "warning: an interval below %d s is only for servers you operate; public servers rate-limit (kiss-o'-death RATE) and treat it as abuse\n", adminval.MinPoliteIntervalS)
	}
	var id int64
	err = au.run(ctx, "server.create", "server", func() (change, error) {
		var err error
		id, err = st.AddServer(ctx, store.Server{
			Host: h, Port: p, Label: l,
			Enabled: true, Public: *public, IsReference: *reference, IntervalS: iv,
		})
		if err != nil {
			return change{}, err
		}
		created, err := getServer(ctx, st, id)
		if err != nil {
			return change{object: objectID("server", id)}, err
		}
		return change{object: objectID("server", id), before: map[string]any{}, after: serverAudit(created)}, nil
	})
	switch {
	case errors.Is(err, store.ErrReferenceExists):
		return errors.New("a reference server already exists; remove it first or add this server without --reference")
	case errors.Is(err, store.ErrServerExists):
		return fmt.Errorf("a server with host %s and port %d already exists", *host, *port)
	case err != nil:
		return fmt.Errorf("add server: %w", err)
	}
	fmt.Fprintf(out, "added server %d\n", id)
	return nil
}

func yn(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func list(ctx context.Context, st Store, out io.Writer) error {
	servers, err := st.ListServers(ctx)
	if err != nil {
		return fmt.Errorf("list servers: %w", err)
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tLABEL\tHOST:PORT\tREFERENCE\tPUBLIC\tENABLED\tINTERVAL\tSTATE")
	follows := store.FollowsOthers(servers)
	for _, s := range servers {
		fmt.Fprintf(tw, "%d\t%s\t%s:%d\t%s\t%s\t%s\t%ds\t%s\n",
			s.ID, s.Label, s.Host, s.Port, yn(s.IsReference), yn(s.Public), yn(s.Enabled),
			s.EffectiveIntervalS(follows), s.State)
	}
	return tw.Flush()
}
