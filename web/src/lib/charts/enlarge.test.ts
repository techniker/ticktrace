import { describe, expect, it } from 'vitest';
import { isClick, nextEnlarged } from './enlarge';

describe('enlarge', () => {
  it('toggles', () => {
    expect(nextEnlarged(false, 'click')).toBe(true);
    expect(nextEnlarged(true, 'key')).toBe(false);
  });
  it('a drag is not a click', () => {
    expect(isClick([10, 10], [12, 11])).toBe(true);
    expect(isClick([10, 10], [60, 12])).toBe(false);
    expect(isClick(null, [1, 1])).toBe(true);
  });
});
