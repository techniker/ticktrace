import { describe, expect, it } from 'vitest';
import { sanitizeConfig } from './config';

describe('app config', () => {
  it('reads the monitor state', () => {
    expect(sanitizeConfig({ comparison_mode: 'ensemble', monitor: 'disabled' })).toEqual({
      comparison_mode: 'ensemble',
      monitor: 'disabled',
    });
    expect(sanitizeConfig({})?.monitor).toBe('enabled');
    expect(sanitizeConfig(null)).toBeNull();
  });
});
