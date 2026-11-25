import { describe, expect, it } from 'vitest';
import { COPY_MESSAGE, GRAPH_SIZES, copyText, graphRange, graphUrl, imgSnippet, previewSrc, previewState, type GraphDef } from './gallery';

const def: GraphDef = { slug: 'lab-offset', title: 'Lab offset', type: 'offset', default_range: '7d', url: '/graph/lab-offset.png' };

describe('graphUrl', () => {
  it('builds an absolute URL with every parameter', () => {
    expect(graphUrl('https://time.example.org', def, { range: '24h', w: 800, h: 400, theme: 'dark' })).toBe(
      'https://time.example.org/graph/lab-offset.png?range=24h&w=800&h=400&theme=dark',
    );
  });

  it('uses the origin verbatim and the root-relative path of the definition', () => {
    expect(graphUrl('http://localhost:8080', def, { range: '1y', w: 1200, h: 600, theme: 'light' })).toBe(
      'http://localhost:8080/graph/lab-offset.png?range=1y&w=1200&h=600&theme=light',
    );
    expect(graphUrl('https://h.example', { ...def, url: '/graph/other.png' }, { range: '1h', w: 320, h: 200, theme: 'dark' })).toBe(
      'https://h.example/graph/other.png?range=1h&w=320&h=200&theme=dark',
    );
  });
});

describe('graphRange', () => {
  it("is the definition's default range until a range is chosen for all graphs", () => {
    expect(graphRange(def, null)).toBe('7d');
    expect(graphRange({ ...def, default_range: '1h' }, null)).toBe('1h');
    expect(graphRange(def, '24h')).toBe('24h');
    expect(graphRange({ ...def, default_range: '1y' }, '1h')).toBe('1h');
  });
});

describe('imgSnippet', () => {
  it('is a copy-paste img tag with size and alt text', () => {
    expect(imgSnippet('https://t.example', def, { range: '24h', w: 800, h: 400, theme: 'dark' })).toBe(
      '<img src="https://t.example/graph/lab-offset.png?range=24h&amp;w=800&amp;h=400&amp;theme=dark" width="800" height="400" alt="Lab offset">',
    );
  });

  it('escapes the title and falls back to the slug', () => {
    const s = imgSnippet('https://t.example', { ...def, title: 'A "b" <c> & d' }, { range: '1h', w: 320, h: 200, theme: 'light' });
    expect(s).toContain('alt="A &quot;b&quot; &lt;c&gt; &amp; d"');
    const t = imgSnippet('https://t.example', { ...def, title: '' }, { range: '1h', w: 320, h: 200, theme: 'light' });
    expect(t).toContain('alt="lab-offset"');
  });
});

describe('GRAPH_SIZES', () => {
  it('stays inside the server bounds (w 320-2000, h 200-1200) and starts with the default', () => {
    expect(GRAPH_SIZES[0]).toEqual({ w: 2000, h: 1200 });
    for (const s of GRAPH_SIZES) {
      expect(s.w).toBeGreaterThanOrEqual(320);
      expect(s.w).toBeLessThanOrEqual(2000);
      expect(s.h).toBeGreaterThanOrEqual(200);
      expect(s.h).toBeLessThanOrEqual(1200);
    }
  });
});

describe('preview state', () => {
  it('is loading until the current src loads or fails', () => {
    expect(previewState('a', undefined, undefined)).toBe('loading');
    expect(previewState('a', 'a', undefined)).toBe('ok');
    expect(previewState('b', 'a', undefined)).toBe('loading');
    expect(previewState('a', undefined, 'a')).toBe('error');
    expect(previewState('a', 'a', 'a')).toBe('error');
  });

  it('retries with a counter the server ignores', () => {
    expect(previewSrc('https://t/graph/x.png?range=1h', 0)).toBe('https://t/graph/x.png?range=1h');
    expect(previewSrc('https://t/graph/x.png?range=1h', 2)).toBe('https://t/graph/x.png?range=1h&retry=2');
  });
});

describe('copyText', () => {
  it('copies when the clipboard works', async () => {
    let got = '';
    expect(await copyText('x', { writeText: async (t: string) => void (got = t) })).toBe('copied');
    expect(got).toBe('x');
  });

  it('falls back to selecting without a clipboard or when writing is refused', async () => {
    expect(await copyText('x', undefined)).toBe('selected');
    expect(await copyText('x', { writeText: () => Promise.reject(new Error('denied')) })).toBe('selected');
    expect(COPY_MESSAGE.selected).toContain('Ctrl+C');
  });
});
