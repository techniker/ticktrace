package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// ContentStore is the subset of the repository the link and text commands use.
type ContentStore interface {
	AddLink(ctx context.Context, title, url string) (int64, error)
	ListLinks(ctx context.Context) ([]store.Link, error)
	RemoveLink(ctx context.Context, id int64) error
	MoveLink(ctx context.Context, id int64, pos int) error
	AddText(ctx context.Context, markdown string) (int64, error)
	ListTexts(ctx context.Context) ([]store.Text, error)
	RemoveText(ctx context.Context, id int64) error
	MoveText(ctx context.Context, id int64, pos int) error
}

// normalizeLinkURL accepts only absolute http(s) URLs (adminval.LinkURL,
// shared with the admin API).
func normalizeLinkURL(raw string) (string, error) {
	u, err := adminval.LinkURL(raw)
	if err != nil {
		return "", fmt.Errorf("invalid URL %q: want an absolute http(s) URL", raw)
	}
	return u, nil
}

func parsePos(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || adminval.Position(n) != nil {
		return 0, fmt.Errorf("invalid position %q", s)
	}
	return n, nil
}

// RunLink executes `ticktrace link <args...>`. Changes are audited with au.
func RunLink(ctx context.Context, st ContentStore, au Audit, args []string, out io.Writer) error {
	const usage = "usage: ticktrace link <add <title> <url> | list | remove <id> | move <id> <position>>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "add":
		if len(args) != 3 {
			return errors.New(usage)
		}
		title, err := adminval.LinkTitle(args[1])
		if err != nil {
			return fmt.Errorf("link title: %w", err)
		}
		link, err := normalizeLinkURL(args[2])
		if err != nil {
			return err
		}
		var id int64
		err = au.run(ctx, "link.create", "link", func() (change, error) {
			var err error
			if id, err = st.AddLink(ctx, title, link); err != nil {
				return change{}, err
			}
			return change{object: objectID("link", id), before: map[string]any{},
				after: map[string]any{"title": title, "url": link}}, nil
		})
		if err != nil {
			return fmt.Errorf("add link: %w", err)
		}
		fmt.Fprintf(out, "added link %d\n", id)
		return nil
	case "list":
		ls, err := st.ListLinks(ctx)
		if err != nil {
			return fmt.Errorf("list links: %w", err)
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tPOS\tTITLE\tURL")
		for _, l := range ls {
			fmt.Fprintf(tw, "%d\t%d\t%s\t%s\n", l.ID, l.Position, l.Title, l.URL)
		}
		return tw.Flush()
	case "remove":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = au.run(ctx, "link.delete", objectID("link", id), func() (change, error) {
			var before map[string]any
			ls, err := st.ListLinks(ctx)
			if err != nil {
				return change{}, err
			}
			for _, l := range ls {
				if l.ID == id {
					before = map[string]any{"title": l.Title, "url": l.URL}
				}
			}
			if err := st.RemoveLink(ctx, id); err != nil {
				return change{}, err
			}
			return change{before: before, after: map[string]any{}}, nil
		})
		if err != nil {
			return fmt.Errorf("remove link %d: %w", id, err)
		}
		fmt.Fprintf(out, "removed link %d\n", id)
		return nil
	case "move":
		return move(ctx, au, args[1:], out, "link", usage, st.MoveLink, func() ([]int64, error) {
			ls, err := st.ListLinks(ctx)
			ids := make([]int64, len(ls))
			for i, l := range ls {
				ids[i] = l.ID
			}
			return ids, err
		})
	default:
		return errors.New(usage)
	}
}

// move moves one link or text and audits it as a reorder (link.reorder,
// text.reorder): the diff is the order of ids before and after.
func move(ctx context.Context, au Audit, args []string, out io.Writer, what, usage string,
	fn func(context.Context, int64, int) error, order func() ([]int64, error)) error {
	if len(args) != 2 {
		return errors.New(usage)
	}
	id, err := parseID(args[:1])
	if err != nil {
		return err
	}
	pos, err := parsePos(args[1])
	if err != nil {
		return err
	}
	err = au.run(ctx, what+".reorder", what+"s", func() (change, error) {
		before, err := order()
		if err != nil {
			return change{}, err
		}
		if err := fn(ctx, id, pos); err != nil {
			return change{}, err
		}
		after, err := order()
		if err != nil {
			return change{}, err
		}
		return change{before: map[string]any{"order": before}, after: map[string]any{"order": after}}, nil
	})
	if err != nil {
		return fmt.Errorf("move %s %d: %w", what, id, err)
	}
	fmt.Fprintf(out, "moved %s %d to position %d\n", what, id, pos)
	return nil
}

// RunText executes `ticktrace text <args...>`; `add` reads the Markdown from
// in. Changes are audited with au.
func RunText(ctx context.Context, st ContentStore, au Audit, args []string, in io.Reader, out io.Writer) error {
	const usage = "usage: ticktrace text <add (Markdown on stdin) | list | remove <id> | move <id> <position>>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "add":
		if len(args) != 1 {
			return errors.New(usage)
		}
		b, err := io.ReadAll(io.LimitReader(in, adminval.MaxTextBytes+1))
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
		if len(b) > adminval.MaxTextBytes {
			return fmt.Errorf("text exceeds %d bytes", adminval.MaxTextBytes)
		}
		if strings.TrimSpace(string(b)) == "" {
			return errors.New("no text on stdin")
		}
		md, err := adminval.Markdown(string(b))
		if err != nil {
			return err
		}
		var id int64
		err = au.run(ctx, "text.create", "text", func() (change, error) {
			var err error
			if id, err = st.AddText(ctx, md); err != nil {
				return change{}, err
			}
			return change{object: objectID("text", id), before: map[string]any{},
				after: map[string]any{"markdown": adminsvc.AuditText(md)}}, nil
		})
		if err != nil {
			return fmt.Errorf("add text: %w", err)
		}
		fmt.Fprintf(out, "added text %d\n", id)
		return nil
	case "list":
		ts, err := st.ListTexts(ctx)
		if err != nil {
			return fmt.Errorf("list texts: %w", err)
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tPOS\tTEXT")
		for _, t := range ts {
			first, _, _ := strings.Cut(t.Markdown, "\n")
			if r := []rune(first); len(r) > 60 {
				first = string(r[:60]) + "…"
			}
			fmt.Fprintf(tw, "%d\t%d\t%s\n", t.ID, t.Position, first)
		}
		return tw.Flush()
	case "remove":
		id, err := parseID(args[1:])
		if err != nil {
			return err
		}
		err = au.run(ctx, "text.delete", objectID("text", id), func() (change, error) {
			var before map[string]any
			ts, err := st.ListTexts(ctx)
			if err != nil {
				return change{}, err
			}
			for _, t := range ts {
				if t.ID == id {
					before = map[string]any{"markdown": adminsvc.AuditText(t.Markdown)}
				}
			}
			if err := st.RemoveText(ctx, id); err != nil {
				return change{}, err
			}
			return change{before: before, after: map[string]any{}}, nil
		})
		if err != nil {
			return fmt.Errorf("remove text %d: %w", id, err)
		}
		fmt.Fprintf(out, "removed text %d\n", id)
		return nil
	case "move":
		return move(ctx, au, args[1:], out, "text", usage, st.MoveText, func() ([]int64, error) {
			ts, err := st.ListTexts(ctx)
			ids := make([]int64, len(ts))
			for i, t := range ts {
				ids[i] = t.ID
			}
			return ids, err
		})
	default:
		return errors.New(usage)
	}
}
