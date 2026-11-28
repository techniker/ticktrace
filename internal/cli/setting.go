package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/gnssenv"
	"sixtopia.net/ticktrace/internal/store"
)

const (
	comparisonModeKey     = adminval.ComparisonModeKey
	defaultComparisonMode = adminval.DefaultComparisonMode
)

// SettingStore is the subset of the repository the setting command uses.
type SettingStore interface {
	Setting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
}

// RetentionStore is the subset of the repository the retention command uses.
type RetentionStore interface {
	RetentionSettings(ctx context.Context) (map[store.Series]store.RetentionSetting, error)
	RowsOlderThan(ctx context.Context, series store.Series, d time.Duration) (int64, error)
	SetRetention(ctx context.Context, series store.Series, d time.Duration) error
}

// retentionSeries lists every series in display order.
var retentionSeries = []store.Series{
	store.SeriesNTPRequest, store.SeriesNTPSample, store.SeriesNTPCycle,
	store.SeriesComparison, store.SeriesHostClock, store.SeriesSNMPPoll,
	store.SeriesSNMPMetric, store.SeriesSNMPState, store.SeriesNTPReqRate,
	store.SeriesDeviceAPIMetric, store.SeriesGNSSObs, store.SeriesAgg1m, store.SeriesAgg1h, store.SeriesAuditLog,
}

// RunSetting executes `ticktrace setting <args...>`: get or set
// comparison_mode and the public dashboard's settings (internal/dashcfg).
// Unset keys read as their defaults. Dashboard values are validated, and
// default_face and faces_enabled must stay consistent: the default face must
// be one of the enabled faces. A set is audited with au (comparison.set or
// dashboard.set, as in the admin area).
func RunSetting(ctx context.Context, st SettingStore, au Audit, args []string, out io.Writer) error {
	usage := "usage: ticktrace setting <get|set> <key> [value]\n  keys: comparison_mode (reference|ensemble), " +
		gnssenv.BaselineDaysKey + " (signal environment baseline window, " + strconv.Itoa(gnssenv.MinBaselineDays) + "-" +
		strconv.Itoa(gnssenv.MaxBaselineDays) + " days), " + strings.Join(dashcfg.Keys, ", ")
	if len(args) < 2 || (args[1] != comparisonModeKey && args[1] != gnssenv.BaselineDaysKey && !dashcfg.IsKey(args[1])) {
		return errors.New(usage)
	}
	key := args[1]
	switch args[0] {
	case "get":
		if len(args) != 2 {
			return errors.New(usage)
		}
		v, ok, err := st.Setting(ctx, key)
		if err != nil {
			return fmt.Errorf("read %s: %w", key, err)
		}
		if !ok || (v == "" && key == comparisonModeKey) {
			v = defaultSetting(key)
		}
		fmt.Fprintln(out, v)
		return nil
	case "set":
		if len(args) != 3 {
			return errors.New(usage)
		}
		v, err := normalizeSetting(ctx, st, key, args[2])
		if err != nil {
			return err
		}
		action, object := "dashboard.set", "settings:dashboard"
		switch key {
		case comparisonModeKey:
			action, object = "comparison.set", "settings:"+comparisonModeKey
		case gnssenv.BaselineDaysKey:
			action, object = "signal_env.set", "settings:"+gnssenv.BaselineDaysKey
		}
		err = au.run(ctx, action, object, func() (change, error) {
			old, ok, err := st.Setting(ctx, key)
			if err != nil {
				return change{}, err
			}
			if !ok || (old == "" && key == comparisonModeKey) {
				old = defaultSetting(key)
			}
			if err := st.SetSetting(ctx, key, v); err != nil {
				return change{}, err
			}
			return change{before: map[string]any{key: old}, after: map[string]any{key: v}}, nil
		})
		if err != nil {
			return fmt.Errorf("set %s: %w", key, err)
		}
		fmt.Fprintf(out, "%s set to %s\n", key, v)
		return nil
	default:
		return errors.New(usage)
	}
}

func defaultSetting(key string) string {
	if key == comparisonModeKey {
		return defaultComparisonMode
	}
	if key == gnssenv.BaselineDaysKey {
		return strconv.Itoa(gnssenv.DefaultBaselineDays)
	}
	return dashcfg.Defaults[key]
}

// normalizeSetting validates value for key and returns the value to store,
// with the admin API's rules (adminval, dashcfg.ValidateUpdate): default_face
// must stay one of the enabled faces.
func normalizeSetting(ctx context.Context, st SettingStore, key, value string) (string, error) {
	if key == comparisonModeKey {
		if adminval.ComparisonMode(value) != nil {
			return "", fmt.Errorf("invalid %s %q (want reference or ensemble)", key, value)
		}
		return value, nil
	}
	if key == gnssenv.BaselineDaysKey {
		d, err := gnssenv.ValidBaselineDays(value)
		if err != nil {
			return "", fmt.Errorf("invalid %s %q: %w", key, value, err)
		}
		return strconv.Itoa(d), nil
	}
	out, err := dashcfg.ValidateUpdate(map[string]string{key: value}, func(k string) (string, bool, error) {
		return st.Setting(ctx, k)
	})
	if err != nil {
		return "", err
	}
	return out[key], nil
}

// parseRetention parses a Go duration, "<int>d" days, or "forever" (zero).
func parseRetention(s string) (time.Duration, error) {
	d, err := adminval.ParseRetention(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (use e.g. 720h, 30d or forever)", s)
	}
	return d, nil
}

func fmtRetention(d time.Duration) string {
	if d == 0 {
		return "forever"
	}
	return d.String()
}

// RunRetention executes `ticktrace retention <args...>`. A change is audited
// with au (retention.set, as in the admin area).
func RunRetention(ctx context.Context, st RetentionStore, au Audit, args []string, out io.Writer) error {
	const usage = "usage: ticktrace retention <show | set <series> <duration|forever> [--yes]>"
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "show":
		cur, err := st.RetentionSettings(ctx)
		if err != nil {
			return fmt.Errorf("read retention: %w", err)
		}
		tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "SERIES\tCURRENT\tDEFAULT")
		for _, s := range retentionSeries {
			def := store.DefaultRetention[s]
			rs := cur[s]
			c := fmtRetention(rs.Effective)
			switch {
			case rs.Invalid != "":
				// The stored value is not in force; show what is.
				c = fmt.Sprintf("invalid (%s), using %s", rs.Raw, c)
			case rs.Effective != def:
				c += " (custom)"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", s, c, fmtRetention(def))
		}
		return tw.Flush()
	case "set":
		return retentionSet(ctx, st, au, args[1:], out, usage)
	default:
		return errors.New(usage)
	}
}

func retentionSet(ctx context.Context, st RetentionStore, au Audit, args []string, out io.Writer, usage string) error {
	yes := false
	var pos []string
	for _, a := range args {
		if a == "--yes" {
			yes = true
		} else {
			pos = append(pos, a)
		}
	}
	if len(pos) != 2 {
		return errors.New(usage)
	}
	series := store.Series(pos[0])
	if _, ok := store.DefaultRetention[series]; !ok {
		return fmt.Errorf("unknown series %q", pos[0])
	}
	d, err := parseRetention(pos[1])
	if err != nil {
		return err
	}
	settings, err := st.RetentionSettings(ctx)
	if err != nil {
		return fmt.Errorf("read retention: %w", err)
	}
	// Validate before any preview so a rejected value is never offered
	// (store.RetentionChange, shared with the admin API).
	_, shortening, err := store.RetentionChange(settings, series, d)
	if err != nil {
		return err
	}
	if shortening && !yes {
		n, err := st.RowsOlderThan(ctx, series, d)
		if err != nil {
			return fmt.Errorf("count rows: %w", err)
		}
		// Retention drops whole chunks, asynchronously: rows older than d
		// are deleted once their entire chunk is, hence "up to".
		fmt.Fprintf(out, "would delete up to %d rows older than %s from %s; re-run with --yes\n", n, pos[1], series)
		return fmt.Errorf("retention of %s not changed", series)
	}
	err = au.run(ctx, "retention.set", "retention:"+string(series), func() (change, error) {
		if err := st.SetRetention(ctx, series, d); err != nil {
			return change{}, err
		}
		return change{before: map[string]any{string(series): fmtRetention(settings[series].Effective)},
			after: map[string]any{string(series): fmtRetention(d)}}, nil
	})
	if err != nil {
		return fmt.Errorf("set retention of %s: %w", series, err)
	}
	fmt.Fprintf(out, "retention of %s set to %s\n", series, fmtRetention(d))
	return nil
}
