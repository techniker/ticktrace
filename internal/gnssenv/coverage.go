package gnssenv

import "sixtopia.net/ticktrace/internal/store"

// Coverage describes the observations of a window: how many times, the
// share from polls and from the unit's sky history, and the gaps between
// consecutive times longer than the gap threshold.
type Coverage struct {
	Observations int     `json:"observations"`
	PollShare    float64 `json:"poll_share"`
	HistoryShare float64 `json:"history_share"`
	Gaps         int     `json:"gaps"`
	LargestGapS  float64 `json:"largest_gap_s"`
	GapS         float64 `json:"gap_s"`
	FirstNs      int64   `json:"first_ns"`
	LastNs       int64   `json:"last_ns"`
}

// CoverageOf summarises observation times (oldest first). gapS is the
// spacing above which two consecutive times count as a gap.
func CoverageOf(times []store.GNSSObsTime, gapS float64) Coverage {
	c := Coverage{Observations: len(times)}
	if len(times) == 0 {
		return c
	}
	poll := 0
	for i, t := range times {
		if t.Poll {
			poll++
		}
		if i > 0 {
			d := float64(t.TNs-times[i-1].TNs) / 1e9
			if d > gapS {
				c.Gaps++
				c.GapS += d
				c.LargestGapS = max(c.LargestGapS, d)
			}
		}
	}
	c.PollShare = round2(float64(poll) / float64(len(times)))
	c.HistoryShare = round2(1 - c.PollShare)
	c.FirstNs, c.LastNs = times[0].TNs, times[len(times)-1].TNs
	return c
}
