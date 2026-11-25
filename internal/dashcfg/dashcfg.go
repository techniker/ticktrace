// Package dashcfg defines the public dashboard's settings:
// their keys, defaults, validation, and the typed view of the stored
// values. Defaults live here, in code; the settings table only holds
// overrides, written by `ticktrace setting set` (and later the admin UI).
package dashcfg

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // validate display_tz without depending on the host's zoneinfo
)

// Setting keys.
const (
	KeySiteTitle    = "site_title"
	KeyFacesEnabled = "faces_enabled"
	KeyDefaultFace  = "default_face"
	KeyAnalogMode   = "analog_mode"
	KeyLEDColor     = "led_color"
	KeyBeepShortHz  = "beep_short_hz"
	KeyBeepShortMs  = "beep_short_ms"
	KeyBeepLongHz   = "beep_long_hz"
	KeyBeepLongMs   = "beep_long_ms"
	KeyDisplayTZ    = "display_tz"
	// KeyShowAlarms: whether the public API serves a device's pending
	// alarms (true or false).
	KeyShowAlarms = "show_alarms_public"
)

// Faces are the clock faces, in display order.
var Faces = []string{"digital", "analog", "led"}

// Keys lists every dashboard setting key in display order.
var Keys = []string{
	KeySiteTitle, KeyFacesEnabled, KeyDefaultFace, KeyAnalogMode, KeyLEDColor,
	KeyBeepShortHz, KeyBeepShortMs, KeyBeepLongHz, KeyBeepLongMs, KeyDisplayTZ,
	KeyShowAlarms,
}

// Defaults are the values in force while a key is unset. display_tz "" means
// the visitor's browser timezone.
var Defaults = map[string]string{
	KeySiteTitle:    "TickTrace",
	KeyFacesEnabled: "digital,analog,led",
	KeyDefaultFace:  "digital",
	KeyAnalogMode:   "sweep",
	KeyLEDColor:     "red",
	KeyBeepShortHz:  "1000",
	KeyBeepShortMs:  "100",
	KeyBeepLongHz:   "1000",
	KeyBeepLongMs:   "500",
	KeyDisplayTZ:    "",
	KeyShowAlarms:   "true",
}

// Bounds of the beep parameters.
const (
	MinHz, MaxHz = 100, 10000
	MinMs, MaxMs = 10, 5000
	MaxTitleLen  = 80
)

// IsKey reports whether key is a dashboard setting.
func IsKey(key string) bool { _, ok := Defaults[key]; return ok }

// Normalize validates value for key and returns the canonical form to store.
// display_tz accepts "" or "browser" for the visitor's timezone (stored "").
func Normalize(key, value string) (string, error) {
	switch key {
	case KeySiteTitle:
		v := strings.TrimSpace(value)
		if v == "" || len([]rune(v)) > MaxTitleLen {
			return "", fmt.Errorf("%s must be 1 to %d characters", key, MaxTitleLen)
		}
		return v, nil
	case KeyFacesEnabled:
		parts := strings.Split(value, ",")
		seen := map[string]bool{}
		for _, p := range parts {
			p = strings.TrimSpace(p)
			if !slices.Contains(Faces, p) || seen[p] {
				return "", fmt.Errorf("%s: want a comma-separated list of distinct faces from %s", key, strings.Join(Faces, ", "))
			}
			seen[p] = true
		}
		var out []string
		for _, f := range Faces { // canonical order
			if seen[f] {
				out = append(out, f)
			}
		}
		return strings.Join(out, ","), nil
	case KeyDefaultFace:
		if !slices.Contains(Faces, value) {
			return "", fmt.Errorf("%s: want one of %s", key, strings.Join(Faces, ", "))
		}
		return value, nil
	case KeyAnalogMode:
		if value != "sweep" && value != "step" {
			return "", fmt.Errorf("%s: want sweep or step", key)
		}
		return value, nil
	case KeyLEDColor:
		if value != "red" && value != "amber" && value != "green" {
			return "", fmt.Errorf("%s: want red, amber or green", key)
		}
		return value, nil
	case KeyBeepShortHz, KeyBeepLongHz:
		return intIn(key, value, MinHz, MaxHz)
	case KeyBeepShortMs, KeyBeepLongMs:
		return intIn(key, value, MinMs, MaxMs)
	case KeyDisplayTZ:
		if value == "" || value == "browser" {
			return "", nil
		}
		if _, err := time.LoadLocation(value); err != nil || value == "Local" {
			return "", fmt.Errorf("%s: unknown IANA timezone %q (or use browser)", key, value)
		}
		return value, nil
	case KeyShowAlarms:
		b, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return "", fmt.Errorf("%s: want true or false", key)
		}
		return strconv.FormatBool(b), nil
	}
	return "", fmt.Errorf("unknown dashboard setting %q", key)
}

func intIn(key, value string, lo, hi int) (string, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < lo || n > hi {
		return "", fmt.Errorf("%s: want an integer from %d to %d", key, lo, hi)
	}
	return strconv.Itoa(n), nil
}

// Config is the typed, validated set of dashboard settings.
type Config struct {
	SiteTitle    string
	FacesEnabled []string
	DefaultFace  string
	AnalogMode   string
	LEDColor     string
	BeepShortHz  int
	BeepShortMs  int
	BeepLongHz   int
	BeepLongMs   int
	DisplayTZ    string // "" = visitor's browser timezone
	ShowAlarms   bool   // the public API serves devices' pending alarms
}

// Load builds a Config from get, which returns a stored value and whether it
// exists. A stored value that fails validation is ignored (the default
// applies), so a bad row can never break the dashboard. A default_face that
// is not among the enabled faces falls back to the first enabled face.
func Load(get func(key string) (string, bool, error)) (Config, error) {
	val := make(map[string]string, len(Keys))
	for _, k := range Keys {
		val[k] = Defaults[k]
		v, ok, err := get(k)
		if err != nil {
			return Config{}, err
		}
		if !ok {
			continue
		}
		if n, err := Normalize(k, v); err == nil {
			val[k] = n
		}
	}
	atoi := func(k string) int { n, _ := strconv.Atoi(val[k]); return n }
	c := Config{
		SiteTitle:    val[KeySiteTitle],
		FacesEnabled: strings.Split(val[KeyFacesEnabled], ","),
		DefaultFace:  val[KeyDefaultFace],
		AnalogMode:   val[KeyAnalogMode],
		LEDColor:     val[KeyLEDColor],
		BeepShortHz:  atoi(KeyBeepShortHz), BeepShortMs: atoi(KeyBeepShortMs),
		BeepLongHz: atoi(KeyBeepLongHz), BeepLongMs: atoi(KeyBeepLongMs),
		DisplayTZ:  val[KeyDisplayTZ],
		ShowAlarms: val[KeyShowAlarms] == "true",
	}
	if !slices.Contains(c.FacesEnabled, c.DefaultFace) {
		c.DefaultFace = c.FacesEnabled[0]
	}
	return c, nil
}

// ValidateUpdate validates a set of new values (key to value), returning
// their canonical forms. get reads the stored values. The update is checked
// as a whole against the stored values it leaves in place: default_face
// must be one of the enabled faces after the update, so faces_enabled and
// default_face can be changed together consistently. Every key must be a
// dashboard setting and at least one must be given.
func ValidateUpdate(updates map[string]string, get func(key string) (string, bool, error)) (map[string]string, error) {
	if len(updates) == 0 {
		return nil, fmt.Errorf("no dashboard setting given")
	}
	out := make(map[string]string, len(updates))
	for _, k := range Keys { // fixed order: the first error is deterministic
		v, ok := updates[k]
		if !ok {
			continue
		}
		n, err := Normalize(k, v)
		if err != nil {
			return nil, err
		}
		out[k] = n
	}
	for k := range updates {
		if !IsKey(k) {
			return nil, fmt.Errorf("unknown dashboard setting %q", k)
		}
	}
	_, faces := out[KeyFacesEnabled]
	_, def := out[KeyDefaultFace]
	if !faces && !def {
		return out, nil
	}
	// The effective values with the update in place. A stored value that
	// is invalid counts as its default, as in Load.
	effective := func(k string) (string, error) {
		if v, ok := out[k]; ok {
			return v, nil
		}
		v, ok, err := get(k)
		if err != nil {
			return "", fmt.Errorf("read %s: %w", k, err)
		}
		if ok {
			if n, err := Normalize(k, v); err == nil {
				return n, nil
			}
		}
		return Defaults[k], nil
	}
	f, err := effective(KeyFacesEnabled)
	if err != nil {
		return nil, err
	}
	d, err := effective(KeyDefaultFace)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(strings.Split(f, ","), d) {
		return nil, fmt.Errorf("default_face %q must be one of the enabled faces (%s); set faces_enabled and default_face consistently", d, f)
	}
	return out, nil
}
