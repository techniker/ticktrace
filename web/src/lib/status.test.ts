import { describe, expect, it } from 'vitest';
import { limitName, statusLabel, statusTone, toneShape } from './status';

describe('status labels', () => {
  it('every state has its exact text label', () => {
    expect(statusLabel('refused')).toBe('refused');
    expect(statusLabel('unreachable')).toBe('unreachable');
    expect(statusLabel('unsynchronized')).toBe('unsynchronized');
    expect(statusLabel('rate_limited')).toBe('rate-limited');
    expect(statusLabel('refclock_degraded')).toBe('refclock degraded');
    expect(statusLabel('outside_limit')).toBe('outside operator limit (policy)');
    expect(statusLabel('synchronized')).toBe('synchronized');
    expect(statusLabel('disabled')).toBe('disabled');
    expect(statusLabel(null)).toBe('no status yet');
  });

  it('colour tones follow the table', () => {
    for (const s of ['refused', 'unreachable', 'unsynchronized']) expect(statusTone(s)).toBe('bad');
    for (const s of ['rate_limited', 'refclock_degraded', 'outside_limit']) expect(statusTone(s)).toBe('warn');
    expect(statusTone('synchronized')).toBe('ok');
    expect(statusTone('disabled')).toBe('none');
    expect(statusTone(null)).toBe('none');
  });

  it('unknown states are shown verbatim, never as a known one', () => {
    expect(statusLabel('something_new')).toBe('something_new');
    expect(statusTone('something_new')).toBe('none');
  });

  it('limit names', () => {
    expect(limitName('offset', 'theta')).toBe('|θ|');
    expect(limitName('delta', 'delta_reference')).toBe('|Δ| vs reference server');
    expect(limitName('delta', 'delta_ensemble')).toBe('|Δ| vs ensemble median');
    expect(limitName('other', '')).toBe('other');
  });
});

describe('toneShape', () => {
  it('gives every tone its own swatch shape', () => {
    const shapes = (['ok', 'warn', 'bad', 'none'] as const).map(toneShape);
    expect(shapes).toEqual(['circle', 'triangle', 'diamond', 'square']);
  });
});
