# Installation and configuration

## Database settings

**Database workers.** The compose files start PostgreSQL with extra settings. TickTrace creates about two dozen TimescaleDB jobs (continuous aggregate refreshes, columnstore and retention policies; `SELECT * FROM timescaledb_information.jobs` lists them). Jobs created together come due together, at startup and again whenever their schedules coincide (the 12 h and daily policies line up), and the image's default of 16 job workers then logs `failed to launch job … out of background workers`; the scheduler retries those jobs later. The `command` line raises the job workers to 32 and the PostgreSQL worker pool to 48, which must hold the job workers, the 10 parallel query workers and 4 permanent workers (the TimescaleDB launcher, one scheduler per database, the logical replication launcher). With these settings a fresh start runs every job without the warning. An idle job worker costs nothing; the settings only raise the upper limit.

**No telemetry.** The image enables TimescaleDB telemetry by default; the `command` line turns it off (`timescaledb.telemetry_level=off`), so TickTrace's stack sends no telemetry. An operator who wants to send it can remove that setting or set it to `basic`.

## Docker image and stack file

The image is built by the `Dockerfile` (frontend in a Node stage, a static Go binary, a distroless base without a shell, running as a non-root user). Its entrypoint is `/ticktrace` and its default command is `serve`, so every subcommand runs as `docker compose exec ticktrace /ticktrace <command>` or `docker run --rm <image> <command>`.

`deploy/portainer-stack.yaml` is the stack for an installation that pulls a released image instead of building one. Paste it into Portainer (Stacks > Add stack > Web editor) on a standalone Docker environment (a Swarm environment ignores `network_mode: host`), and set the variables listed in the file's header: `DB_PASSWORD` and `SECRET_KEY` always, `ADMIN_USER` and `ADMIN_PASSWORD` for the first admin account, `PUBLIC_ORIGIN` behind a reverse proxy that rewrites `Host`. `TICKTRACE_TAG` selects the release (default `0.1`). The release workflow (`.github/workflows/release.yml`) publishes the image to `ghcr.io/techniker/ticktrace` when a version tag is pushed.

Two subcommands are for operating the container:

- `ticktrace healthcheck` requests `/healthz` on the loopback address of `TICKTRACE_LISTEN` (default `0.0.0.0:8080`, as the server uses) and exits 0 when the answer is 200, 1 otherwise. It reads no other setting, so it also works bare, without `TICKTRACE_DB_URL` and `TICKTRACE_SECRET_KEY`. The image has no shell or `curl`, so this is the container health check: `test: ["CMD", "/ticktrace", "healthcheck"]` (as in the stack file).
- `ticktrace version` prints the version the binary was built with (`dev` for a build without one; the release workflow sets the tag).

## Environment variables

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `TICKTRACE_DB_URL` | yes | none | PostgreSQL/TimescaleDB connection URL |
| `TICKTRACE_SECRET_KEY` | yes | none | 32-byte key (44-char base64 or 64-char hex) that encrypts stored SNMP credentials and device API passwords. Generate with `openssl rand -base64 32` |
| `TICKTRACE_LISTEN` | no | `0.0.0.0:8080` | HTTP listen address |
| `TICKTRACE_ALLOW_BRIDGE` | no | unset | Set to `1` to start on a bridged network anyway, with reduced accuracy |
| `TICKTRACE_ALLOWED_ORIGINS` | no | unset | Comma-separated host patterns (e.g. `clock.example.org,*.example.net`) whose pages may open the time WebSocket in addition to the page's own origin |
| `TICKTRACE_PUBLIC_ORIGIN` | no | unset | The origin users reach TickTrace at, e.g. `https://clock.example.org`. Trusted by the admin area's cross-origin check (so it works when the proxy rewrites `Host`), and added to the CSP `connect-src` as `wss://…` for the time WebSocket. Without it, `connect-src` is `'self'` alone, which Safari before 15.4 does not apply to WebSockets |
| `TICKTRACE_TRUSTED_PROXIES` | no | unset | Comma-separated CIDR prefixes or addresses of reverse proxies whose `X-Forwarded-For`, `X-Forwarded-Proto` and `X-Forwarded-Host` are believed (see [Reverse proxy](#reverse-proxy)). Unset: the TCP peer is the client |
| `TICKTRACE_HSTS` | no | unset | Set to `1` to send `Strict-Transport-Security: max-age=31536000` on requests a trusted proxy reports as HTTPS. Usually the TLS proxy sends HSTS itself |
| `TICKTRACE_CSP_REPORT_ONLY` | no | unset | The Content Security Policy is enforced. Set to `1` to send it as `Content-Security-Policy-Report-Only` instead, for debugging a blocked resource; `frame-ancestors` stays enforced either way. A warning is logged at every start while it is set |
| `TICKTRACE_FRAME_ANCESTORS` | no | `'self'` | CSP `frame-ancestors` source list for the public pages, e.g. `'self' https://wall.example.net` to allow embedding there. The admin area can never be framed |
| `TICKTRACE_WS_PER_CLIENT_MAX` | no | `8` with `TICKTRACE_TRUSTED_PROXIES`, else off | Concurrent time WebSocket connections allowed per client address (IPv6: per /64); more are refused with 429. `0` turns the cap off. Unset, it is on only behind trusted proxies, because without them every client of a reverse proxy shares the proxy's address. The global limit of 512 connections always applies |
| `TICKTRACE_ADMIN_USER` | first start | unset | Username of the first admin account (ASCII letters, digits, `.`, `_`, `-`, `@`; up to 64). Used only while no admin account exists; see [Administration](administration.md#first-admin) |
| `TICKTRACE_ADMIN_PASSWORD_FILE` | first start | unset | File holding the first admin's password (one line; preferred over the variable below, e.g. a Docker secret; a file readable by all users outside `/run/secrets` is warned about). Must meet the password policy. Read only while no admin account exists |
| `TICKTRACE_ADMIN_PASSWORD` | first start | unset | The first admin's password, if no file is used. Ignored, with a warning in the log, once an admin account exists: remove it after the first start |
| `TICKTRACE_ALLOW_WEAK_BOOTSTRAP` | no | unset | Development switch: `1` accepts a first-admin password that fails the password policy (the first login still forces a compliant one). Logged as a warning at every start. **Never set it in production** |
| `TICKTRACE_DB_MAX_CONNS` | no | `16` | Database connection pool size (2–1000) |
| `TICKTRACE_MAX_PROBES_PER_SECOND` | no | `50` | Global cap on NTP requests per second across all servers (1–10000), so that a misconfigured interval cannot flood the network. Requests over the cap wait; a slot that can no longer be met is skipped and logged ("late slots skipped"). See [Measurement intervals](servers.md#measurement-intervals) |
| `TICKTRACE_NO_MONITOR` | no | unset | Set to `1` to serve the API and dashboard from stored data only, without NTP probing, SNMP or device API polling, comparison or status evaluation (used by the end-to-end tests) |

Keep `TICKTRACE_SECRET_KEY` safe and back it up. It encrypts the stored SNMP credentials, the device API passwords and the two-factor (TOTP) seeds of the admin accounts. If the key is lost or changed, the SNMP credentials and device API passwords become unrecoverable and must be entered again, and the seeds become unreadable: signing in with a code from the authenticator app then fails for every account that uses two-factor authentication, and only its recovery codes still work (see [Two-factor authentication](administration.md#two-factor-authentication)).

## Why host networking is required

Accurate offsets depend on kernel receive timestamps (`SO_TIMESTAMPING`). On the default Docker bridge, packets pass through a veth pair and NAT, so the timestamps no longer reflect when the packet reached the network interface, and extra queuing noise is added. TickTrace therefore runs with `network_mode: host` and refuses to start (exit code 2) when the default-route interface is a veth, macvlan or ipvlan device, unless `TICKTRACE_ALLOW_BRIDGE=1` is set.

### Docker Desktop

`network_mode: host` only works on Docker Desktop when "Enable host networking" is turned on in Settings under Resources > Network. Without it, the container cannot be reached from the host (for example `localhost:8080`). Note that on macOS and Windows the timestamps come from Docker Desktop's Linux VM, so this setup is suitable for functional checks only. Use a Linux host for accurate measurements.

## Reverse proxy

The dashboard works behind a reverse proxy (for TLS, or a shared host name). The clock needs the time WebSocket at `/api/v1/time/ws`, and three things matter for it:

- **Upgrade headers.** The proxy must pass `Upgrade` and `Connection` so that the request becomes a WebSocket.
- **Host and origin.** The WebSocket is accepted only from a page whose origin matches the request's `Host` (or a pattern in `TICKTRACE_ALLOWED_ORIGINS`). A proxy that rewrites `Host` (nginx sends its upstream address unless told otherwise) makes every browser fail that check. Pass the original `Host` through (in nginx `$http_host`, not `$host`: `$host` drops the port, so on a non-default port the origin check fails), or set `TICKTRACE_ALLOWED_ORIGINS` to the public host name, e.g. `clock.example.org`.
- **Client address.** TickTrace can limit time connections per client address, and the admin area logs and throttles by it. Behind a proxy every request comes from the proxy's address, so list the proxy in `TICKTRACE_TRUSTED_PROXIES` (e.g. `127.0.0.1` for a proxy on the same host) and have it send `X-Forwarded-For` and `X-Forwarded-Proto`. TickTrace then walks `X-Forwarded-For` from the right, skipping trusted proxies; the first other address is the client. An unparsable entry stops the walk at the last trusted hop. Forwarded headers from any other peer are ignored, and the application port must not be reachable except through the proxy. `0.0.0.0/0` and `::/0` are refused. The per-client limit (`TICKTRACE_WS_PER_CLIENT_MAX`) is on by default only when trusted proxies are set; the startup log says whether it is active.
- **Idle timeout.** Between bursts the connection is silent for 60 s (TickTrace itself closes it after 3 minutes without a request). A proxy idle timeout of 60 s races the next burst and drops the connection, so the page keeps re-synchronising. Set it to at least 300 s. nginx's default `proxy_read_timeout` is 60 s.

The proxy hop is part of the measured round trip, so it widens the ± bound. Run the proxy close to the monitor host.

nginx:

```nginx
location / {
    proxy_pass http://127.0.0.1:8080;
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
}

location /api/v1/time/ws {
    proxy_pass http://127.0.0.1:8080;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $http_host;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 300s;
    proxy_send_timeout 300s;
}
```

Caddy proxies WebSockets and keeps the original `Host` by default, with no idle timeout on the upgraded connection:

```caddyfile
clock.example.org {
    reverse_proxy 127.0.0.1:8080
}
```
