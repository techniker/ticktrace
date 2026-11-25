// The list of admin pages, in navigation order. See pages.ts for how a page
// is added.
import Account from './pages/Account.svelte';
import Audit from './pages/Audit.svelte';
import Content from './pages/Content.svelte';
import Graphs from './pages/Graphs.svelte';
import Health from './pages/Health.svelte';
import Overview from './pages/Overview.svelte';
import Retention from './pages/Retention.svelte';
import Servers from './pages/Servers.svelte';
import Settings from './pages/Settings.svelte';
import Users from './pages/Users.svelte';
import type { AdminPage } from './pages';

export const pages: AdminPage[] = [
  { path: '', title: 'Overview', component: Overview },
  { path: 'servers', title: 'Servers', component: Servers },
  { path: 'graphs', title: 'Graphs', component: Graphs },
  { path: 'settings', title: 'Settings', component: Settings },
  { path: 'content', title: 'Links and text', component: Content },
  { path: 'retention', title: 'Retention', component: Retention },
  { path: 'users', title: 'Users', component: Users },
  { path: 'audit', title: 'Audit log', component: Audit },
  { path: 'health', title: 'Health', component: Health },
  { path: 'account', title: 'Account', component: Account },
];
