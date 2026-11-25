package adminsvc

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/store"
)

func TestComparisonMode(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s := NewSettings(f)
	m, err := s.ComparisonMode(ctx)
	require.NoError(t, err)
	assert.Equal(t, "reference", m, "default")

	ch, err := s.SetComparisonMode(ctx, "ensemble")
	require.NoError(t, err)
	assert.Equal(t, "ensemble", f.settings[adminval.ComparisonModeKey])
	d, _ := ch.Diff()
	assert.Contains(t, d, "comparison_mode")
	m, _ = s.ComparisonMode(ctx)
	assert.Equal(t, "ensemble", m)

	_, err = s.SetComparisonMode(ctx, "median")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
}

func TestDashboardSettings(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s := NewSettings(f)
	v, err := s.Dashboard(ctx)
	require.NoError(t, err)
	assert.Equal(t, dashcfg.Defaults, v.Values)
	assert.Equal(t, dashcfg.Defaults, v.Defaults)
	assert.Equal(t, dashcfg.Keys, v.Keys)

	nv, ch, err := s.SetDashboard(ctx, map[string]string{dashcfg.KeySiteTitle: "  Lab ", dashcfg.KeyFacesEnabled: "analog", dashcfg.KeyDefaultFace: "analog"})
	require.NoError(t, err)
	assert.Equal(t, "Lab", nv.Values[dashcfg.KeySiteTitle])
	assert.Equal(t, "Lab", f.settings[dashcfg.KeySiteTitle])
	d, _ := ch.Diff()
	assert.Contains(t, d, dashcfg.KeySiteTitle)
	assert.NotContains(t, d, dashcfg.KeyLEDColor)

	_, _, err = s.SetDashboard(ctx, map[string]string{dashcfg.KeyDefaultFace: "led"})
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve, "default face not among the enabled faces")
	assert.Equal(t, "analog", f.settings[dashcfg.KeyDefaultFace], "nothing written on refusal")

	// An invalid stored value reads as the default.
	f.settings[dashcfg.KeyLEDColor] = "purple"
	v, _ = s.Dashboard(ctx)
	assert.Equal(t, "red", v.Values[dashcfg.KeyLEDColor])
}

func TestContentLinks(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	c := NewContent(f)
	a, ch, err := c.CreateLink(ctx, " Pool ", "HTTPS://www.ntppool.org/")
	require.NoError(t, err)
	assert.Equal(t, "Pool", a.Title)
	assert.Equal(t, "https://www.ntppool.org/", a.URL)
	d, _ := ch.Diff()
	assert.Contains(t, d, "title")

	_, _, err = c.CreateLink(ctx, "x", "javascript:alert(1)")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)

	b, _, _ := c.CreateLink(ctx, "B", "https://b.example/")
	u, ch, err := c.UpdateLink(ctx, a.ID, "Pool score", "https://www.ntppool.org/s")
	require.NoError(t, err)
	assert.Equal(t, "Pool score", u.Title)
	d, _ = ch.Diff()
	assert.Contains(t, d, "url")
	_, _, err = c.UpdateLink(ctx, 999, "x", "https://x/")
	require.ErrorIs(t, err, ErrNotFound)

	ch, err = c.ReorderLinks(ctx, []int64{b.ID, a.ID})
	require.NoError(t, err)
	ls, _ := c.Links(ctx)
	assert.Equal(t, b.ID, ls[0].ID)
	d, _ = ch.Diff()
	assert.Contains(t, d, "order")
	_, err = c.ReorderLinks(ctx, []int64{b.ID})
	require.ErrorAs(t, err, &ve)

	ch, err = c.DeleteLink(ctx, a.ID)
	require.NoError(t, err)
	d, _ = ch.Diff()
	assert.Contains(t, d, "title")
	_, err = c.DeleteLink(ctx, a.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestContentTexts(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	c := NewContent(f)
	x, _, err := c.CreateText(ctx, "  # Hello\n")
	require.NoError(t, err)
	assert.Equal(t, "# Hello", x.Markdown)
	_, _, err = c.CreateText(ctx, "   ")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
	y, _, _ := c.CreateText(ctx, "two")
	_, _, err = c.UpdateText(ctx, x.ID, "changed")
	require.NoError(t, err)
	_, err = c.ReorderTexts(ctx, []int64{y.ID, x.ID})
	require.NoError(t, err)
	ts, _ := c.Texts(ctx)
	assert.Equal(t, []int64{y.ID, x.ID}, []int64{ts[0].ID, ts[1].ID})
	assert.Equal(t, "changed", ts[1].Markdown)
	_, err = c.DeleteText(ctx, y.ID)
	require.NoError(t, err)
	_, _, err = c.UpdateText(ctx, y.ID, "x")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestRetentionShowAndSet(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	f.rows = 12345
	r := NewRetention(f)
	list, err := r.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, len(store.DefaultRetention))
	assert.Equal(t, "ntp_request", list[0].Series)
	assert.Equal(t, int64(7*86400), list[0].EffectiveS)
	assert.Equal(t, int64(2*86400), list[0].MinimumS)
	var audit RetentionView
	for _, v := range list {
		if v.Series == "audit_log" {
			audit = v
		}
	}
	assert.Equal(t, int64(90*86400), audit.MinimumS)
	for _, v := range list {
		if v.Series == "agg_1h" {
			assert.True(t, v.Forever)
		}
	}

	// Preview of a shortening: count, nothing applied.
	res, _, err := r.Set(ctx, "ntp_request", 3*24*time.Hour, true, false)
	require.NoError(t, err)
	assert.True(t, res.Shortening)
	require.NotNil(t, res.RowsUpTo)
	assert.Equal(t, int64(12345), *res.RowsUpTo)
	assert.False(t, res.Applied)
	assert.Empty(t, f.applied)

	// Shortening without confirm: refused with the preview.
	res, _, err = r.Set(ctx, "ntp_request", 3*24*time.Hour, false, false)
	require.ErrorIs(t, err, ErrConfirmRequired)
	assert.Equal(t, int64(12345), *res.RowsUpTo)
	assert.Empty(t, f.applied)

	// Confirmed: applied, audited.
	res, ch, err := r.Set(ctx, "ntp_request", 3*24*time.Hour, false, true)
	require.NoError(t, err)
	assert.True(t, res.Applied)
	assert.Equal(t, 3*24*time.Hour, f.applied[store.SeriesNTPRequest])
	d, _ := ch.Diff()
	assert.Contains(t, d, "ntp_request")

	// Lengthening needs no confirm.
	res, _, err = r.Set(ctx, "ntp_request", 30*24*time.Hour, false, false)
	require.NoError(t, err)
	assert.True(t, res.Applied)
	assert.Nil(t, res.RowsUpTo)

	// Floors.
	var ve *adminval.Error
	_, _, err = r.Set(ctx, "audit_log", 30*24*time.Hour, true, false)
	require.ErrorAs(t, err, &ve, "audit floor, even for a preview")
	_, _, err = r.Set(ctx, "ntp_sample", time.Hour, false, true)
	require.ErrorAs(t, err, &ve)
	_, _, err = r.Set(ctx, "nope", 30*24*time.Hour, false, true)
	require.ErrorAs(t, err, &ve)
}

// A refused retention is told to the administrator in plain words: the
// store's package prefix is not part of the message.
func TestRetentionRefusalWording(t *testing.T) {
	r := NewRetention(newFakeStore())
	_, _, err := r.Set(context.Background(), "ntp_sample", time.Minute, true, false)
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
	require.Equal(t, "retention", ve.Field)
	require.True(t, strings.HasPrefix(ve.Msg, "retention of ntp_sample must be at least 2 days"), ve.Msg)
	require.NotContains(t, ve.Msg, "store:")
}
