import { describe, expect, it } from 'vitest';
import { isInternalNavigation, parseRoute } from './router';

describe('parseRoute', () => {
  it('matches the four routes', () => {
    expect(parseRoute('/')).toEqual({ name: 'dashboard' });
    expect(parseRoute('/compare')).toEqual({ name: 'compare' });
    expect(parseRoute('/server/42')).toEqual({ name: 'server', id: '42' });
    expect(parseRoute('/clock/analog')).toEqual({ name: 'clock', face: 'analog' });
    expect(parseRoute('/graphs')).toEqual({ name: 'graphs' });
  });

  it('short clock addresses open the kiosk face', () => {
    for (const f of ['analog', 'led', 'digital']) expect(parseRoute(`/${f}`)).toEqual({ name: 'clock', face: f });
    expect(parseRoute('/led/')).toEqual({ name: 'clock', face: 'led' });
    expect(parseRoute('/clock/x')).toEqual({ name: 'clock', face: 'x' });
    expect(parseRoute('/ledx')).toEqual({ name: 'notfound' });
  });

  it('ignores a trailing slash and decodes segments', () => {
    expect(parseRoute('/compare/')).toEqual({ name: 'compare' });
    expect(parseRoute('/server/a%20b')).toEqual({ name: 'server', id: 'a b' });
  });

  it('reports everything else as not found', () => {
    expect(parseRoute('/server')).toEqual({ name: 'notfound' });
    expect(parseRoute('/clock/digital/x')).toEqual({ name: 'notfound' });
    expect(parseRoute('/nope')).toEqual({ name: 'notfound' });
  });
});

describe('parseRoute for the admin area', () => {
  it('hands everything under /admin to the admin app with the rest of the path', () => {
    expect(parseRoute('/admin')).toEqual({ name: 'admin', path: '' });
    expect(parseRoute('/admin/')).toEqual({ name: 'admin', path: '' });
    expect(parseRoute('/admin/login')).toEqual({ name: 'admin', path: 'login' });
    expect(parseRoute('/admin/servers/12')).toEqual({ name: 'admin', path: 'servers/12' });
    expect(parseRoute('/admin/a%20b')).toEqual({ name: 'admin', path: 'a b' });
  });

  it('does not match other paths starting with the same letters, or malformed escapes', () => {
    expect(parseRoute('/administrator')).toEqual({ name: 'notfound' });
    expect(parseRoute('/admin/%E0%A4%A')).toEqual({ name: 'notfound' });
  });
});

describe('parseRoute with malformed escapes', () => {
  it('reports them as not found instead of throwing', () => {
    expect(parseRoute('/server/%E0%A4%A')).toEqual({ name: 'notfound' });
    expect(parseRoute('/clock/%')).toEqual({ name: 'notfound' });
  });
});

describe('isInternalNavigation', () => {
  const ev = { defaultPrevented: false, button: 0, metaKey: false, ctrlKey: false, shiftKey: false, altKey: false } as MouseEvent;
  const link = (pathname: string, origin = 'https://x.test') =>
    ({ target: '', origin, pathname, hasAttribute: () => false }) as unknown as HTMLAnchorElement;

  it('intercepts only the app routes', () => {
    expect(isInternalNavigation(ev, link('/compare'), 'https://x.test')).toBe(true);
    expect(isInternalNavigation(ev, link('/server/3'), 'https://x.test')).toBe(true);
    expect(isInternalNavigation(ev, link('/api/v1/servers'), 'https://x.test')).toBe(false);
    expect(isInternalNavigation(ev, link('/healthz'), 'https://x.test')).toBe(false);
    expect(isInternalNavigation(ev, link('/compare', 'https://other.test'), 'https://x.test')).toBe(false);
  });
});
