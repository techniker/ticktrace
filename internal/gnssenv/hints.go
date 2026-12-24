package gnssenv

import (
	"fmt"
	"math"
	"sort"
)

// Spoofing hint thresholds (docs/meinberg.md, "Signal environment"). Each hint says
// "indication" or "no indication" with the numbers behind it; none of them,
// alone or together, shows that the receiver was spoofed.
const (
	// SpreadIQRMaxDB and SpreadMinSats: a spoofer transmits every signal
	// from one antenna at a similar power, so the C/N0 of the qualifying
	// satellites bunches up; indication when their interquartile range is
	// below 2 dB with at least 6 satellites (median over the recent
	// epochs).
	SpreadIQRMaxDB = 2.0
	SpreadMinSats  = 6
	// RhoNearZero and RhoBaselineMin: real signals get stronger with
	// elevation (antenna gain, shorter path); indication when the rank
	// correlation of elevation and C/N0 is at or below 0.1 while the
	// baseline's is at least 0.3.
	RhoNearZero    = 0.1
	RhoBaselineMin = 0.3
	// RhoMinSats is the number of qualifying satellites an epoch's rank
	// correlation needs.
	RhoMinSats = 6
	// PositionJumpM: indication when the receiver's latest position is more
	// than 50 m from its median over the window (a timing receiver at a
	// fixed site does not move).
	PositionJumpM = 50.0
	// DeltaStepFactor: indication when the median Δ of the last 15 minutes
	// differs from the median of the day before by more than 3 times its
	// uncertainty (the larger of the median u and the robust spread of
	// the day before).
	DeltaStepFactor = 3.0
	// HintEpochs is how many recent epochs the C/N0 hints look at.
	HintEpochs = 5
)

// Hint statuses.
const (
	HintNone        = "no_indication"
	HintIndication  = "indication"
	HintUnavailable = "unavailable"
)

// Hint is one spoofing hint.
type Hint struct {
	Key    string             `json:"key"`
	Title  string             `json:"title"`
	Status string             `json:"status"`
	Detail string             `json:"detail"`
	Values map[string]float64 `json:"values,omitempty"`
}

func qualifyingCN0(ep Epoch) (el, cn []float64) {
	for _, o := range ep.Obs {
		if Qualifies(o) {
			el = append(el, float64(o.El))
			cn = append(cn, float64(o.CN0))
		}
	}
	return el, cn
}

// IQR is the interquartile range of v (NaN for none).
func IQR(v []float64) float64 { return Quantile(v, 0.75) - Quantile(v, 0.25) }

// SpreadHint checks the C/N0 spread of the qualifying satellites over the
// recent epochs (oldest first).
func SpreadHint(recent []Epoch) Hint {
	h := Hint{Key: "cn0_spread", Title: "C/N0 spread across satellites"}
	var iqrs, ns []float64
	for _, ep := range lastN(recent, HintEpochs) {
		_, cn := qualifyingCN0(ep)
		if len(cn) >= SpreadMinSats {
			iqrs = append(iqrs, IQR(cn))
			ns = append(ns, float64(len(cn)))
		}
	}
	if len(iqrs) == 0 {
		h.Status = HintUnavailable
		h.Detail = fmt.Sprintf("fewer than %d qualifying satellites in the recent polls", SpreadMinSats)
		return h
	}
	iqr, n := round1(Median(iqrs)), math.Round(Median(ns))
	h.Values = map[string]float64{"iqr_db": iqr, "sats": n, "threshold_db": SpreadIQRMaxDB}
	h.Status = HintNone
	if iqr < SpreadIQRMaxDB {
		h.Status = HintIndication
	}
	h.Detail = fmt.Sprintf("interquartile range %s dB over %.0f satellites (indication below %s dB with %d or more)",
		fmtDB(iqr), n, fmtDB(SpreadIQRMaxDB), SpreadMinSats)
	return h
}

// EpochRho is the Spearman rank correlation of elevation and C/N0 of an
// epoch's qualifying satellites.
func EpochRho(ep Epoch) (float64, bool) {
	el, cn := qualifyingCN0(ep)
	if len(el) < RhoMinSats {
		return 0, false
	}
	return pearson(ranks(el), ranks(cn))
}

// MedianRho is the median rank correlation over epochs.
func MedianRho(eps []Epoch) (float64, bool) {
	var rs []float64
	for _, ep := range eps {
		if r, ok := EpochRho(ep); ok {
			rs = append(rs, r)
		}
	}
	if len(rs) == 0 {
		return 0, false
	}
	return round2(Median(rs)), true
}

// ElevationHint compares the recent elevation/C-N0 rank correlation with
// the baseline window's.
func ElevationHint(recent []Epoch, base *float64) Hint {
	h := Hint{Key: "elevation_cn0", Title: "C/N0 rising with elevation"}
	cur, ok := MedianRho(lastN(recent, HintEpochs))
	if !ok || base == nil {
		h.Status = HintUnavailable
		if !ok {
			h.Detail = fmt.Sprintf("fewer than %d qualifying satellites in the recent polls", RhoMinSats)
		} else {
			h.Detail = "no baseline correlation yet"
		}
		return h
	}
	h.Values = map[string]float64{"rho": cur, "rho_baseline": *base}
	h.Status = HintNone
	if cur <= RhoNearZero && *base >= RhoBaselineMin {
		h.Status = HintIndication
	}
	h.Detail = fmt.Sprintf("rank correlation %.2f now, %.2f over the baseline (indication at or below %.1f while the baseline is %.1f or more)",
		cur, *base, RhoNearZero, RhoBaselineMin)
	return h
}

// LatLon is one position.
type LatLon struct{ Lat, Lon float64 }

// distanceM is the great-circle distance in metres (haversine).
func distanceM(a, b LatLon) float64 {
	const r = 6371008.8
	la1, la2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dla, dlo := la2-la1, (b.Lon-a.Lon)*math.Pi/180
	h := math.Sin(dla/2)*math.Sin(dla/2) + math.Cos(la1)*math.Cos(la2)*math.Sin(dlo/2)*math.Sin(dlo/2)
	return 2 * r * math.Asin(math.Min(1, math.Sqrt(h)))
}

// PositionHint compares the latest position with the window's median.
// Only the distance is reported, never a coordinate.
func PositionHint(window []LatLon) Hint {
	h := Hint{Key: "position_jump", Title: "Receiver position steady"}
	if len(window) < 2 {
		h.Status = HintUnavailable
		h.Detail = "no position data from the device"
		return h
	}
	lat, lon := make([]float64, len(window)), make([]float64, len(window))
	for i, p := range window {
		lat[i], lon[i] = p.Lat, p.Lon
	}
	d := round1(distanceM(LatLon{Median(lat), Median(lon)}, window[len(window)-1]))
	h.Values = map[string]float64{"distance_m": d, "threshold_m": PositionJumpM}
	h.Status = HintNone
	if d > PositionJumpM {
		h.Status = HintIndication
	}
	h.Detail = fmt.Sprintf("latest position %s m from the window's median (indication above %.0f m)", fmtDB(d), PositionJumpM)
	return h
}

// DeltaPt is one comparison value: Δ and its uncertainty u (ns).
type DeltaPt struct{ DeltaNs, UNs float64 }

// DeltaHint looks for a step in Δ against the ensemble or reference: the
// last 15 minutes (recent) against the day before (before).
func DeltaHint(recent, before []DeltaPt, against string) Hint {
	h := Hint{Key: "delta_step", Title: "Δ against the " + against + " steady"}
	if len(recent) < 3 || len(before) < 10 {
		h.Status = HintUnavailable
		h.Detail = "not enough comparison data"
		return h
	}
	val := func(p []DeltaPt) []float64 {
		v := make([]float64, len(p))
		for i, x := range p {
			v[i] = x.DeltaNs
		}
		return v
	}
	var us []float64
	for _, p := range recent {
		if p.UNs > 0 {
			us = append(us, p.UNs)
		}
	}
	b := val(before)
	mb := Median(b)
	dev := make([]float64, len(b))
	for i, v := range b {
		dev[i] = math.Abs(v - mb)
	}
	unc := 1.4826 * Median(dev)
	if len(us) > 0 {
		unc = math.Max(unc, Median(us))
	}
	step := math.Abs(Median(val(recent)) - mb)
	h.Values = map[string]float64{"step_ns": math.Round(step), "uncertainty_ns": math.Round(unc)}
	h.Status = HintNone
	if unc > 0 && step > DeltaStepFactor*unc {
		h.Status = HintIndication
	}
	h.Detail = fmt.Sprintf("Δ moved %s in the last 15 minutes; uncertainty %s (indication above %.0f times the uncertainty)",
		fmtNs(step), fmtNs(unc), DeltaStepFactor)
	return h
}

func fmtNs(ns float64) string {
	a := math.Abs(ns)
	switch {
	case a >= 1e9:
		return fmt.Sprintf("%.3g s", ns/1e9)
	case a >= 1e6:
		return fmt.Sprintf("%.3g ms", ns/1e6)
	case a >= 1e3:
		return fmt.Sprintf("%.3g µs", ns/1e3)
	}
	return fmt.Sprintf("%.3g ns", ns)
}

func lastN(eps []Epoch, n int) []Epoch {
	if len(eps) > n {
		return eps[len(eps)-n:]
	}
	return eps
}

// ranks returns the fractional ranks of v (ties share their mean rank).
func ranks(v []float64) []float64 {
	idx := make([]int, len(v))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return v[idx[a]] < v[idx[b]] })
	r := make([]float64, len(v))
	for i := 0; i < len(idx); {
		j := i
		for j+1 < len(idx) && v[idx[j+1]] == v[idx[i]] {
			j++
		}
		mean := float64(i+j)/2 + 1
		for k := i; k <= j; k++ {
			r[idx[k]] = mean
		}
		i = j + 1
	}
	return r
}
