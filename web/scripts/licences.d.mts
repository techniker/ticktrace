import type { Plugin } from 'vite';

export function packageOf(id: string): { name: string; dir: string } | null;
export function thirdPartyLicences(): Plugin;
