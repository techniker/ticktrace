package meinberg

// CounterSample is one reading of the NTP request counter with the values
// needed to detect discontinuities. Uptime and StartedAt are optional.
type CounterSample struct {
	AtNs         int64
	Total        uint64
	Uptime       uint64 // subagent uptime in seconds
	HasUptime    bool
	StartedAt    uint64 // Unix time the device started counting
	HasStartedAt bool
}

// Rate is a request rate over the window ending at AtNs.
type Rate struct {
	AtNs      int64
	PerSecond float64
	WindowNs  int64
}

// Gap names why no rate could be computed; GapNone means a rate is valid.
type Gap string

const (
	GapNone     Gap = ""
	GapReboot   Gap = "reboot"
	GapRestart  Gap = "counter_restart"
	GapDecrease Gap = "decrease"
	GapClock    Gap = "nonmonotonic_time"
	GapTooShort Gap = "below_update_cadence"
)

// ComputeRate returns the request rate between two samples, or the zero Rate
// and a Gap at any discontinuity. It never returns a negative or estimated
// rate. Checks run in order: clock, reboot, counter restart, counter value,
// window length. The reboot and restart checks are skipped when either
// sample lacks the uptime or StartedAt value, since the change cannot be
// detected then. A lower counter is treated as a 64-bit wrap only when the
// previous value was in the top half of the range; otherwise it is a decrease.
// minWindowNs is the device's counter update cadence.
func ComputeRate(prev, cur CounterSample, minWindowNs int64) (Rate, Gap) {
	if cur.AtNs <= prev.AtNs {
		return Rate{}, GapClock
	}
	if prev.HasUptime && cur.HasUptime && cur.Uptime < prev.Uptime {
		return Rate{}, GapReboot
	}
	if prev.HasStartedAt && cur.HasStartedAt && cur.StartedAt != prev.StartedAt {
		return Rate{}, GapRestart
	}
	var delta uint64
	switch {
	case cur.Total >= prev.Total:
		delta = cur.Total - prev.Total
	case prev.Total >= 1<<63:
		// Wrapped: (2^64 - prev) + cur, evaluated without overflow.
		delta = cur.Total + (^prev.Total + 1)
	default:
		return Rate{}, GapDecrease
	}
	window := cur.AtNs - prev.AtNs
	if window < minWindowNs {
		return Rate{}, GapTooShort
	}
	return Rate{AtNs: cur.AtNs, PerSecond: float64(delta) / (float64(window) / 1e9), WindowNs: window}, GapNone
}

// SampleFromPoll extracts the counter sample from an LTNG poll. It returns
// false for other profiles (no request counter) or when the counter is absent.
func SampleFromPoll(p Poll) (CounterSample, bool) {
	if p.Profile != ProfileLTNG {
		return CounterSample{}, false
	}
	v := newView(p.Values)
	total := v.u64(OIDMbgLtNgNtpCCTotalRequests, "0")
	if total == nil {
		return CounterSample{}, false
	}
	s := CounterSample{AtNs: p.AtNs, Total: *total}
	if up := v.u64(OIDMbgLtNgSubagentTimeticks, "0"); up != nil {
		s.Uptime, s.HasUptime = *up, true
	}
	if st := v.u64(OIDMbgLtNgNtpCCStartedAt, "0"); st != nil {
		s.StartedAt, s.HasStartedAt = *st, true
	}
	return s, true
}
