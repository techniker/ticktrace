import { render } from 'svelte/server';
import { describe, expect, it } from 'vitest';
import {
  binLabels,
  cellPath,
  cellText,
  coverageText,
  deficitBin,
  deficitColour,
  eventDuration,
  hintTone,
  indexTone,
  learningText,
  repeatText,
  signedDB,
} from './gnssenv';
import { gnssFixture } from './gnssenv.test-data';
import { SEQUENTIAL } from './palette';
import SignalEnvView from './SignalEnvView.svelte';
import SkyMap from './SkyMap.svelte';

const NOW = Date.UTC(2026, 10, 28, 12, 0, 0);

describe('signal environment helpers', () => {
  it('bins the deficit into the sequential palette', () => {
    expect([-3, 0, 1.9, 2, 3.9, 4, 6.9, 7, 9.9, 10, 25].map(deficitBin)).toEqual([0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4]);
    expect(binLabels()).toEqual(['< 2', '2–4', '4–7', '7–10', '≥ 10']);
    expect(deficitColour(12, 'light')).toBe(SEQUENTIAL.light[4]);
    expect(deficitColour(0, 'dark')).toBe(SEQUENTIAL.dark[0]);
  });

  it('draws cells in the skyplot geometry: north up, east right, zenith in the centre', () => {
    // Horizon cell due north, az 0–10°: from the top of the outer ring clockwise.
    expect(cellPath({ el_bin: 0, az_bin: 0 }, 100, 120, 120)).toMatch(/^M120 20A100 100 0 0 1 137\.36 21\.52L/);
    // East: x grows.
    const east = cellPath({ el_bin: 0, az_bin: 9 }, 100, 120, 120);
    expect(east.startsWith('M220 120')).toBe(true);
    // The top bin (85–90°) is a wedge from the centre.
    expect(cellPath({ el_bin: 17, az_bin: 0 }, 100, 120, 120).startsWith('M120 120L')).toBe(true);
  });

  it('says what deviated, with the numbers', () => {
    const f = gnssFixture(NOW);
    expect(cellText(f.sky!.cells[0])).toBe(
      'elevation 15–20°, azimuth 200–210°, 12.5 dB below clear sky, 400 observations, 45 % locked, residual RMS 30 (raw), obstruction-like',
    );
    expect(cellText(f.sky!.cells[3])).toContain('too few observations to judge');
    expect(learningText({ ready: false, need_days: 3, have_days: 1.23, baseline_days: 14 })).toBe(
      "Learning this site's normal C/N0: needs 3 days of data; 1.2 days so far.",
    );
    expect(coverageText(f.sky!.coverage)).toBe(
      "2,650 observation times, 54 % from polls, 46 % from the unit's sky history; 1 gap, 15 min in total, longest 15 min.",
    );
    expect(coverageText({ ...f.sky!.coverage, history_share: 0, poll_share: 1, gaps: 0 })).toContain('all from polls (no sky history read); no gaps');
    expect(signedDB(-8.24)).toBe('−8.2 dB');
    expect(signedDB(0.4)).toBe('+0.4 dB');
    expect(signedDB(0.01)).toBe('0 dB');
    expect(indexTone(-6, f.thresholds)).toBe('warn');
    expect(indexTone(-2, f.thresholds)).toBe('ok');
    expect(indexTone(null, f.thresholds)).toBe('none');
    expect(hintTone(f.hints[1])).toBe('warn');
    expect(hintTone(f.hints[2])).toBe('none');
    expect(eventDuration(f.events[1], NOW)).toBe('10 min');
    expect(repeatText(null)).toContain('not enough');
    expect(repeatText({ value: 0.71, sats: 9 })).toContain('repeats with the satellite geometry');
  });
});

const html = (props: { env: ReturnType<typeof gnssFixture> }) => render(SignalEnvView, { props: { now: NOW, ...props } }).body;

describe('SignalEnvView', () => {
  it('shows the current index, the open event, the map, the timeline, events, hints and tables', () => {
    const h = html({ env: gnssFixture(NOW) });
    expect(h).toContain('data-testid="signal-env"');
    expect(h).toContain('not proof of interference');
    expect(h).toContain('data-testid="sigenv-active"');
    expect(h).toContain('Wideband interference suspected');
    expect(h).toContain('C/N0 fell 8.2 dB on all signals for 5 observations; locks dropped at the same time');
    expect(h).toMatch(/class="chip tone-warn[^"]*"[^>]*data-testid="sigenv-group-l1"/);
    expect(h).toContain('too few satellites');
    expect(h).toContain('data-testid="sky-map"');
    expect((h.match(/data-testid="sky-cell"/g) ?? []).length).toBe(4);
    expect(h).toContain('data-testid="sigenv-timeline"');
    expect(h).toContain('data-threshold="-6"');
    expect((h.match(/data-testid="sigenv-event"/g) ?? []).length).toBe(5);
    expect(h).toContain('Show all 7');
    expect((h.match(/data-testid="sigenv-hint"/g) ?? []).length).toBe(4);
    expect(h).toContain('data-status="indication"');
    expect(h).toContain('data-testid="sigenv-worst-cells"');
    expect(h).toContain('GPS 14');
    expect(h).toContain('data-testid="sigenv-coverage"');
    expect(h).toContain('Sidereal repeatability: 0.71');
  });

  it('shows the learning state while the baseline is not ready', () => {
    const env = gnssFixture(NOW, {
      learning: { ready: false, need_days: 3, have_days: 1.2, baseline_days: 14 },
      current: null,
      active_event: null,
      events: [],
      sky: null,
      timeline: { bucket_s: 60, series: [] },
    });
    const h = html({ env });
    expect(h).toContain('data-testid="sigenv-learning"');
    expect(h).toContain('needs 3 days of data; 1.2 days so far');
    expect(h).not.toContain('data-testid="sky-map"');
    expect(h).not.toContain('data-testid="sigenv-events"');
    expect(h).toContain('data-testid="sigenv-hints"');
  });

  it('says so when nothing happened', () => {
    const h = html({ env: gnssFixture(NOW, { active_event: null, events: [], timeline: { bucket_s: 600, series: [] } }) });
    expect(h).not.toContain('sigenv-active');
    expect(h).toContain('None: no frequency group stayed at or below -6 dB for 3 observations.');
    expect(h).toContain('data-testid="sigenv-timeline-empty"');
  });
});

describe('SkyMap', () => {
  it('outlines classified and thin cells and names the legend', () => {
    const h = render(SkyMap, { props: { cells: gnssFixture(NOW).sky!.cells } }).body;
    expect(h).toContain('data-class="obstruction"');
    expect(h).toContain('data-class="multipath"');
    expect(h).toContain('data-bin="-1"');
    expect(h).toContain('data-bin="4"');
    expect(h).toContain('3 of 4 sky cells judged');
    expect(h).toContain('≥ 10');
  });
});
