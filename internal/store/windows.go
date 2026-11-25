package store

import "time"

// The window set of late data, continuous-aggregate refresh and retention.
// All values live here; migration 0006 creates the refresh policies with the
// same literal intervals (TestRefreshPoliciesMatchWindows checks that), and
// TestWindowInequalities checks the relations below.
//
//   - LateDataHorizon: the oldest data the service still writes. The
//     collector's buffer flush after a database outage writes rows up to about
//     18 h old, and the comparer heals (recomputes) epochs up to 24 h old.
//   - The 1 min aggregates refresh [now − 26 h, now − 1 min] every minute, so
//     every late row (≤ 24 h) lands inside a refresh window and is
//     materialised, with margin for a flush that takes a while.
//   - The 1 h aggregates are built on the 1 min aggregates and refresh
//     [now − 3 d, now − 1 h] every 30 min. 3 d exceeds 26 h + 1 h, so a 1 h
//     bucket is recomputed only after every 1 min bucket under it is final.
//   - Raw series keep at least 2 days (> 26 h): a 1 min refresh never runs
//     over dropped raw chunks, which would erase materialised buckets.
//   - The 1 min aggregates keep at least 7 days (> 3 d): a 1 h refresh never
//     runs over dropped 1 min chunks, which would rebuild 1 h buckets from
//     missing data and silently shorten the 1 h history.
const (
	LateDataHorizon = 24 * time.Hour

	Agg1mRefreshStart    = 26 * time.Hour
	Agg1mRefreshEnd      = time.Minute
	Agg1mRefreshSchedule = time.Minute

	Agg1hRefreshStart    = 3 * 24 * time.Hour
	Agg1hRefreshEnd      = time.Hour
	Agg1hRefreshSchedule = 30 * time.Minute

	// MinRawRetention is the shortest retention of every hypertable series.
	MinRawRetention = 2 * 24 * time.Hour
	// MinAggRetention is the shortest retention of agg_1m, and of agg_1h
	// when it is not forever.
	MinAggRetention = 7 * 24 * time.Hour
)
