// The admin pages behind the login. To add one: write the component under
// pages/, import it in registry.ts and add an entry there. It then gets a
// navigation link and the route /admin/<path>, with deeper segments
// (/admin/<path>/a/b) handed to it as the `rest` prop.

import type { Component } from 'svelte';

export interface PageProps {
  /** Path segments after the page's own, e.g. ["12"] for /admin/servers/12. */
  rest: string[];
}

export interface AdminPage {
  /** First path segment under /admin; "" is the start page. */
  path: string;
  /** Navigation label and document title. */
  title: string;
  component: Component<PageProps>;
}

export function pagePath(path: string): string {
  return path === '' ? '/admin' : `/admin/${path}`;
}

/** The page for an admin path ("servers/12"), or null. */
export function findPage(pages: readonly AdminPage[], path: string): { page: AdminPage; rest: string[] } | null {
  const [first = '', ...rest] = path.split('/').filter((p) => p !== '');
  const page = pages.find((p) => p.path === first);
  return page ? { page, rest } : null;
}
