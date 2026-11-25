import { mount } from 'svelte';
import App from './App.svelte';
import './theme.css';
import { parseRoute } from './router';
import { parseKioskQuery } from './lib/kiosk';
import { applyTheme, effectiveTheme, readChoice } from './lib/theme';

// The inline script in index.html already set the theme before first paint;
// this applies the same rule (a kiosk ?theme wins on /clock/..., else the
// stored choice) so the two cannot disagree.
const kioskTheme = parseRoute(location.pathname).name === 'clock' ? parseKioskQuery(location.search).theme : null;
applyTheme(document.documentElement, effectiveTheme(kioskTheme, readChoice()));

mount(App, { target: document.getElementById('app')! });
