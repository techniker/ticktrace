import { describe, expect, it } from 'vitest';
import type { ServerInfo } from '../api';
import { groupName } from './delta';

const srv = (id: number, label: string, is_reference = false) => ({ id, label, is_reference }) as ServerInfo;
const servers = [srv(1, 'A'), srv(2, 'R', true), srv(3, 'Old')];

describe('groupName', () => {
  it('names a group against the current reference by the server alone', () => {
    expect(groupName(servers[0], 2, 'reference', 1, servers)).toBe('A');
  });
  it('marks groups of several references', () => {
    expect(groupName(servers[0], 2, 'reference', 2, servers)).toBe('A (vs R)');
    expect(groupName(servers[0], 3, 'reference', 2, servers)).toBe('A (vs Old)');
  });
  it('marks a single group against a former reference (the base own Δ)', () => {
    expect(groupName(servers[1], 3, 'reference', 1, servers)).toBe('R (vs Old)');
  });
  it('leaves ensemble groups unmarked', () => {
    expect(groupName(servers[1], null, 'ensemble', 1, servers)).toBe('R');
  });
  it('a non-public reference (null on both sides) is the current one', () => {
    const pub = [srv(1, 'A')];
    expect(groupName(pub[0], null, 'reference', 1, pub)).toBe('A');
  });
});
