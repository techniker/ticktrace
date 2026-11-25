// A small History-API router for the public routes and the admin area
// (everything under /admin, which routes its own pages from `path`).
// parseRoute is pure so it can be tested without a DOM.

export type Route =
  | { name: 'dashboard' }
  | { name: 'compare' }
  | { name: 'graphs' }
  | { name: 'server'; id: string }
  | { name: 'clock'; face: string }
  | { name: 'admin'; path: string }
  | { name: 'notfound' };

// decodeURIComponent throws on malformed escapes such as "%E0%A4%A".
function decode(segment: string): string | null {
  try {
    return decodeURIComponent(segment);
  } catch {
    return null;
  }
}

export function parseRoute(pathname: string): Route {
  const parts = pathname.split('/').filter((p) => p !== '');
  if (parts.length === 0) return { name: 'dashboard' };
  if (parts.length === 1 && parts[0] === 'compare') return { name: 'compare' };
  if (parts.length === 1 && parts[0] === 'graphs') return { name: 'graphs' };
  if (parts.length === 1 && (parts[0] === 'analog' || parts[0] === 'led' || parts[0] === 'digital')) {
    return { name: 'clock', face: parts[0] };
  }
  if (parts[0] === 'admin') {
    const rest = parts.slice(1).map(decode);
    if (rest.some((p) => p === null)) return { name: 'notfound' };
    return { name: 'admin', path: rest.join('/') };
  }
  if (parts.length === 2 && (parts[0] === 'server' || parts[0] === 'clock')) {
    const v = decode(parts[1]);
    if (v === null) return { name: 'notfound' };
    return parts[0] === 'server' ? { name: 'server', id: v } : { name: 'clock', face: v };
  }
  return { name: 'notfound' };
}

// True for a plain left click on a same-origin link to one of the app's own
// routes. Other paths (/api/..., /healthz, assets) load normally.
export function isInternalNavigation(e: MouseEvent, a: HTMLAnchorElement, origin: string): boolean {
  if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return false;
  if (a.target && a.target !== '_self') return false;
  if (a.hasAttribute('download')) return false;
  return a.origin === origin && parseRoute(a.pathname).name !== 'notfound';
}
