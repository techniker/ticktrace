package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// GraphStore is the subset of the repository the graph commands use.
type GraphStore interface {
	CreateGraph(ctx context.Context, in store.GraphInput) (store.Graph, error)
	ListGraphs(ctx context.Context) ([]store.Graph, error)
	DeleteGraph(ctx context.Context, slug string) error
	RenameGraph(ctx context.Context, slug, newSlug string) (store.Graph, error)
}

// GraphPath is the public URL path of a graph's PNG.
func GraphPath(slug string) string { return "/graph/" + slug + ".png" }

func parseServerIDs(s string) ([]int64, error) {
	if strings.TrimSpace(s) == "" {
		return nil, errors.New("--servers is required (comma-separated server ids)")
	}
	var ids []int64
	for _, p := range strings.Split(s, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid server id %q in --servers", p)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// graphObject names a graph definition as an audit object.
func graphObject(slug string) string { return "graph:" + slug }

// findGraph returns the definition with this slug, or store.ErrGraphNotFound.
func findGraph(ctx context.Context, st GraphStore, slug string) (store.Graph, error) {
	gs, err := st.ListGraphs(ctx)
	if err != nil {
		return store.Graph{}, err
	}
	for _, g := range gs {
		if g.Slug == slug {
			return g, nil
		}
	}
	return store.Graph{}, store.ErrGraphNotFound
}

func graphError(err error) error {
	switch {
	case errors.Is(err, store.ErrSlugExists):
		return errors.New("a graph with this slug already exists")
	case errors.Is(err, store.ErrGraphNotFound):
		return errors.New("no such graph")
	}
	return err
}

// RunGraph executes `ticktrace graph <args...>`. Changes are audited with au.
func RunGraph(ctx context.Context, st GraphStore, au Audit, args []string, out io.Writer) error {
	const usage = "usage: ticktrace graph <add --slug S --type T --servers 1,2 [--range 24h] [--title X] [--public] | list | remove <slug> | rename <slug> <new-slug>>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("graph add", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		slug := fs.String("slug", "", "URL slug, a-z 0-9 - (required)")
		typ := fs.String("type", "", "graph type: "+strings.Join(store.GraphTypes, "|")+" (required)")
		servers := fs.String("servers", "", "comma-separated server ids (required)")
		rng := fs.String("range", store.DefaultGraphRange, "default range: "+strings.Join(store.GraphRanges, "|"))
		title := fs.String("title", "", "title")
		public := fs.Bool("public", false, "serve at "+GraphPath("<slug>")+" without login")
		if err := fs.Parse(args[1:]); err != nil {
			return fmt.Errorf("graph add: %w", err)
		}
		if fs.NArg() != 0 {
			return errors.New(usage)
		}
		if *slug == "" || *typ == "" {
			return errors.New("graph add: --slug, --type and --servers are required")
		}
		ids, err := parseServerIDs(*servers)
		if err != nil {
			return fmt.Errorf("graph add: %w", err)
		}
		t, err := adminval.GraphTitle(*title, store.MaxGraphTitle)
		if err != nil {
			return fmt.Errorf("graph add: %w", err)
		}
		var g store.Graph
		err = au.run(ctx, "graph.create", "graph", func() (change, error) {
			var err error
			g, err = st.CreateGraph(ctx, store.GraphInput{Slug: *slug, Type: *typ, ServerIDs: ids, DefaultRange: *rng, Title: t, Public: *public})
			if err != nil {
				return change{}, err
			}
			return change{object: graphObject(g.Slug), before: map[string]any{}, after: graphAudit(g)}, nil
		})
		if err != nil {
			return fmt.Errorf("add graph: %w", graphError(err))
		}
		fmt.Fprintf(out, "added graph %s (id %d)\n", g.Slug, g.ID)
		return nil
	case "list":
		gs, err := st.ListGraphs(ctx)
		if err != nil {
			return fmt.Errorf("list graphs: %w", err)
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SLUG\tTYPE\tSERVERS\tRANGE\tPUBLIC\tTITLE\tURL")
		for _, g := range gs {
			ids := make([]string, len(g.ServerIDs))
			for i, id := range g.ServerIDs {
				ids[i] = strconv.FormatInt(id, 10)
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", g.Slug, g.Type, strings.Join(ids, ","), g.DefaultRange, yn(g.Public), g.Title, GraphPath(g.Slug))
		}
		return tw.Flush()
	case "remove":
		if len(args) != 2 {
			return errors.New(usage)
		}
		err := au.run(ctx, "graph.delete", graphObject(args[1]), func() (change, error) {
			before, err := findGraph(ctx, st, args[1])
			if err != nil {
				return change{}, err
			}
			if err := st.DeleteGraph(ctx, args[1]); err != nil {
				return change{}, err
			}
			return change{before: graphAudit(before), after: map[string]any{}}, nil
		})
		if err != nil {
			return fmt.Errorf("remove graph %s: %w", args[1], graphError(err))
		}
		fmt.Fprintf(out, "removed graph %s\n", args[1])
		return nil
	case "rename":
		if len(args) != 3 {
			return errors.New(usage)
		}
		var g store.Graph
		err := au.run(ctx, "graph.rename", graphObject(args[1]), func() (change, error) {
			before, err := findGraph(ctx, st, args[1])
			if err != nil {
				return change{}, err
			}
			if g, err = st.RenameGraph(ctx, args[1], args[2]); err != nil {
				return change{}, err
			}
			return change{before: graphAudit(before), after: graphAudit(g)}, nil
		})
		if err != nil {
			if errors.Is(err, store.ErrInvalidSlug) {
				return fmt.Errorf("rename graph: invalid slug %q", args[2])
			}
			return fmt.Errorf("rename graph %s: %w", args[1], graphError(err))
		}
		fmt.Fprintf(out, "renamed graph %s to %s (embeds of the old URL no longer work)\n", args[1], g.Slug)
		return nil
	default:
		return errors.New(usage)
	}
}
