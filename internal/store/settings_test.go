package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSettingRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, err := s.pool.Exec(ctx, `TRUNCATE setting`)
	require.NoError(t, err)
	require.NoError(t, s.SetSetting(ctx, "comparison_mode", "ensemble"))
	v, ok, err := s.Setting(ctx, "comparison_mode")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "ensemble", v)
	require.NoError(t, s.SetSetting(ctx, "comparison_mode", "reference"))
	v, _, _ = s.Setting(ctx, "comparison_mode")
	require.Equal(t, "reference", v)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM setting WHERE updated_ns > 1700000000000000000`))
}

func TestSettingMissing(t *testing.T) {
	s := newTestStore(t)
	_, err := s.pool.Exec(context.Background(), `TRUNCATE setting`)
	require.NoError(t, err)
	v, ok, err := s.Setting(context.Background(), "nope")
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, "", v)
}
