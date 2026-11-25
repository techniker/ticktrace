import { describe, expect, it } from 'vitest';
import { THEME_KEY, applyTheme, effectiveTheme, readChoice, writeChoice, type StorageLike } from './theme';

function memory(init: Record<string, string> = {}): StorageLike & { data: Record<string, string> } {
  const data = { ...init };
  return {
    data,
    getItem: (k) => (k in data ? data[k] : null),
    setItem: (k, v) => void (data[k] = v),
    removeItem: (k) => void delete data[k],
  };
}
const throwing: StorageLike = {
  getItem() {
    throw new Error('SecurityError');
  },
  setItem() {
    throw new Error('QuotaExceededError');
  },
  removeItem() {
    throw new Error('SecurityError');
  },
};

function fakeRoot() {
  const attrs: Record<string, string> = {};
  return {
    attrs,
    setAttribute: (k: string, v: string) => void (attrs[k] = v),
    removeAttribute: (k: string) => void delete attrs[k],
  };
}

describe('theme choice persistence', () => {
  it('defaults to system with nothing stored or an unknown value', () => {
    expect(readChoice(() => memory())).toBe('system');
    expect(readChoice(() => memory({ [THEME_KEY]: 'blue' }))).toBe('system');
  });

  it('round-trips dark and light; system clears the key', () => {
    const s = memory();
    expect(writeChoice(() => s, 'light')).toBe(true);
    expect(readChoice(() => s)).toBe('light');
    writeChoice(() => s, 'dark');
    expect(readChoice(() => s)).toBe('dark');
    writeChoice(() => s, 'system');
    expect(s.data).toEqual({});
    expect(readChoice(() => s)).toBe('system');
  });

  it('works when storage throws, or when even reaching it throws', () => {
    expect(readChoice(() => throwing)).toBe('system');
    expect(writeChoice(() => throwing, 'dark')).toBe(false);
    const denied = () => {
      throw new Error('SecurityError: localStorage denied');
    };
    expect(readChoice(denied)).toBe('system');
    expect(writeChoice(denied, 'light')).toBe(false);
    expect(readChoice(() => null)).toBe('system');
  });
});

describe('effectiveTheme', () => {
  it('kiosk ?theme wins over the stored choice', () => {
    expect(effectiveTheme('dark', 'light')).toBe('dark');
    expect(effectiveTheme('light', 'dark')).toBe('light');
    expect(effectiveTheme('light', 'system')).toBe('light');
  });

  it('without a kiosk theme the stored choice applies', () => {
    expect(effectiveTheme(null, 'light')).toBe('light');
    expect(effectiveTheme(null, 'dark')).toBe('dark');
    expect(effectiveTheme(null, 'system')).toBe('system');
  });
});

describe('applyTheme', () => {
  it('sets data-theme for dark and light and removes it for system', () => {
    const r = fakeRoot();
    applyTheme(r, 'light');
    expect(r.attrs['data-theme']).toBe('light');
    applyTheme(r, 'dark');
    expect(r.attrs['data-theme']).toBe('dark');
    applyTheme(r, 'system');
    expect(r.attrs).toEqual({});
  });
});
