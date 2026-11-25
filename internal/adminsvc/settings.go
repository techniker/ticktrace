package adminsvc

import (
	"context"
	"maps"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/dashcfg"
)

// SettingsStore is the repository subset the settings service uses.
type SettingsStore interface {
	Setting(ctx context.Context, key string) (string, bool, error)
	SetSetting(ctx context.Context, key, value string) error
	SetSettings(ctx context.Context, values map[string]string) error
}

// Settings manages the comparison mode and the dashboard settings.
type Settings struct{ st SettingsStore }

// NewSettings returns the settings service.
func NewSettings(st SettingsStore) *Settings { return &Settings{st: st} }

// ComparisonMode returns the comparison mode in force ("reference" by
// default, or "ensemble").
func (s *Settings) ComparisonMode(ctx context.Context) (string, error) {
	v, ok, err := s.st.Setting(ctx, adminval.ComparisonModeKey)
	if err != nil {
		return "", err
	}
	if !ok || adminval.ComparisonMode(v) != nil {
		return adminval.DefaultComparisonMode, nil
	}
	return v, nil
}

// SetComparisonMode stores the comparison mode.
func (s *Settings) SetComparisonMode(ctx context.Context, mode string) (Change, error) {
	if err := adminval.ComparisonMode(mode); err != nil {
		return Change{}, err
	}
	old, err := s.ComparisonMode(ctx)
	if err != nil {
		return Change{}, err
	}
	if err := s.st.SetSetting(ctx, adminval.ComparisonModeKey, mode); err != nil {
		return Change{}, err
	}
	key := adminval.ComparisonModeKey
	return Change{Before: map[string]any{key: old}, After: map[string]any{key: mode}}, nil
}

// DashboardView is the dashboard settings in force.
type DashboardView struct {
	Keys     []string          `json:"keys"`     // display order
	Values   map[string]string `json:"values"`   // in force (defaults for unset or invalid)
	Defaults map[string]string `json:"defaults"` // the built-in defaults
}

// Dashboard returns the dashboard settings in force. An unset or invalid
// stored value reads as its default, as on the public page; a default face
// that is not enabled reads as the first enabled face (dashcfg.Load).
func (s *Settings) Dashboard(ctx context.Context) (DashboardView, error) {
	cfg, err := dashcfg.Load(func(k string) (string, bool, error) { return s.st.Setting(ctx, k) })
	if err != nil {
		return DashboardView{}, err
	}
	vals := make(map[string]string, len(dashcfg.Keys))
	for _, k := range dashcfg.Keys {
		v, ok, err := s.st.Setting(ctx, k)
		if err != nil {
			return DashboardView{}, err
		}
		n, nerr := dashcfg.Normalize(k, v)
		if !ok || nerr != nil {
			n = dashcfg.Defaults[k]
		}
		vals[k] = n
	}
	vals[dashcfg.KeyDefaultFace] = cfg.DefaultFace
	return DashboardView{Keys: append([]string(nil), dashcfg.Keys...), Values: vals, Defaults: maps.Clone(dashcfg.Defaults)}, nil
}

// SetDashboard validates and stores several dashboard settings at once (all
// or none). The default face must be among the enabled faces after the
// update (dashcfg.ValidateUpdate).
func (s *Settings) SetDashboard(ctx context.Context, updates map[string]string) (DashboardView, Change, error) {
	var storeErr error
	norm, err := dashcfg.ValidateUpdate(updates, func(k string) (string, bool, error) {
		v, ok, err := s.st.Setting(ctx, k)
		if err != nil {
			storeErr = err
		}
		return v, ok, err
	})
	if err != nil {
		if storeErr != nil {
			return DashboardView{}, Change{}, err
		}
		return DashboardView{}, Change{}, adminval.Invalid("dashboard", "%s", err.Error())
	}
	before, err := s.Dashboard(ctx)
	if err != nil {
		return DashboardView{}, Change{}, err
	}
	if err := s.st.SetSettings(ctx, norm); err != nil {
		return DashboardView{}, Change{}, err
	}
	after, err := s.Dashboard(ctx)
	if err != nil {
		return DashboardView{}, Change{}, err
	}
	return after, Change{Before: toAny(before.Values), After: toAny(after.Values)}, nil
}

func toAny(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
