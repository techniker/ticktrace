// A device API response as the public endpoint serves it (synthetic values
// shaped like a microSync; no real identifiers or position).
import type { DeviceApi } from './api';

export function apiFixture(nowMs: number, over: Partial<DeviceApi['snapshot']> = {}): DeviceApi {
  return {
    t_ns: (BigInt(nowMs - 20_000) * 1_000_000n).toString(),
    age_s: 20,
    poll_interval_s: 60,
    stale: false,
    snapshot: {
      module: 'clk1',
      receiver: {
        model: 'GNS183',
        operation_mode: 'NORMAL OPERATION',
        clock_state: 'LOCKED',
        clock_state_details: ['Clock synchronized', 'Antenna connected', 'Oscillator warmed up'],
        estimated_quality: '100 ns',
        estimated_quality_ns: 100,
        master_ref: 'GNSS1 (CLK1)',
        holdover_state: 'Not in holdover',
        oscillator: { type: 'OCXO HQ', warmed_up: true, dac_fine: 584, dac_calibration: -51 },
        satellites: {
          total_in_view: 33,
          total_used: 21,
          systems: [
            { type: 'GALILEO', in_view: 12, used: 7, used_ids: [3, 8, 13] },
            { type: 'GPS', in_view: 11, used: 6, used_ids: [1, 2, 8, 10, 27, 32] },
            { type: 'BEIDOU', in_view: 0, used: 0, used_ids: [] },
            { type: 'GLONASS', in_view: 10, used: 8, used_ids: [5, 6] },
          ],
        },
      },
      antenna: {
        status: 'OK',
        connected: true,
        short_circuit: false,
        details: [
          {
            status: 'OK',
            temp_c: 1.5,
            supply_voltage_v: 4.324,
            supply_current_ma: 28.52,
            delays: ['22 ns', '28 ns'],
            gains_db: [37, 37],
            center_frequency: '1207.50/1575.42 MHz',
            software_revision: '1.07',
          },
        ],
      },
      system: {
        model: 'microSync TRX200',
        cpu_pct: 8.74,
        ram_pct: 41.3,
        ram_size_mb: 1005,
        load: [0.39, 0.33, 0.24],
        uptime_s: 93780,
        power_supplies: [
          { index: 0, state: 'Power OK' },
          { index: 1, state: 'Power OK' },
        ],
        psu_failed: 0,
      },
      skyplot: {
        satellites: [
          { system: 'GPS', sv: 1, azimuth_deg: 285, elevation_deg: 61, cn0_dbhz: 35, locked: true },
          { system: 'GPS', sv: 2, azimuth_deg: 10, elevation_deg: 88, cn0_dbhz: 48, locked: true },
          { system: 'GALILEO', sv: 13, azimuth_deg: 120, elevation_deg: 20, cn0_dbhz: 18, locked: false },
        ],
      },
      ...over,
    },
  };
}
