# Servers and measurement

## Managing servers

```bash
docker compose exec ticktrace /ticktrace server add --host 192.0.2.10 --label "ntp1 LANTIME M400" --public --reference
docker compose exec ticktrace /ticktrace server add --host ntp2.example.org --label ntp2 --public
docker compose exec ticktrace /ticktrace server list
docker compose exec ticktrace /ticktrace server disable <id>
docker compose exec ticktrace /ticktrace server enable <id>
docker compose exec ticktrace /ticktrace server remove <id>
```

`server add --interval <s>` sets the measurement interval (default 64); the admin area can change it later.

### Measurement intervals

Allowed intervals are powers of two from 1 to 1024 s: 1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024. A kiss-o'-death RATE doubles the effective interval (up to 8192 s); the admin server page and `server list` show the effective interval.

**Etiquette.** Intervals below 16 s are only for servers you operate (for example your own LANTIME). 16 s is the shortest poll interval NTP itself defines (RFC 5905, MINPOLL = 4); the NTP pool asks clients not to "play tricks with burst or minpoll" (<https://www.ntppool.org/en/use.html>), and public servers answer clients that poll too often with a RATE kiss-o'-death (which TickTrace honours, RFC 8633 section 5.4) or block them. Keep public servers at 64 s or more. The API accepts every allowed interval (an operator decision); the admin form and the CLI print a warning below 16 s.

**How sub-epoch intervals work.** Scheduling stays on the 64 s epoch grid. A server with an interval I below 64 s is probed in every epoch at the grid times epoch start + n·I (64/I cycles per epoch), each with a start jitter of at most I/8 (500 ms at most). Its cycles run one after another, each starting on its slot or not at all: a slot that has already begun when the previous cycle ends is skipped, never run late, so consecutive cycles stay at least I minus the jitter apart. A cycle is a burst that fits its slot: 4 requests 2 s apart at 16 s and 32 s (as at 64 s and above), 3 requests at 8 s, one request at 4, 2 and 1 s. The reply timeout is 3/4 of the interval but at least 1.5 s, and never more than the 1.5 s of the full burst, so it is 1.5 s at every interval. At 1 s a server that takes longer than 1 s to answer therefore still delivers its sample; the late reply costs the next slot (that second has no cycle), and a server is only counted unreachable when it does not answer within 1.5 s. Every cycle and its sample are stored (`ntp_cycle.interval_s` records the interval in force). A kiss ends the server's slots for the epoch at once, and a back-off is never shortened by the grid of the next epoch. A RATE back-off can lift a server out of sub-epoch rates (1 s × 128 = 128 s).

**Comparison, status, statistics.** Comparisons and status stay per 64 s epoch. Per epoch and server the comparison uses the sample with the smallest delay δ among the samples whose burst centre lies in the epoch's 10 s common-view window (the NTP clock-filter choice: the minimum-delay sample has the smallest asymmetry bound u ≈ δ/2), and each comparison row records how many samples the epoch had (`samples` in the comparison API). Faster rates therefore sharpen Δ without breaking common view; the extra samples outside the window are stored and used by the offset series and statistics. The status evaluator also judges the epoch's minimum-delay sample, and a server's status counts as stale after 2 × max(interval, 64 s) + 64 s, since status is evaluated once per epoch. The dashboard cards show the latest sample (liveness), not the epoch's selection. The offset statistics of a server probed only at sub-epoch intervals within the window use its own interval as τ0 (see [Statistics](comparison-and-statistics.md#statistics)).

**Network and CPU.** Requests per second are about 1/I per server at 1–4 s. The global cap `TICKTRACE_MAX_PROBES_PER_SECOND` (default 50) bounds the total.

**Disk use per server** (raw tables, uncompressed, including indexes and about 10 % page overhead; measured row sizes: one `ntp_cycle` row about 0.15 kB, one `ntp_sample` row about 0.21 kB, one `ntp_request` row about 0.22 kB per request). Chunks older than 7 days are compressed, typically to a fraction of this; the aggregates and comparison rows (per epoch, independent of the interval) add little.

| Interval | Cycles per day | Requests per cycle | Raw rows per day | Raw size per day | 2 days (minimum raw retention) |
|---|---|---|---|---|---|
| 1 s | 86 400 | 1 | 259 200 | ~55 MB | ~110 MB |
| 2 s | 43 200 | 1 | 129 600 | ~28 MB | ~55 MB |
| 4 s | 21 600 | 1 | 64 800 | ~14 MB | ~28 MB |
| 8 s | 10 800 | 3 | 54 000 | ~12 MB | ~24 MB |
| 16 s | 5 400 | 4 | 32 400 | ~7 MB | ~15 MB |
| 32 s | 2 700 | 4 | 16 200 | ~3.7 MB | ~7 MB |
| 64 s | 1 350 | 4 | 8 100 | ~1.9 MB | ~3.7 MB |

The default raw retention (90 days) at 1 s is about 5 GB per server before compression; lower `retention.ntp_request` (the per-request diagnostics) first if that matters.

## Server status

Once per 64 s epoch, 30 s after the epoch start (after the comparer), the service evaluates every enabled server as of the completed epoch. A server's status is the most severe state that applies:

| State | Condition |
|---|---|
| `refused` | kiss-o'-death DENY or RSTR received (probing stops until the server is re-enabled) |
| `unreachable` | the latest attempted cycle gave no usable sample and no kiss-o'-death RATE (a RATE reply means the server answered) |
| `unsynchronized` | the latest sample has LI = 3 or stratum 16, or the device (SNMP) reports NTP state `notSynchronized` (MEINBERG-OS: `notSync`) or its primary refclock `notSynchronized` |
| `rate_limited` | kiss-o'-death RATE received: probing is backed off (also when the latest cycle ended in RATE without a sample) |
| `refclock_degraded` | a synchronized refclock whose substate is not a synchronized value (it ends in `Sync`, or is `mrsSyncE`; `notAvailable` means the clock type has no substate), or no refclock with usage `primary`. Pending device alarms are listed on the card but do not change the status: they are system-wide notifications (for example SyncMon alerts about other time sources), not the refclock's state |
| `outside_limit` | an operator limit is exceeded, proven including uncertainty (policy, not a protocol fault) |
| `synchronized` | none of the above |

A change of state or reason is stored as a `status_event` row stamped with the evaluation time; an unchanged status writes nothing. Disabled servers are not evaluated; their public status is `disabled`, with no "since" time. A server with no stored status and no attempted cycle in the last two probing intervals (plus one epoch), such as one just added, gets no status until its first cycle has run; the dashboard shows "no status yet" for it. A gap on the monitor's side is not a fact about the server: a server with a stored status but no cycle in its window (monitor outage, collector stall) keeps its state. The Δ checked against a sample is the comparison of that sample's own epoch; if it is missing, the offset limit uses θ. After a backward clock step, no change is written for a server until the clock passes its newest stored event. Device data counts only for a server with an SNMP target and when its latest snapshot is at most 3 poll intervals old; status is never judged from stale device data.

**Operator limits** are optional per server (`limit_offset_ns`, `limit_root_dist_ns`, `limit_delay_ns`, `limit_temp_c`, all empty by default; the admin UI sets them):

- **Offset:** applies to |Δ| of the configured comparison mode (latest epoch, with its u) when the server has a Δ value. Δ removes the monitor clock's own error, so a breach then points at the server, not at the monitor. Without a Δ value (the reference server itself, or a comparison gap) it applies to |θ| with u = the sample's uncertainty. The two are never both checked, and the status reports which one was used (`theta`, `delta_reference` or `delta_ensemble`). The limit is exceeded only when |v| − u > limit. A value with |v| − u ≤ limit < |v| + u is reported as within uncertainty of the limit, not as a breach.
- **Root distance** (root delay / 2 + root dispersion), **δ** and **device temperature** (whole °C) are compared directly (value > limit). The root distance is self-reported by the server, δ is measured directly, and the temperature is a device reading, so none of them carries an uncertainty of ours.
