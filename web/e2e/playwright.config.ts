import { defineConfig } from '@playwright/test';

// The app under test is reached over the compose network; BASE_URL is set by
// compose.yaml. The admin tests (admin*.spec.ts) use ADMIN_URL, the same app
// behind the TLS proxy of the compose stack: the admin session cookie is
// Secure with the __Host- prefix, which browsers refuse from a plain-HTTP
// origin other than localhost. The proxy's certificate comes from its own
// throwaway CA, hence ignoreHTTPSErrors.
//
// The projects are run one after the other by the runner (compose.yaml:
// main, admin, manage, reconnect), not chained with `dependencies`: a
// failing public test must not keep the admin tests from running. The order
// matters: manage.spec.ts changes what the public pages show (a server, the
// site title, links) and signs in with the password admin.spec.ts sets, so
// the runner starts it only when the admin project passed; reconnect.spec.ts
// stops and restarts the app container, so it comes last.
const baseURL = process.env.BASE_URL ?? 'http://localhost:8080';

export default defineConfig({
  testDir: '.',
  timeout: 30_000,
  retries: 0,
  reporter: [['list']],
  use: {
    baseURL,
    browserName: 'chromium',
  },
  projects: [
    { name: 'main', testMatch: '*.spec.ts', testIgnore: ['reconnect.spec.ts', 'admin*.spec.ts', 'manage.spec.ts'] },
    // Safari's engine: the device-block toggle once failed to collapse there.
    { name: 'webkit', testMatch: 'devicetoggle.spec.ts', use: { browserName: 'webkit' } },
    {
      name: 'admin',
      testMatch: 'admin*.spec.ts',
      use: { baseURL: process.env.ADMIN_URL ?? baseURL, ignoreHTTPSErrors: true },
    },
    {
      name: 'manage',
      testMatch: 'manage.spec.ts',
      use: { baseURL: process.env.ADMIN_URL ?? baseURL, ignoreHTTPSErrors: true },
    },
    { name: 'reconnect', testMatch: 'reconnect.spec.ts' },
  ],
});
