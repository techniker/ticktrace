# HTTP API

- `GET /healthz`
- `GET /api/v1/servers` (the public servers: `id`, `label`, `is_reference`, `interval_s`, `state`, `snmp`, `device_api`; a server's host and port are private and appear in no public response, only in the admin API)
- `GET /api/v1/servers/{id}/samples?from&to`
- `GET /api/v1/servers/{id}/samples/agg?bucket=1m|1h&from&to` (1m: at most 31 days; 1h: at most 3660 days)
- `GET /api/v1/servers/{id}/comparison?mode=reference|ensemble&from&to` (mode defaults to the `comparison_mode` setting)
- `GET /api/v1/servers/{id}/comparison/agg?bucket=1m|1h&mode&from&to`
- `GET /api/v1/servers/{id}/stats?series=offset|delta_reference|delta_ensemble|snmp_refclock_offset&stat=oadev|mdev|tdev|mtie&from&to` (see [Statistics](comparison-and-statistics.md#statistics))
- `GET /api/v1/config` (public settings, currently `comparison_mode`)
- `GET /api/v1/dashboard` (dashboard settings, links, rendered texts, and `host_clock: {available, synced, maxerror_us, as_of_ns}`; `as_of_ns` is the newest reading's time, and a reading older than 192 s is reported with `available` and `synced` false)
- `GET /api/v1/health/measurement`
- `GET /graph/{slug}.png?range=1h|24h|7d|30d|1y&w=320..2000&h=200..1200&theme=dark|light&bands=0|1` (a public graph definition as a PNG that may be hot-linked and embedded anywhere; cached for 60 s; an unknown and a non-public slug get the same 404)
- `GET /api/v1/graphs` (the public graph definitions; the page `/graphs` shows them with an embed snippet each)
- Admin API under `/api/admin/` (session and CSRF token required; see [Administration](administration.md)), including the graph definitions: `GET`/`POST /api/admin/graphs`, `GET`/`PATCH`/`DELETE /api/admin/graphs/{slug}`, `POST /api/admin/graphs/{slug}/rename` and `GET /api/admin/graphs/{slug}/preview.png` (see [Embeddable graphs](graphs.md))
- SNMP endpoints: see [SNMP](meinberg.md#snmp); device API endpoints: see [Device API (meinbergOS)](meinberg.md#device-api-meinbergos); signal environment: see [Signal environment](meinberg.md#signal-environment)
