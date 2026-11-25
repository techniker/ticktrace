import { describe, expect, it } from 'vitest';
import {
  graphBody,
  graphForm,
  pickerKind,
  previewPath,
  selectServer,
  serverTags,
  typeHint,
  typeLabel,
  type Graph,
} from './graphs';
import type { Server } from './manage';

const graph: Graph = {
  id: 7,
  slug: 'lab-offset',
  type: 'offset',
  server_ids: [2, 5],
  default_range: '7d',
  title: 'Lab offset',
  public: true,
  created_at: '2026-11-24T12:00:00Z',
  url: '/graph/lab-offset.png',
  version: '0123456789abcdef',
};

const srv = (id: number, over: Partial<Server> = {}): Server =>
  ({ id, label: `S${id}`, host: `s${id}.example`, port: 123, reference: false, snmp: null, ...over }) as Server;

describe('graphForm and graphBody', () => {
  it('a new graph starts as a private offset graph over 24 h', () => {
    expect(graphForm(null)).toEqual({ slug: '', type: 'offset', serverIds: [], range: '24h', title: '', public: false });
  });

  it('a stored graph fills the form; the body carries every field but the slug', () => {
    const f = graphForm(graph);
    expect(f).toEqual({ slug: 'lab-offset', type: 'offset', serverIds: [2, 5], range: '7d', title: 'Lab offset', public: true });
    expect(graphBody(f, false)).toEqual({ type: 'offset', server_ids: [2, 5], default_range: '7d', title: 'Lab offset', public: true });
  });

  it('a create sends the slug, trimmed and as typed otherwise (the server judges it)', () => {
    const f = { ...graphForm(null), slug: ' Lab ', serverIds: [1] };
    expect(graphBody(f, true)).toEqual({ slug: 'Lab', type: 'offset', server_ids: [1], default_range: '24h', title: '', public: false });
  });

  it('the form does not share the stored id list', () => {
    const f = graphForm(graph);
    f.serverIds.push(9);
    expect(graph.server_ids).toEqual([2, 5]);
  });
});

describe('the server picker', () => {
  it('stability picks one server, every other type several', () => {
    expect(pickerKind('stability')).toBe('one');
    for (const t of ['offset', 'comparison', 'req_rate', 'refclock_offset', 'temperature', 'satellites']) expect(pickerKind(t)).toBe('many');
  });

  it('selecting keeps the order of selection for several, and replaces for one', () => {
    expect(selectServer('offset', [2], 5, true)).toEqual([2, 5]);
    expect(selectServer('offset', [2, 5], 2, false)).toEqual([5]);
    expect(selectServer('offset', [2], 2, true)).toEqual([2]);
    expect(selectServer('stability', [2], 5, true)).toEqual([5]);
    expect(selectServer('stability', [2], 2, false)).toEqual([]);
  });

  it('tags say what matters for the chosen type', () => {
    const plain = srv(1);
    const ref = srv(2, { reference: true });
    const withSnmp = srv(3, { snmp: { enabled: true } as Server['snmp'] });
    expect(serverTags('offset', plain)).toEqual([]);
    expect(serverTags('offset', ref)).toEqual([]);
    expect(serverTags('comparison', ref)).toEqual(['reference']);
    expect(serverTags('comparison', plain)).toEqual([]);
    expect(serverTags('temperature', plain)).toEqual(['no SNMP']);
    expect(serverTags('temperature', withSnmp)).toEqual([]);
    expect(serverTags('satellites', ref)).toEqual(['no SNMP']);
  });

  it('every type has a label and a hint about its servers', () => {
    for (const t of ['offset', 'comparison', 'req_rate', 'refclock_offset', 'temperature', 'satellites', 'stability']) {
      expect(typeLabel(t)).not.toBe(t);
      expect(typeHint(t).length).toBeGreaterThan(10);
    }
    expect(typeLabel('future_type')).toBe('future_type');
    expect(typeHint('comparison')).toContain('not the reference');
    expect(typeHint('stability')).toContain('exactly one server');
    expect(typeHint('temperature')).toContain('SNMP');
  });
});

describe('previewPath', () => {
  it('addresses the admin preview with theme, size and the version as cache key', () => {
    expect(previewPath(graph, 'light', 0)).toBe('/api/admin/graphs/lab-offset/preview.png?theme=light&w=800&h=400&v=0123456789abcdef');
    expect(previewPath(graph, 'dark', 2)).toBe('/api/admin/graphs/lab-offset/preview.png?theme=dark&w=800&h=400&v=0123456789abcdef-2');
  });
});
