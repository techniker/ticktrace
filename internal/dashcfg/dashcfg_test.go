package dashcfg

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func getter(m map[string]string) func(string) (string, bool, error) {
	return func(k string) (string, bool, error) {
		v, ok := m[k]
		return v, ok, nil
	}
}

func TestValidateUpdateNormalizes(t *testing.T) {
	out, err := ValidateUpdate(map[string]string{KeySiteTitle: "  Lab  ", KeyFacesEnabled: "led, digital"}, getter(nil))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{KeySiteTitle: "Lab", KeyFacesEnabled: "digital,led"}, out)
}

func TestValidateUpdateRejectsUnknownAndInvalid(t *testing.T) {
	_, err := ValidateUpdate(map[string]string{"nope": "x"}, getter(nil))
	require.Error(t, err)
	_, err = ValidateUpdate(map[string]string{KeyBeepShortHz: "5"}, getter(nil))
	require.Error(t, err)
	_, err = ValidateUpdate(map[string]string{}, getter(nil))
	require.Error(t, err, "an empty update is refused")
}

func TestValidateUpdateDefaultFaceRule(t *testing.T) {
	// Default face digital (default) and faces reduced to analog: refused.
	_, err := ValidateUpdate(map[string]string{KeyFacesEnabled: "analog"}, getter(nil))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "default_face")
	// Both changed together, consistently: accepted.
	out, err := ValidateUpdate(map[string]string{KeyFacesEnabled: "analog", KeyDefaultFace: "analog"}, getter(nil))
	require.NoError(t, err)
	assert.Equal(t, "analog", out[KeyDefaultFace])
	// The stored faces are used when only the default face changes.
	_, err = ValidateUpdate(map[string]string{KeyDefaultFace: "led"}, getter(map[string]string{KeyFacesEnabled: "digital,analog"}))
	require.Error(t, err)
	_, err = ValidateUpdate(map[string]string{KeyDefaultFace: "analog"}, getter(map[string]string{KeyFacesEnabled: "digital,analog"}))
	require.NoError(t, err)
	// The stored default face is checked when only the faces change.
	_, err = ValidateUpdate(map[string]string{KeyFacesEnabled: "digital"}, getter(map[string]string{KeyDefaultFace: "led"}))
	require.Error(t, err)
}

func TestValidateUpdateStoreError(t *testing.T) {
	boom := errors.New("db down")
	_, err := ValidateUpdate(map[string]string{KeyDefaultFace: "analog"}, func(string) (string, bool, error) { return "", false, boom })
	require.ErrorIs(t, err, boom)
}

func TestShowAlarmsDefaultAndValidation(t *testing.T) {
	c, err := Load(getter(nil))
	require.NoError(t, err)
	assert.True(t, c.ShowAlarms, "alarms are shown by default")
	assert.Equal(t, "true", Defaults[KeyShowAlarms])

	out, err := ValidateUpdate(map[string]string{KeyShowAlarms: " FALSE "}, getter(nil))
	require.NoError(t, err)
	assert.Equal(t, "false", out[KeyShowAlarms], "stored canonically")
	_, err = ValidateUpdate(map[string]string{KeyShowAlarms: "maybe"}, getter(nil))
	require.Error(t, err)

	c, err = Load(getter(map[string]string{KeyShowAlarms: "false"}))
	require.NoError(t, err)
	assert.False(t, c.ShowAlarms)
	c, err = Load(getter(map[string]string{KeyShowAlarms: "bogus"}))
	require.NoError(t, err)
	assert.True(t, c.ShowAlarms, "an invalid stored value reads as the default")
}
