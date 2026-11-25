import { describe, expect, it } from 'vitest';
import { sanitizeDashboard } from './dashboard';

describe('dashboard content', () => {
  it('keeps links with an http(s) URL and texts with HTML', () => {
    const c = sanitizeDashboard({
      links: [
        { title: 'A', url: 'https://a.example/' },
        { title: 'B', url: 'javascript:alert(1)' },
        { title: '', url: 'https://c.example/' },
        { title: 'D', url: 'http://d.example/' },
        'junk',
      ],
      texts: [{ html: '<p>x</p>' }, { html: 5 }, {}],
    });
    expect(c.links).toEqual([
      { title: 'A', url: 'https://a.example/' },
      { title: 'D', url: 'http://d.example/' },
    ]);
    expect(c.texts).toEqual([{ html: '<p>x</p>' }]);
  });

  it('missing or malformed content is empty', () => {
    expect(sanitizeDashboard(null).links).toEqual([]);
    expect(sanitizeDashboard({ links: {}, texts: 'x' }).texts).toEqual([]);
  });
});
