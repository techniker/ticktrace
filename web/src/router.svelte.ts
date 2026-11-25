import { isInternalNavigation, parseRoute, type Route } from './router';

export const router = $state<{ route: Route }>({ route: parseRoute(location.pathname) });

// True while the kiosk view was opened by clicking the dashboard clock (and
// full screen was requested); leaving full screen then returns to the dashboard.
let kioskFromDashboard = false;
export function setKioskFromDashboard(v: boolean): void {
  kioskFromDashboard = v;
}
export function takeKioskFromDashboard(): boolean {
  const v = kioskFromDashboard;
  kioskFromDashboard = false;
  return v;
}
export function isKioskFromDashboard(): boolean {
  return kioskFromDashboard;
}

/** Goes to path; replace swaps the current history entry instead of adding one. */
export function navigate(path: string, opts: { replace?: boolean } = {}): void {
  if (path === location.pathname + location.search + location.hash) return;
  if (opts.replace) history.replaceState(null, '', path);
  else history.pushState(null, '', path);
  router.route = parseRoute(location.pathname);
  const target = location.hash ? document.getElementById(decodeURIComponent(location.hash.slice(1))) : null;
  if (target) target.scrollIntoView();
  else window.scrollTo(0, 0);
}

/**
 * A view with something that cannot be shown again (the recovery codes) can
 * ask to be consulted before the user leaves it by a link or a button. The
 * guard gets the leaving action and runs it, or not, when the user has
 * decided. Only user actions go through leave(); navigate() itself does not
 * (a lost session must always reach the login view), and the Back button
 * cannot be held.
 */
type LeaveGuard = (proceed: () => void) => void;
let leaveGuard: LeaveGuard | null = null;

export function setLeaveGuard(guard: LeaveGuard | null): void {
  leaveGuard = guard;
}

/** Runs a leaving action, through the guard when there is one. */
export function leave(action: () => void): void {
  if (leaveGuard) leaveGuard(action);
  else action();
}

// Wires back/forward and link clicks; returns a function that undoes both.
export function startRouter(): () => void {
  const onPop = () => {
    router.route = parseRoute(location.pathname);
  };
  const onClick = (e: MouseEvent) => {
    const a = (e.target as Element | null)?.closest('a');
    if (!a || !isInternalNavigation(e, a, location.origin)) return;
    e.preventDefault();
    const to = a.pathname + a.search + a.hash;
    leave(() => navigate(to));
  };
  window.addEventListener('popstate', onPop);
  document.addEventListener('click', onClick);
  return () => {
    window.removeEventListener('popstate', onPop);
    document.removeEventListener('click', onClick);
  };
}
