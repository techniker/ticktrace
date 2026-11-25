// The page's single time-sync handle, created on first use and kept for the
// page's lifetime so that switching routes does not restart the sync.

import { createTimeSync, type TimeSync } from './timesync';

let handle: TimeSync | null = null;

/** Same origin, ws: or wss: matching the page. */
export function timeWsUrl(loc: { protocol: string; host: string }): string {
  return `${loc.protocol === 'https:' ? 'wss:' : 'ws:'}//${loc.host}/api/v1/time/ws`;
}

export function timeSync(): TimeSync {
  handle ??= createTimeSync({ url: timeWsUrl(location) });
  return handle;
}
