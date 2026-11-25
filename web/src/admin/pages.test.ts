import { describe, expect, it } from 'vitest';
import { findPage, pagePath, type AdminPage } from './pages';

const c = {} as AdminPage['component'];
const pages: AdminPage[] = [
  { path: '', title: 'Overview', component: c },
  { path: 'servers', title: 'Servers', component: c },
  { path: 'account', title: 'Account', component: c },
];

describe('findPage', () => {
  it('matches by the first segment and passes the rest on', () => {
    expect(findPage(pages, '')).toEqual({ page: pages[0], rest: [] });
    expect(findPage(pages, 'account')).toEqual({ page: pages[2], rest: [] });
    expect(findPage(pages, 'servers/12/snmp')).toEqual({ page: pages[1], rest: ['12', 'snmp'] });
  });

  it('is null for an unknown page', () => {
    expect(findPage(pages, 'nope')).toBeNull();
    expect(findPage(pages, 'accounts')).toBeNull();
  });
});

describe('pagePath', () => {
  it('builds the link of a page', () => {
    expect(pagePath('')).toBe('/admin');
    expect(pagePath('account')).toBe('/admin/account');
  });
});
