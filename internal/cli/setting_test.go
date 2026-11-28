package cli

import (
	"bytes"
	"context"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

type fakeSettings struct{ m map[string]string }

func (f *fakeSettings) Setting(_ context.Context, k string) (string, bool, error) {
	v, ok := f.m[k]
	return v, ok, nil
}
func (f *fakeSettings) SetSetting(_ context.Context, k, v string) error {
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[k] = v
	return nil
}

func TestSettingComparisonMode(t *testing.T) {
	f := &fakeSettings{}
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := RunSetting(context.Background(), f, testAudit(), args, &b)
		return strings.TrimSpace(b.String()), err
	}
	if out, err := run("get", "comparison_mode"); err != nil || out != "reference" {
		t.Fatalf("default: %q %v", out, err)
	}
	if _, err := run("set", "comparison_mode", "ensemble"); err != nil {
		t.Fatal(err)
	}
	if out, _ := run("get", "comparison_mode"); out != "ensemble" {
		t.Fatalf("got %q", out)
	}
	if _, err := run("set", "comparison_mode", "bogus"); err == nil {
		t.Fatal("bogus accepted")
	}
	if _, err := run("get", "other"); err == nil {
		t.Fatal("other key accepted")
	}
	if f.m["comparison_mode"] != "ensemble" {
		t.Fatal("rejected value changed state")
	}
}

func TestSettingDashboardKeys(t *testing.T) {
	f := &fakeSettings{}
	run := func(args ...string) (string, error) {
		var b bytes.Buffer
		err := RunSetting(context.Background(), f, testAudit(), args, &b)
		return strings.TrimSpace(b.String()), err
	}
	// Defaults read back for every key.
	for k, want := range map[string]string{
		"site_title": "TickTrace", "faces_enabled": "digital,analog,led", "default_face": "digital",
		"analog_mode": "sweep", "led_color": "red", "beep_short_hz": "1000", "beep_short_ms": "100",
		"beep_long_hz": "1000", "beep_long_ms": "500", "display_tz": "",
	} {
		got, err := run("get", k)
		require.NoError(t, err, k)
		assert.Equal(t, want, got, k)
	}
	for _, c := range [][]string{
		{"set", "site_title", "Lab clock"}, {"set", "analog_mode", "step"}, {"set", "led_color", "amber"},
		{"set", "beep_short_hz", "880"}, {"set", "beep_long_ms", "750"}, {"set", "display_tz", "Europe/Berlin"},
		{"set", "default_face", "led"}, {"set", "faces_enabled", "led, analog"},
	} {
		_, err := run(c...)
		require.NoError(t, err, c)
	}
	assert.Equal(t, "analog,led", f.m["faces_enabled"], "canonical order")
	assert.Equal(t, "Europe/Berlin", f.m["display_tz"])
	_, err := run("set", "display_tz", "browser")
	require.NoError(t, err)
	assert.Equal(t, "", f.m["display_tz"], "browser clears the fixed timezone")

	// Invalid values change nothing.
	before := len(f.m)
	for _, c := range [][]string{
		{"set", "site_title", ""}, {"set", "site_title", strings.Repeat("x", 81)},
		{"set", "analog_mode", "smooth"}, {"set", "led_color", "blue"},
		{"set", "beep_short_hz", "0"}, {"set", "beep_short_hz", "x"}, {"set", "beep_long_ms", "99999"},
		{"set", "display_tz", "Mars/Olympus"}, {"set", "display_tz", "Local"},
		{"set", "faces_enabled", "digital,digital"}, {"set", "faces_enabled", "laser"}, {"set", "faces_enabled", ""},
		{"set", "default_face", "digital"},     // disabled face (enabled: analog,led)
		{"set", "faces_enabled", "analog,led"}, // fine
		{"set", "faces_enabled", "digital"},    // would drop the default face led
		{"set", "default_face"}, {"get", "beep_short_hz", "extra"}, {"get", "nope"},
	} {
		_, err := run(c...)
		if c[1] == "faces_enabled" && c[2] == "analog,led" {
			assert.NoError(t, err)
			continue
		}
		assert.Error(t, err, c)
	}
	assert.Equal(t, before, len(f.m))
	assert.Equal(t, "led", f.m["default_face"])
	assert.Equal(t, "analog,led", f.m["faces_enabled"])
}

type fakeRetention struct {
	cur     map[store.Series]time.Duration
	invalid map[store.Series]string // raw stored values that are invalid
	rows    int64
	asked   []time.Duration
	setTo   map[store.Series]time.Duration
}

func newFakeRetention() *fakeRetention {
	c := map[store.Series]time.Duration{}
	for k, v := range store.DefaultRetention {
		c[k] = v
	}
	return &fakeRetention{cur: c, rows: 42, setTo: map[store.Series]time.Duration{}}
}
func (f *fakeRetention) RetentionSettings(context.Context) (map[store.Series]store.RetentionSetting, error) {
	out := map[store.Series]store.RetentionSetting{}
	for k, v := range f.cur {
		rs := store.RetentionSetting{Effective: v}
		if raw, bad := f.invalid[k]; bad {
			rs = store.RetentionSetting{Effective: store.DefaultRetention[k], Stored: true, Raw: raw, Invalid: "not a duration"}
		} else if v != store.DefaultRetention[k] {
			rs.Stored, rs.Raw = true, v.String()
		}
		out[k] = rs
	}
	return out, nil
}
func (f *fakeRetention) RowsOlderThan(_ context.Context, _ store.Series, d time.Duration) (int64, error) {
	f.asked = append(f.asked, d)
	return f.rows, nil
}
func (f *fakeRetention) SetRetention(_ context.Context, s store.Series, d time.Duration) error {
	f.setTo[s] = d
	f.cur[s] = d
	delete(f.invalid, s)
	return nil
}

func runRet(f *fakeRetention, args ...string) (string, error) {
	var b bytes.Buffer
	err := RunRetention(context.Background(), f, testAudit(), args, &b)
	return b.String(), err
}

func TestRetentionShortenNeedsYes(t *testing.T) {
	f := newFakeRetention()
	out, err := runRet(f, "set", "ntp_request", "2d")
	if err == nil {
		t.Fatal("want non-zero error")
	}
	want := "would delete up to 42 rows older than 2d from ntp_request; re-run with --yes"
	if !strings.Contains(out, want) {
		t.Fatalf("out %q", out)
	}
	if len(f.setTo) != 0 {
		t.Fatal("changed without --yes")
	}
	if len(f.asked) != 1 || f.asked[0] != 48*time.Hour {
		t.Fatalf("RowsOlderThan called with %v, want [48h]", f.asked)
	}
	if _, err := runRet(f, "set", "ntp_request", "2d", "--yes"); err != nil {
		t.Fatal(err)
	}
	if f.setTo[store.SeriesNTPRequest] != 48*time.Hour {
		t.Fatalf("got %v", f.setTo)
	}
}

func TestRetentionLengthenNoConfirm(t *testing.T) {
	f := newFakeRetention()
	if _, err := runRet(f, "set", "ntp_request", "9000h"); err != nil {
		t.Fatal(err)
	}
	if f.setTo[store.SeriesNTPRequest] != 9000*time.Hour {
		t.Fatalf("got %v", f.setTo)
	}
	if _, err := runRet(f, "set", "agg_1h", "forever"); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionForeverToFiniteIsShortening(t *testing.T) {
	f := newFakeRetention()
	if _, err := runRet(f, "set", "agg_1h", "400d"); err == nil || len(f.setTo) != 0 {
		t.Fatal("forever->finite must need --yes")
	}
}

func TestRetentionParse(t *testing.T) {
	ok := map[string]time.Duration{"30d": 720 * time.Hour, "720h": 720 * time.Hour, "forever": 0, "1h30m": 90 * time.Minute}
	for in, want := range ok {
		got, err := parseRetention(in)
		if err != nil || got != want {
			t.Errorf("%q: %v %v", in, got, err)
		}
	}
	for _, in := range []string{"", "0d", "-1d", "xd", "1.5d", "30", "-5h", "0s", "d"} {
		if _, err := parseRetention(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
	f := newFakeRetention()
	if _, err := runRet(f, "set", "ntp_request", "forever"); err == nil {
		t.Error("forever allowed for non-agg_1h")
	}
	if _, err := runRet(f, "set", "nope", "30d"); err == nil {
		t.Error("unknown series accepted")
	}
}

func TestRetentionShow(t *testing.T) {
	f := newFakeRetention()
	f.cur[store.SeriesNTPRequest] = 24 * time.Hour
	out, err := runRet(f, "show")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "forever") || strings.Count(out, "(custom)") != 1 {
		t.Fatalf("out %q", out)
	}
}

func TestRetentionEqualAndFlagOrder(t *testing.T) {
	f := newFakeRetention()
	cur := f.cur[store.SeriesNTPRequest]
	if _, err := runRet(f, "set", "ntp_request", cur.String()); err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 0 {
		t.Fatal("equal value must not preview")
	}
	if _, err := runRet(f, "set", "--yes", "ntp_request", "2d"); err != nil {
		t.Fatal(err)
	}
	if f.setTo[store.SeriesNTPRequest] != 48*time.Hour {
		t.Fatalf("got %v", f.setTo)
	}
}

func TestRetentionValidatesBeforePreview(t *testing.T) {
	f := newFakeRetention()
	for _, args := range [][]string{
		{"set", "ntp_request", "1h"},
		{"set", "agg_1m", "2d"}, // below ntp_sample default
		{"set", "ntp_request", "forever"},
	} {
		out, err := runRet(f, args...)
		if err == nil || strings.Contains(out, "would delete") {
			t.Errorf("%v: err=%v out=%q", args, err, out)
		}
	}
	if len(f.asked) != 0 {
		t.Fatalf("preview counted for invalid input: %v", f.asked)
	}
}

// An invalid stored value is shown with its effective fallback and
// can be overwritten; it does not lock the command.
func TestRetentionRepairInvalidStored(t *testing.T) {
	f := newFakeRetention()
	f.invalid = map[store.Series]string{store.SeriesNTPCycle: "garbage"}
	out, err := runRet(f, "show")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "invalid (garbage), using 2160h0m0s") {
		t.Fatalf("out %q", out)
	}
	// Another series can still be set.
	if _, err := runRet(f, "set", "snmp_poll", "100d"); err != nil {
		t.Fatal(err)
	}
	// The invalid one can be overwritten; lengthening the effective 90 days
	// needs no confirmation.
	if _, err := runRet(f, "set", "ntp_cycle", "120d"); err != nil {
		t.Fatal(err)
	}
	if f.setTo[store.SeriesNTPCycle] != 120*24*time.Hour {
		t.Fatalf("got %v", f.setTo)
	}
	out, _ = runRet(f, "show")
	if strings.Contains(out, "invalid") {
		t.Fatalf("out %q", out)
	}
}

// setting set is audited as comparison.set or dashboard.set with the old
// and new value; get is not.
func TestSettingAudit(t *testing.T) {
	ctx := context.Background()
	f := &fakeSettings{}
	au, rec := newTestAudit()
	require.NoError(t, RunSetting(ctx, f, au, []string{"set", "comparison_mode", "ensemble"}, &bytes.Buffer{}))
	row := requirePair(t, rec, "comparison.set", "settings:comparison_mode", "success")
	require.Equal(t, map[string]any{"comparison_mode": map[string]any{"from": "reference", "to": "ensemble"}}, normalize(t, row.Diff))

	require.NoError(t, RunSetting(ctx, f, au, []string{"set", "site_title", "Harbour Time"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "dashboard.set", "settings:dashboard", "success")
	require.Equal(t, map[string]any{"site_title": map[string]any{"from": "TickTrace", "to": "Harbour Time"}}, normalize(t, row.Diff))

	var out bytes.Buffer
	require.NoError(t, RunSetting(ctx, f, au, []string{"get", "gnss_baseline_days"}, &out))
	require.Equal(t, "14\n", out.String())
	require.NoError(t, RunSetting(ctx, f, au, []string{"set", "gnss_baseline_days", " 7"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "signal_env.set", "settings:gnss_baseline_days", "success")
	require.Equal(t, map[string]any{"gnss_baseline_days": map[string]any{"from": "14", "to": "7"}}, normalize(t, row.Diff))

	n := len(rec.rows)
	require.NoError(t, RunSetting(ctx, f, au, []string{"get", "site_title"}, &bytes.Buffer{}))
	require.Error(t, RunSetting(ctx, f, au, []string{"set", "comparison_mode", "bogus"}, &bytes.Buffer{}))
	require.Error(t, RunSetting(ctx, f, au, []string{"set", "gnss_baseline_days", "2"}, &bytes.Buffer{}))
	require.Error(t, RunSetting(ctx, f, au, []string{"set", "gnss_baseline_days", "31"}, &bytes.Buffer{}))
	require.Len(t, rec.rows, n, "get and refused input write nothing")
}

func TestRetentionAudit(t *testing.T) {
	f := newFakeRetention()
	au, rec := newTestAudit()
	require.NoError(t, RunRetention(context.Background(), f, au, []string{"set", "agg_1m", "400d"}, &bytes.Buffer{}))
	row := requirePair(t, rec, "retention.set", "retention:agg_1m", "success")
	require.Equal(t, map[string]any{"agg_1m": map[string]any{"from": "8760h0m0s", "to": "9600h0m0s"}}, normalize(t, row.Diff))
}
