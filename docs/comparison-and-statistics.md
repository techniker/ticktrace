# Comparison, retention and statistics

## Comparison

For every epoch (64 s grid) TickTrace computes the offset of each server relative to another clock, in two modes. Both are always computed. The setting `comparison_mode` only chooses which one the public API returns when `mode` is not given.

- **reference** (default), label "reference server": common-view double difference, `Δ = θ_server − θ_reference`, with uncertainty `u_server + u_reference`. Both servers must have a sample whose burst centre lies in the same 10 s window of the epoch. If the reference has no sample, LI = 3 or a stratum outside 1-15, there is no value and the reason is `reference_unavailable`. There is never a fallback to another server.
- **ensemble**, label "ensemble median": `Δ = θ_server − median(θ)` over the healthy servers of the epoch. It needs at least 3 healthy servers, otherwise the reason is `ensemble_too_few`. For an even count the median is the mean of the two middle values; Δ itself is computed exactly and rounded half away from zero.

With a sub-epoch [measurement interval](servers.md#measurement-intervals) a server has several samples per epoch; the comparison uses the minimum-delay one inside the 10 s window and records the count.

A gap is a row with no value and a reason: `outside_window`, `unhealthy`, `overflow`, `duplicate_sample`, `no_sample` (a probe was attempted but produced nothing), `reference_unavailable`, `ensemble_too_few`.

**Common-view caveat.** A shared monitor clock error (drift, steps) is common to both θ values and cancels in Δ. Path asymmetry does not: when the servers are on different networks, the asymmetry differences remain in Δ. The API response for mode reference says so in its `note`.

```bash
docker compose exec ticktrace /ticktrace setting get comparison_mode
docker compose exec ticktrace /ticktrace setting set comparison_mode ensemble      # or: reference
```

Comparison aggregates are split per reference server. `GET .../comparison/agg` returns `{"mode", "label", "note" (mode reference only), "points"}`; each point has the bucket fields above and `ref_server_id` (the reference of mode reference buckets, shown only when that server is public, as on the raw endpoint; `null` for mode ensemble). After a reference change, the comparer recomputes recent epochs (the last 15 epochs, and older epochs of the last 24 h it heals) with the new reference, and aggregate buckets that contain rows of both references appear once per reference.

## Retention

```bash
t() { docker compose exec -T ticktrace /ticktrace "$@"; }
t retention show                             # series, current and default retention
t retention set ntp_request 3d               # preview: prints up to how many rows would be deleted, changes nothing, exits 1
t retention set ntp_request 3d --yes         # apply
t retention set agg_1h forever
```

Data series and their default retention: `ntp_request` (7 days), `ntp_sample`, `ntp_cycle`, `comparison`, `host_clock`, `snmp_poll`, `snmp_metric`, `snmp_state`, `ntp_req_rate` (90 days each), `agg_1m` (365 days), `agg_1h` (forever), `audit_log` (365 days, at least 90; the admin audit trail).

- **Durations** are written like `720h` or `1h30m`, or as whole days (`30d`). `forever` is accepted for `agg_1h` only.
- **Minimums:** 2 days for every raw series, 7 days for `agg_1m` (and for `agg_1h` when it is not forever), and `agg_1m` must keep at least as long as `ntp_sample`. The reasons are in the window set below; a value that breaks a rule is rejected with the reason.
- **Lengthening** a period applies at once. **Shortening** it prints "would delete up to N rows older than <duration> from <series>; re-run with --yes", changes nothing and exits 1; run it again with `--yes` to apply. Retention drops whole chunks, asynchronously, so the count is an upper bound and the rows go when their chunk does.
- **An invalid stored value** falls back to the default, with a warning in the log. `retention show` marks it as `invalid (<value>), using <fallback>`, and `retention set` can overwrite it (only the new value is validated).
- Chunks older than 7 days are compressed.

**Window set.** Data can arrive late: the collector's buffer flush after a database outage writes rows up to about 18 h old, and the comparer recomputes epochs up to 24 h old (the late-data horizon). The 1-minute aggregates refresh the last 26 h every minute, so late rows are aggregated too. The 1-hour aggregates are built from the 1-minute aggregates and refresh the last 3 days every 30 minutes. The retention minimums keep the source of every refresh window in place: raw data at least 2 days (more than 26 h), 1-minute aggregates at least 7 days (more than 3 days). Otherwise a refresh would rebuild buckets from deleted data and erase history.

Downsampled history lives in continuous aggregates of 1 minute and 1 hour. Each bucket has `n`, `min`, `max`, the mean (exact: stored sums, mean = sum/n rounded to 6 decimal places of a nanosecond) and the offset and delay of the minimum-delay sample.

## Statistics

`GET /api/v1/servers/{id}/stats?series=&stat=&from=&to=` returns the time and frequency stability of one server's series.

- **`series`:** `offset` (the server's own offset), `delta_reference` or `delta_ensemble` (the comparison Δ of the two modes), or `snmp_refclock_offset` (the device's internal refclock offset, needs an SNMP target, otherwise 404).
- **`stat`:** `oadev` (overlapping Allan deviation), `mdev` (modified Allan deviation), `tdev` (time deviation, seconds) or `mtie` (maximum time interval error, seconds).
- **`from`, `to`:** RFC 3339 times. The default is the last 24 h ending at the start of the current 64 s epoch, so repeated default requests share one cache entry. A `to` after the start of the current epoch is clamped to it (no data exists later); a window that lies entirely after it is rejected with `400`. The range is at most 3660 days.
- **Response:** the labels `series`, `stat`, `domain` (`monitor`, or `device_internal` for the SNMP series), `source` (`raw` or `agg_1h`), `tau0_s`, `tau0_original_s`, `decimated`, `n` (non-gap phase samples), `gaps`, `ci_level`, `approximate`, `interval_inferred`, `history_sparse`, `raw_capped`, `ref_server_id`, and `points`. Each point has `tau_s`, `value`, `terms` (valid terms), and `ci_lo`, `ci_hi`, `edf`, `alpha`, `alpha_raw`, `alpha_reused`, `alpha_clamped` (the CI fields are null when no interval is defined). `alpha` is the identified noise type used for the interval; `alpha_raw` is the identification before clamping to [-2, 2], `alpha_clamped` says it was clamped, and `alpha_reused` says it was taken from the previous τ because identification failed (fewer than 32 decimated points, or an undefined lag-1 autocorrelation). Short windows therefore reuse α at the larger τ.
- **`ci_level`** is exactly erf(1/√2) = 0.6826894921370859, the one-sigma interval.
- **Phase series.** Offsets and Δ are phase data in seconds on the 64 s epoch grid (per epoch the minimum-delay sample). A cycle without a value is a gap (NaN). Gaps are never interpolated. Exception: the offset series of a server probed only at a sub-epoch interval within the window is placed on that interval's grid (τ0 = 1 to 32 s, the real sampling interval; per grid cell the minimum-delay sample). If the window mixes sub-epoch intervals, τ0 is the longest and `tau0_original_s` the shortest. Δ exists once per epoch, so Δ series keep τ0 ≥ 64 s.

How the numbers are made:

1. **Gaps are skipped, not filled.** A term of a statistic that touches a gap is left out, and the statistic divides by the number of valid terms. For OADEV this is allantools `gradev`.
2. **τ points** are octaves (τ0·2^k). OADEV, MDEV and TDEV run to N/4 samples, MTIE to N/2. A τ with fewer than 10 valid terms is not returned.
3. **Confidence intervals on gapped data are approximate.** The degrees of freedom use the number of non-gap samples, and the noise type is identified on the pairs that are present. The response sets `approximate` whenever the series has a gap.
4. **Series source.** A window inside raw retention uses the raw epoch series (τ0 from 64 s). Other windows use the 1-hour aggregate (`source: agg_1h`, τ0 3600 s): per hour the value with the minimum delay (for the Δ series, the value with the minimum uncertainty). Inside raw retention, raw is used when raw data reaches back to the window start, or when no older aggregate exists (a young server). A window spanning more than 200 000 epochs (about 148 days), or for a sub-epoch offset series more than 200 000 slots of its shortest interval (about 2.3 days at 1 s, 4.6 days at 2 s), uses `agg_1h` even inside raw retention and is labelled `raw_capped: true`, so a raised retention cannot make one request read millions of raw points. The 1 min aggregates are not used because 60 s buckets on a 64 s grid leave periodic holes.
5. **Interval changes are decimated, not averaged.** If the probe interval multiplier changed inside the window, τ0 is the largest interval and the series keeps the grid points of the most populated residue class. `tau0_original_s` is the finest interval, `decimated` says they differ. The collector records each cycle's multiplier; for history from before that column existed the spacing is inferred and `interval_inferred` is true.
6. **SNMP refclock offset** (`snmp_refclock_offset`, LANTIME-NG devices) comes from the device's decimal-millisecond string, parsed exactly, and is placed on the target's poll interval in bins that start at the window start (first value per bin, empty bins are gaps). It is a separate domain (`device_internal`) and is not comparable with the monitor-measured series. History from before the poller stored the integer value is absent: `history_sparse` is true when no value lies shortly before the window start.

Notes:

- **Reference changes.** If the reference server changed inside the window, the Δ series uses the dominant reference only and reports it in `ref_server_id` (null when that server is not public).
- **Caching and load.** Results are cached until the server's latest sample, comparison or SNMP time changes; a window ending more than the late-data horizon in the past is final. Identical concurrent requests share one build and at most two builds run at once. A request that finds no free slot within 10 s gets `503` with `Retry-After: 5` (`statistics busy`). It does not occur in normal use.
- **`agg_1h` timing.** Each hourly value is placed at the start of its bucket, but the sample it comes from can lie anywhere in that hour, so its time is uncertain by up to 3600 s. With a frequency offset y this adds up to |y|·3600 s of phase noise per point, which dominates short-τ values of a series with a noticeable frequency offset. Read `agg_1h` values at short τ accordingly.
- **`agg_1h` and long probe intervals.** The hourly series always has τ0 = 3600 s. If a server's probe interval is longer than an hour, most hourly buckets are empty and show up as gaps.
- **Limits of interval inference.** `ntp_cycle` is kept as long as its retention allows. If it is shorter than the samples, τ0 for older windows is inferred from the sample spacing. With mixed multipliers and a reference back-off between 1 and the multiplier, a residue class can be only partly filled; the holes count as gaps. A Δ exists only in epochs where both sides were probed, so its spacing can be coarser than the server's own: for `delta_reference` the reference's recorded multipliers (its real spacing, RATE back-off included) count towards τ0 together with the server's; for `delta_ensemble` the spacing is not recorded and is taken from the most frequent spacing between the Δ epochs present (a power of two up to 128 epochs, ties to the smaller, never finer than the server's own multiplier); a mixed ensemble cadence therefore stays on the finer grid and its missing points count as gaps, and `interval_inferred` is always true for a raw ensemble series. The raw path is capped at 200 000 epochs per window (see Series source); a longer window uses `agg_1h` and sets `raw_capped`.
- **SNMP bins** start at the window start, so poll jitter can put two polls in one bin and leave the next bin empty.
- **SNMP poll-interval changes** inside the window are not handled: the target's current poll interval is used for the whole window. Older data polled on a finer grid then shares bins (only the first value per bin is kept), and data polled on a coarser grid shows up as gaps.
