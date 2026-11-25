// The visitor's theme choice: system (follow prefers-color-scheme), dark or
// light, kept per browser in localStorage. Storage may be missing or throw
// (privacy modes, blocked site data); the choice then lasts for the page
// only. A kiosk ?theme wins over the stored choice.

export type ThemeChoice = 'system' | 'dark' | 'light';
export const THEME_CHOICES: readonly ThemeChoice[] = ['system', 'dark', 'light'];
export const THEME_KEY = 'ticktrace.theme';

export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
  removeItem(key: string): void;
}

/** Reaching window.localStorage itself can throw, so storage is passed as a getter. */
export type StorageGetter = () => StorageLike | null | undefined;

export const browserStorage: StorageGetter = () => window.localStorage;

export function readChoice(storage: StorageGetter = browserStorage): ThemeChoice {
  try {
    const v = storage()?.getItem(THEME_KEY);
    return v === 'dark' || v === 'light' ? v : 'system';
  } catch {
    return 'system';
  }
}

/** Stores the choice (system clears it). False when storage is unavailable. */
export function writeChoice(storage: StorageGetter, choice: ThemeChoice): boolean {
  try {
    const s = storage();
    if (!s) return false;
    if (choice === 'system') s.removeItem(THEME_KEY);
    else s.setItem(THEME_KEY, choice);
    return true;
  } catch {
    return false;
  }
}

/** The theme to apply: a kiosk ?theme wins, else the stored choice. */
export function effectiveTheme(kiosk: 'dark' | 'light' | null, stored: ThemeChoice): ThemeChoice {
  return kiosk ?? stored;
}

interface RootLike {
  setAttribute(name: string, value: string): void;
  removeAttribute(name: string): void;
}

/** data-theme forces dark or light; without it theme.css follows the system. */
export function applyTheme(root: RootLike, choice: ThemeChoice): void {
  if (choice === 'system') root.removeAttribute('data-theme');
  else root.setAttribute('data-theme', choice);
}
