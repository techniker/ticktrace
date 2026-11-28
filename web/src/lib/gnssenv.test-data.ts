// A signal environment response for the tests (gnss-env).
import type { GnssEnv } from './api';

export function gnssFixture(nowMs: number, over: Partial<GnssEnv> = {}): GnssEnv {
  const ns = (ms: number) => String(BigInt(ms) * 1_000_000n);
  const points = (f: (i: number) => number) =>
    Array.from({ length: 60 }, (_, i) => ({ t_ns: ns(nowMs - (60 - i) * 60_000), v: f(i) }));
  return {
    window: '1d',
    learning: { ready: true, need_days: 3, have_days: 9.4, baseline_days: 14, baseline_ns: ns(nowMs - 600_000) },
    current: {
      t_ns: ns(nowMs - 30_000),
      locked: 21,
      groups: [
        { group: 'L1', name: 'L1 (GPS, Galileo, SBAS, QZSS)', index_db: -8.2, sats: 11 },
        { group: 'G1', name: 'G1 (GLONASS)', index_db: -7.5, sats: 6 },
        { group: 'B1', name: 'B1 (BeiDou)', index_db: null, sats: 0 },
      ],
    },
    active_event: {
      id: 9, start_ns: ns(nowMs - 300_000), end_ns: null, last_ns: ns(nowMs - 30_000), open: true,
      title: 'Wideband interference suspected', summary: 'C/N0 fell 8.2 dB on all signals for 5 observations',
      scope: 'all signals', kind: 'wideband', worst_db: -8.2, groups: ['L1', 'G1'], locks_dropped: true, used_dropped: false, n_obs: 5,
    },
    events: [
      {
        id: 9, start_ns: ns(nowMs - 300_000), end_ns: null, last_ns: ns(nowMs - 30_000), open: true,
        title: 'Wideband interference suspected', summary: 'C/N0 fell 8.2 dB on all signals for 5 observations',
        scope: 'all signals', kind: 'wideband', worst_db: -8.2, groups: ['L1', 'G1'], locks_dropped: true, used_dropped: false, n_obs: 5,
      },
      ...Array.from({ length: 6 }, (_, i) => ({
        id: 8 - i, start_ns: ns(nowMs - (i + 2) * 3_600_000), end_ns: ns(nowMs - (i + 2) * 3_600_000 + 600_000), last_ns: ns(nowMs - (i + 2) * 3_600_000 + 540_000),
        open: false, title: 'Narrowband interference suspected (G1)', summary: 'C/N0 fell 6.5 dB on G1 for 4 observations',
        scope: 'G1', kind: 'narrowband' as const, worst_db: -6.5, groups: ['G1'], locks_dropped: false, used_dropped: false, n_obs: 4,
      })),
    ],
    hints: [
      { key: 'cn0_spread', title: 'C/N0 spread across satellites', status: 'no_indication', detail: 'interquartile range 6.5 dB over 17 satellites (indication below 2 dB with 6 or more)' },
      { key: 'elevation_cn0', title: 'C/N0 rising with elevation', status: 'indication', detail: 'rank correlation 0.05 now, 0.62 over the baseline' },
      { key: 'position_jump', title: 'Receiver position steady', status: 'unavailable', detail: 'no position data from the device' },
      { key: 'delta_step', title: 'Δ against the reference server steady', status: 'no_indication', detail: 'Δ moved 12 ns in the last 15 minutes; uncertainty 40 ns' },
    ],
    sky: {
      computed_ns: ns(nowMs - 600_000),
      cells: [
        { el_bin: 3, az_bin: 20, deficit_db: 12.5, n: 400, lock_ratio: 0.45, pr_res_rms: 30, class: 'obstruction', systems: ['GPS'] },
        { el_bin: 6, az_bin: 4, deficit_db: 5.1, n: 300, lock_ratio: 0.95, pr_res_rms: 55, class: 'multipath', systems: ['GALILEO', 'GPS'] },
        { el_bin: 10, az_bin: 30, deficit_db: 1.2, n: 500, lock_ratio: 1, pr_res_rms: 12, systems: ['GPS'] },
        { el_bin: 17, az_bin: 0, deficit_db: 0.2, n: 5, lock_ratio: 1, pr_res_rms: null, thin: true, systems: ['GPS'] },
      ],
      worst_cells: [
        { el_bin: 3, az_bin: 20, deficit_db: 12.5, n: 400, lock_ratio: 0.45, pr_res_rms: 30, class: 'obstruction', systems: ['GPS'] },
        { el_bin: 6, az_bin: 4, deficit_db: 5.1, n: 300, lock_ratio: 0.95, pr_res_rms: 55, class: 'multipath', systems: ['GALILEO', 'GPS'] },
      ],
      worst_sats: [{ system: 'GPS', sv: 14, median_db: -4.3, n: 820 }],
      coverage: { observations: 2650, poll_share: 0.54, history_share: 0.46, gaps: 1, largest_gap_s: 900, gap_s: 900, first_ns: 1, last_ns: 2 },
      repeatability: { value: 0.71, sats: 9 },
    },
    timeline: {
      bucket_s: 60,
      series: [
        { idx: 'l1', points: points((i) => (i > 54 ? -8 : (i % 5) * 0.2 - 0.4)) },
        { idx: 'g1', points: points((i) => (i > 54 ? -7.5 : -0.2)) },
      ],
    },
    thresholds: { open_db: -6, open_count: 3, close_db: -3, close_count: 3, min_elevation_deg: 15, min_group_sats: 4 },
    ...over,
  };
}
