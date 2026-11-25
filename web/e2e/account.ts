// TEST ONLY: the admin account of the throwaway e2e stack. The account and
// its first password come from compose.yaml (TICKTRACE_ADMIN_USER /
// _PASSWORD); admin.spec.ts changes it to PASSWORD at the forced change, and
// manage.spec.ts, which runs afterwards, signs in with that. The database is
// deleted after the run.
export const USER = 'e2e-admin';
export const INITIAL_PASSWORD = 'test-only-initial-harbour-lantern';
export const PASSWORD = 'test-only-second-meadow-quartz';
