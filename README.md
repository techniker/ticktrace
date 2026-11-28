# TickTrace

TickTrace monitors NTP servers and records how each one behaves over time. It polls every configured server on a fixed schedule, takes kernel receive timestamps where the platform provides them, and stores each measurement (offset, delay, uncertainty, stratum, reference id, leap indicator) in TimescaleDB. Results are served through a small HTTP API. Accuracy of the measurement is the overriding design goal, which is why the service insists on running with host networking.

## Install

Create a stack with the following compose file and set `DB_PASSWORD` (it is interpolated into the database URL, so it must be URL-safe, for example `openssl rand -hex 24`) and `SECRET_KEY` (generate with `openssl rand -base64 32`) in the stack's environment variables.

```yaml
services:
  ticktrace:
    build: .
    network_mode: host
    restart: unless-stopped
    environment:
      TICKTRACE_DB_URL: postgres://ticktrace:${DB_PASSWORD:?set DB_PASSWORD}@127.0.0.1:5432/ticktrace?sslmode=disable
      TICKTRACE_LISTEN: 0.0.0.0:8080
      TICKTRACE_SECRET_KEY: ${SECRET_KEY:?set SECRET_KEY}
      # First admin account, used only while none exists (see "First admin"
      # under Administration). Remove ADMIN_PASSWORD after the first start.
      TICKTRACE_ADMIN_USER: ${ADMIN_USER:-}
      TICKTRACE_ADMIN_PASSWORD: ${ADMIN_PASSWORD:-}
      # Behind a reverse proxy (see "Setup" under Administration); empty
      # means unset.
      TICKTRACE_PUBLIC_ORIGIN: ${PUBLIC_ORIGIN:-}
      TICKTRACE_TRUSTED_PROXIES: ${TRUSTED_PROXIES:-}
    depends_on:
      db:
        condition: service_healthy

  db:
    image: timescale/timescaledb-ha:pg17@sha256:b286f9a93a551db170f79af2c7f8e1db5e49e200337322f92c9443810e173cc3
    restart: unless-stopped
    command: ["postgres", "-c", "timescaledb.max_background_workers=32", "-c", "max_worker_processes=48", "-c", "timescaledb.telemetry_level=off"]
    ports: ["127.0.0.1:5432:5432"]
    environment:
      POSTGRES_USER: ticktrace
      POSTGRES_PASSWORD: ${DB_PASSWORD:?set DB_PASSWORD}
      POSTGRES_DB: ticktrace
    volumes:
      - ticktrace-db:/home/postgres/pgdata
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U ticktrace -d ticktrace -h 127.0.0.1"]
      interval: 5s
      timeout: 5s
      retries: 12
      start_period: 30s

volumes:
  ticktrace-db:
```

**Database workers.** TickTrace creates about two dozen TimescaleDB jobs (continuous aggregate refreshes, columnstore and retention policies; `SELECT * FROM timescaledb_information.jobs` lists them). Jobs created together come due together, at startup and again whenever their schedules coincide (the 12 h and daily policies line up), and the image's default of 16 job workers then logs `failed to launch job … out of background workers`; the scheduler retries those jobs later. The `command` line raises the job workers to 32 and the PostgreSQL worker pool to 48, which must hold the job workers, the 10 parallel query workers and 4 permanent workers (the TimescaleDB launcher, one scheduler per database, the logical replication launcher). With these settings a fresh start runs every job without the warning. An idle job worker costs nothing; the settings only raise the upper limit.

**No telemetry.** The image enables TimescaleDB telemetry by default; the `command` line turns it off (`timescaledb.telemetry_level=off`), so TickTrace's stack sends no telemetry. An operator who wants to send it can remove that setting or set it to `basic`.

**Database image.** The TimescaleDB image is pinned by digest, `pg17@sha256:…`: the tag is there for the reader, the digest decides what is pulled, so every installation and every test run uses the same database build. The pinned build is the `pg17` multi-architecture index of 2026-10-20 (also tagged `pg17.11-ts2.30.2`). The same reference stands in `compose.yaml`, `deploy/portainer-stack.yaml`, `web/e2e/compose.yaml`, the `Makefile` (`DB_IMAGE`), `.github/workflows/ci.yml` and the compose file above. To bump it:

1. Pick the new build and read the digest of its index (not of one platform): `docker buildx imagetools inspect` on the repository's `pg17` tag prints it as `Digest:`. Prefer a build that has been out for at least two weeks.
2. Replace the digest in all of those files (search for `timescaledb-ha:pg17@sha256:`), and the date and version tag in this paragraph and in the comment in `ci.yml`.
3. Run `make db-image-check` (fails when the references differ; CI runs it), then `make test-db` on a fresh container and `make e2e`.

An existing installation keeps its data volume across the bump; read the TimescaleDB release notes first when the new build changes the PostgreSQL minor or the TimescaleDB version.

Locally: copy `.env.example` to `.env`, set a real password and a `SECRET_KEY`, then run `docker compose up -d --build`. The health endpoint is `http://localhost:8080/healthz`.

### Docker image and stack file

The image is built by the `Dockerfile` (frontend in a Node stage, a static Go binary, a distroless base without a shell, running as a non-root user). Its entrypoint is `/ticktrace` and its default command is `serve`, so every subcommand runs as `docker compose exec ticktrace /ticktrace <command>` or `docker run --rm <image> <command>`.

`deploy/portainer-stack.yaml` is the stack for an installation that pulls a released image instead of building one. Paste it into Portainer (Stacks > Add stack > Web editor) on a standalone Docker environment (a Swarm environment ignores `network_mode: host`), and set the variables listed in the file's header: `DB_PASSWORD` and `SECRET_KEY` always, `ADMIN_USER` and `ADMIN_PASSWORD` for the first admin account, `PUBLIC_ORIGIN` behind a reverse proxy that rewrites `Host`. `TICKTRACE_TAG` selects the release (default `0.1`). The release workflow (`.github/workflows/release.yml`) publishes the image to `ghcr.io/techniker/ticktrace` when a version tag is pushed; until a release exists, use the compose file above, which builds the image locally.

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
| `TICKTRACE_ADMIN_USER` | first start | unset | Username of the first admin account (ASCII letters, digits, `.`, `_`, `-`, `@`; up to 64). Used only while no admin account exists; see [Administration](#first-admin) |
| `TICKTRACE_ADMIN_PASSWORD_FILE` | first start | unset | File holding the first admin's password (one line; preferred over the variable below, e.g. a Docker secret; a file readable by all users outside `/run/secrets` is warned about). Must meet the password policy. Read only while no admin account exists |
| `TICKTRACE_ADMIN_PASSWORD` | first start | unset | The first admin's password, if no file is used. Ignored, with a warning in the log, once an admin account exists: remove it after the first start |
| `TICKTRACE_ALLOW_WEAK_BOOTSTRAP` | no | unset | Development switch: `1` accepts a first-admin password that fails the password policy (the first login still forces a compliant one). Logged as a warning at every start. **Never set it in production** |
| `TICKTRACE_DB_MAX_CONNS` | no | `16` | Database connection pool size (2–1000) |
| `TICKTRACE_MAX_PROBES_PER_SECOND` | no | `50` | Global cap on NTP requests per second across all servers (1–10000), so that a misconfigured interval cannot flood the network. Requests over the cap wait; a slot that can no longer be met is skipped and logged ("late slots skipped"). See [Measurement intervals](#measurement-intervals) |
| `TICKTRACE_NO_MONITOR` | no | unset | Set to `1` to serve the API and dashboard from stored data only, without NTP probing, SNMP or device API polling, comparison or status evaluation (used by the end-to-end tests) |

Keep `TICKTRACE_SECRET_KEY` safe and back it up. It encrypts the stored SNMP credentials, the device API passwords and the two-factor (TOTP) seeds of the admin accounts. If the key is lost or changed, the SNMP credentials and device API passwords become unrecoverable and must be entered again, and the seeds become unreadable: signing in with a code from the authenticator app then fails for every account that uses two-factor authentication, and only its recovery codes still work (see [Two-factor authentication](#two-factor-authentication)).

### Dashboard settings

`ticktrace setting get|set <key> [value]` reads and writes the public dashboard settings: `site_title`, `faces_enabled` (comma list of `digital,analog,led`), `default_face`, `analog_mode` (`sweep|step`), `led_color` (`red|amber|green`), `beep_short_hz`, `beep_short_ms`, `beep_long_hz`, `beep_long_ms`, `display_tz` (IANA name, or `browser`), `show_alarms_public` (`true|false`, default `true`; `false` keeps Meinberg devices' pending alarms out of the public API and the server cards), besides `comparison_mode`. Unset keys use their defaults. The default face must be one of the enabled faces, so to narrow the faces, set `default_face` first, then `faces_enabled`.

## Why host networking is required

Accurate offsets depend on kernel receive timestamps (`SO_TIMESTAMPING`). On the default Docker bridge, packets pass through a veth pair and NAT, so the timestamps no longer reflect when the packet reached the network interface, and extra queuing noise is added. TickTrace therefore runs with `network_mode: host` and refuses to start (exit code 2) when the default-route interface is a veth, macvlan or ipvlan device, unless `TICKTRACE_ALLOW_BRIDGE=1` is set.

### Docker Desktop

`network_mode: host` only works on Docker Desktop when "Enable host networking" is turned on in Settings under Resources > Network. Without it, the container cannot be reached from the host (for example `localhost:8080`). Note that on macOS and Windows the timestamps come from Docker Desktop's Linux VM, so this setup is suitable for functional checks only. Use a Linux host for accurate measurements.

## Managing servers

```bash
docker compose exec ticktrace /ticktrace server add --host 192.0.2.10 --label "ntp1 LANTIME M400" --public --reference
docker compose exec ticktrace /ticktrace server add --host ntp2.example.org --label ntp2 --public
docker compose exec ticktrace /ticktrace server list
docker compose exec ticktrace /ticktrace server disable <id>
docker compose exec ticktrace /ticktrace server enable <id>
docker compose exec ticktrace /ticktrace server remove <id>
```

`server add --interval <s>` sets the measurement interval (default 64); the admin area can change it later.

### Measurement intervals

Allowed intervals are powers of two from 1 to 1024 s: 1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024. A kiss-o'-death RATE doubles the effective interval (up to 8192 s); the admin server page and `server list` show the effective interval.

**Etiquette.** Intervals below 16 s are only for servers you operate (for example your own LANTIME). 16 s is the shortest poll interval NTP itself defines (RFC 5905, MINPOLL = 4); the NTP pool asks clients not to "play tricks with burst or minpoll" (<https://www.ntppool.org/en/use.html>), and public servers answer clients that poll too often with a RATE kiss-o'-death (which TickTrace honours, RFC 8633 section 5.4) or block them. Keep public servers at 64 s or more. The API accepts every allowed interval (an operator decision); the admin form and the CLI print a warning below 16 s.

**How sub-epoch intervals work.** Scheduling stays on the 64 s epoch grid. A server with an interval I below 64 s is probed in every epoch at the grid times epoch start + n·I (64/I cycles per epoch), each with a start jitter of at most I/8 (500 ms at most). Its cycles run one after another, each starting on its slot or not at all: a slot that has already begun when the previous cycle ends is skipped, never run late, so consecutive cycles stay at least I minus the jitter apart. A cycle is a burst that fits its slot: 4 requests 2 s apart at 16 s and 32 s (as at 64 s and above), 3 requests at 8 s, one request at 4, 2 and 1 s. The reply timeout is 3/4 of the interval but at least 1.5 s, and never more than the 1.5 s of the full burst, so it is 1.5 s at every interval. At 1 s a server that takes longer than 1 s to answer therefore still delivers its sample; the late reply costs the next slot (that second has no cycle), and a server is only counted unreachable when it does not answer within 1.5 s. Every cycle and its sample are stored (`ntp_cycle.interval_s` records the interval in force). A kiss ends the server's slots for the epoch at once, and a back-off is never shortened by the grid of the next epoch. A RATE back-off can lift a server out of sub-epoch rates (1 s × 128 = 128 s).

**Comparison, status, statistics.** Comparisons and status stay per 64 s epoch. Per epoch and server the comparison uses the sample with the smallest delay δ among the samples whose burst centre lies in the epoch's 10 s common-view window (the NTP clock-filter choice: the minimum-delay sample has the smallest asymmetry bound u ≈ δ/2), and each comparison row records how many samples the epoch had (`samples` in the comparison API). Faster rates therefore sharpen Δ without breaking common view; the extra samples outside the window are stored and used by the offset series and statistics. The status evaluator also judges the epoch's minimum-delay sample, and a server's status counts as stale after 2 × max(interval, 64 s) + 64 s, since status is evaluated once per epoch. The dashboard cards show the latest sample (liveness), not the epoch's selection. The offset statistics of a server probed only at sub-epoch intervals within the window use its own interval as τ0 (see [Statistics](#statistics)).

**Network and CPU.** Requests per second are about 1/I per server at 1–4 s. The global cap `TICKTRACE_MAX_PROBES_PER_SECOND` (default 50) bounds the total.

**Disk use per server** (raw tables, uncompressed, including indexes and about 10 % page overhead; measured row sizes: one `ntp_cycle` row about 0.15 kB, one `ntp_sample` row about 0.21 kB, one `ntp_request` row about 0.22 kB per request). Chunks older than 7 days are compressed, typically to a fraction of this; the aggregates and comparison rows (per epoch, independent of the interval) add little.

| Interval | Cycles per day | Requests per cycle | Raw rows per day | Raw size per day | 2 days (minimum raw retention) |
|---|---|---|---|---|---|
| 1 s | 86 400 | 1 | 259 200 | ~55 MB | ~110 MB |
| 2 s | 43 200 | 1 | 129 600 | ~28 MB | ~55 MB |
| 4 s | 21 600 | 1 | 64 800 | ~14 MB | ~28 MB |
| 8 s | 10 800 | 3 | 54 000 | ~12 MB | ~24 MB |
| 16 s | 5 400 | 4 | 32 400 | ~7 MB | ~15 MB |
| 32 s | 2 700 | 4 | 16 200 | ~3.7 MB | ~7 MB |
| 64 s | 1 350 | 4 | 8 100 | ~1.9 MB | ~3.7 MB |

The default raw retention (90 days) at 1 s is about 5 GB per server before compression; lower `retention.ntp_request` (the per-request diagnostics) first if that matters.

## SNMP (Meinberg devices)

TickTrace can poll Meinberg LANTIME and microSync devices over SNMP and store receiver state, satellites, NTP state, temperature and the NTP request counter next to the NTP measurements. SNMP is configured per server; a server without an SNMP target has no SNMP data and no request rate (TickTrace never estimates it).

```bash
t() { docker compose exec -T ticktrace /ticktrace "$@"; }
printf '%s\n' "$COMMUNITY" | t snmp set 1 --version 2c
printf '%s\n%s\n' "$AUTH_PASSPHRASE" "$PRIV_PASSPHRASE" | t snmp set 1 --version 3 --user monitor --auth SHA256 --priv AES
t snmp show 1       # profile, interval, last success, last error (never secrets)
t snmp test 1       # one poll now, prints the collected values and the snapshot JSON
t snmp disable 1    # stop polling, keep the target
t snmp enable 1
t snmp remove 1     # delete the target (measurements are kept)
```

Options of `snmp set`: `--port` (161), `--profile auto|ltng|mbgos|lt` (auto), `--interval` seconds, 10-600 (60), `--show-position`, and for v3 `--user`, `--auth SHA224|SHA256|SHA384|SHA512`, `--priv AES|AES192|AES256`.

- **Secrets come from stdin only**, one per line (v2c: the community; v3: the authentication passphrase, then the privacy passphrase). They are never accepted as flags, and never printed, logged or returned by the API. They are stored encrypted (AES-256-GCM) with `TICKTRACE_SECRET_KEY`.
- **Minimum lengths.** A v3 authentication or privacy passphrase must be at least 8 bytes (RFC 3414); a v2c community at least 4 bytes, because credentials are blanked out of every test output and a shorter one would garble it. Both are at most 255 bytes.
- **Re-running `snmp set`** replaces the target's configuration and secrets and enables the target.
- **Upgrading a deployment that predates the admin area** requires `TICKTRACE_SECRET_KEY`. It is now required by `ticktrace server ...` as well, not only by `snmp` commands, so set it before restarting the stack.
- **v3 is authPriv only.** MD5, SHA-1 and DES are rejected by design. A device configured with MD5/DES for v3 cannot be used over v3; use v2c or reconfigure it.
- **AES-192 and AES-256** use the Blumenthal key-extension variant (gosnmp `AES192`/`AES256`). Interoperability with agents that use the Reeder ("C") variant is unverified.
- **The GPS position is hidden by default** (`hide_position`): the public snapshot carries no position fields, and a metric request for a position key returns 404. Pass `--show-position` to publish it.
- **Device identifiers are hidden by default** (`hide_identifiers`): serial numbers, firmware, software and agent version strings (they reveal the patch level), sysDescr (it contains the firmware version), and MAC addresses, UUIDs and PTP clock identities. The public snapshot omits them, and a metric request for such a key returns 404. Pass `--show-identifiers` to publish them. Host names, domains and the SNMP contact and location count as identifiers too. Re-running `snmp set` without `--show-identifiers` or `--show-position` resets them to hidden. The database and the admin commands `snmp show` and `snmp test` always keep everything.
- **Endpoints:** `GET /api/v1/servers/{id}/snmp` (latest snapshot with its timestamp and age; for a LANTIME-NG device also `alarm_list`, the pending alarm numbers of `snapshot.alarms` with the name and description of each from the MBG-SNMP-LTNG-MIB notification of that number, generated from the official MIB), `GET /api/v1/servers/{id}/reqrate` (NTP requests per second from the device counter, with the window `average_over_s`), `GET /api/v1/servers/{id}/snmp/metrics`. Servers without SNMP return 404 on these. Metrics take `key` (a MIB object name) and `idx`. Scalar objects are stored with `idx` `0`, so a scalar needs `&idx=0`, for example `/snmp/metrics?key=mbgLtNgNtpCCTotalRequests&idx=0`. Only a public allowlist of objects is served: the refclock offset `mbgLtNgNtpRefclockOffset` (LANTIME-NG, `idx` `0`) and `mbgOsNtpRefclkOffset` (MEINBERG-OS, `idx` = `snapshot.ntp.refclock_index`, the NTP refclock table row) for the dashboard and graphs, the request counters `mbgLtNgNtpCCTotalRequests`, `mbgLtNgNtpCCTotalRequestsLastMinute`, `mbgLtNgNtpCCTotalRequestsLastHour` and `mbgLtNgNtpCCTotalRequestsCurrentDay`, the temperature `mbgLtNgSysTempCelsius`, the satellite counts `mbgLtNgRefclockStatusA`, `mbgLtNgRefclockMaxStatusA`, `mbgOsReceiverGoodSv` and `mbgOsReceiverSv`, and the pending alarms `mbgLtNgListOfPendingAlarms` (only while `show_alarms_public` is on). Every other key, whether a known MIB object or not, returns the same 404 as an unknown key, so the set of polled objects is not enumerable; position and identifier objects are also refused while the target hides them. The refclock offset `mbgLtNgNtpRefclockOffset` is stored on every poll as an exact integer (nanoseconds, the `int` points that feed the statistics) and, as before, as text when its value changes, so its metric series returns both kinds of points. The MEINBERG-OS refclock offset is an integer in nanoseconds (MIB UNITS "ns") and is stored as such on every poll.
- **Request rate** is the counter delta divided by the monitor's own receive-time delta over at least 10 s. The device updates its counter at least every 5 s (measured on an M400, fw 7.10.016). A device reboot, an ntpd restart or a counter decrease produces a gap, never a negative rate. Short windows at low request rates are noisy (about 1/sqrt(N) for N requests), so check `average_over_s`.

### Recording a microSync fixture

The MEINBERG-OS profile is verified on a microSync trx (walk recorded 2026-11-26; the firmware version is not exposed over SNMP): detection, the slot card, receiver state, satellites good and in view, position, NTP state and stratum, and the sysref and PTP subtrees. The redacted walk is `internal/snmp/meinberg/testdata/microsync-trx.walk`. Notes from that unit:

- The receiver state is shown with the MEINBERG-OS-MIB label. The unit reports `coldBoot` (4) while it tracks satellites and the system is synchronised to it, so read that state together with the satellite counts and the NTP state.
- The MIB has no objects for temperature, power supplies or the NTP request counter, so a microSync has no request rate and no temperature graph. The unit also returns two receiver columns and a power supply group (`.1.3.6.1.4.1.5597.7.2.6`) that the official MIB (2020-03-10) does not define. The receiver columns are stored under their raw OID and not interpreted. The power supply group is walked and stored under its raw OIDs; on the unit it reads `.6.1.1.0` to `.6.1.5.0` = Gauge32 2, 2, 0, 2, 0, `.6.1.6.0` = INTEGER 3, `.6.1.7.0` = "Power OK", `.6.1.8.0` = INTEGER 3, `.6.1.9.0` = "Power OK". Only the texts are interpreted, conservatively: each text is one power supply's status as the device words it, shown as `PSU 1 Power OK, 2 Power OK` in the device details. The numbers have no documented meaning and are not shown.
- The refclock offset (`mbgOsNtpRefclkOffset`, first valid row of the NTP refclock table) is in nanoseconds as the MIB states (UNITS "ns"); the unit reports multiples of 1000 (for example -3000, i.e. -3 µs), while the peer offsets in the same table read like 1403000 (1.403 ms, as ntpq shows them). It is shown as the device refclock offset chip, the card and server page chart and the `refclock_offset` graph, as for a LANTIME-NG. The NTP dispersion and jitter columns are in µs (UNITS "us") and are not shown.
- The system reference (`mbgOsSysrefGlbState`) is shown in the device details: the master reference (for example `GNSS1 (CLK1)`), its accuracy (UNITS "ns", for example 6 ns), its variance verbatim (the MIB gives no unit; the unit reports 13563, the same number as its PTP clock variance, the offsetScaledLogVariance) and the global sync state. Accuracy and variance are documented as valid only while a master reference is available and are left out otherwise.
- PTP is shown per instance (rows of the `mbgOsPtp` tables): a chip with the interface and port state, and in the device details running, port state, clock class, clock accuracy (the IEEE 1588 enumeration as text, for example 33 = within 100 ns), TAI − UTC offset, time and frequency traceability, time source (IEEE 1588, for example 32 = GNSS/GPS) and the number of unicast slaves. The MIB marks every value except "running" as invalid while an instance is not running, so only running and the interface are shown then. The clock, port, grandmaster and parent port identities are MAC-derived and are identifiers: shown only with `--show-identifiers`.
- The unit's net-snmp agent also serves standard MIBs. TickTrace walks only these columns of them: UCD-SNMP-MIB `laLoad` (the 1, 5 and 15 minute load average, shown as a `load` chip and in the device details), HOST-RESOURCES-MIB `hrProcessorLoad` (per processor, percent over the last minute) and IF-MIB `ifDescr`, `ifName`, `ifType` and `ifOperStatus`. The link row lists the physical Ethernet ports by name and operational state (`lan0 up, lan1 down, ...`); loopback, tunnel (`sit0`) and alias or VLAN interfaces are left out. No MAC or IP address and no traffic counter is collected. They are stored under their raw OIDs and are not served by the metrics endpoint.
- Its GNSS card (`GNS183`) is not an `mbgLtNgRefclockType` label, so its family is unclassified.
- SNMPv3 with this unit is not verified (it was tested with v2c only).

To record a fixture from another MEINBERG-OS unit or firmware, run one walk per root and append both to one file (net-snmp):

```bash
snmpwalk -v2c -c <community> -On -Oe -Ot <host> .1.3.6.1.2.1.1       >  microsync.walk
snmpwalk -v2c -c <community> -On -Oe -Ot <host> .1.3.6.1.4.1.5597    >> microsync.walk
for c in .1.3.6.1.2.1.2.2.1.2 .1.3.6.1.2.1.2.2.1.3 .1.3.6.1.2.1.2.2.1.8 .1.3.6.1.2.1.31.1.1.1.1 \
         .1.3.6.1.2.1.25.3.3.1.2 .1.3.6.1.4.1.2021.10.1.3; do
  snmpwalk -v2c -c <community> -On -Oe -Ot <host> $c                 >> microsync.walk
done
```

Redact the result as was done for the M400 and microSync fixtures before committing: drop the configuration subtrees, and replace contact, name, location, serial numbers, position and MAC-derived identities (PTP clock and port identities).

## Device API (meinbergOS)

Meinberg devices with meinbergOS 2026.07 or newer (for example a microSync) also have a REST API with versioned addresses under `/api/v5/`. TickTrace can read it as a second, optional data source per server, next to SNMP or instead of it. It adds what SNMP does not have: the antenna (status, board temperature, supply voltage and current, delays, gains, frequencies, software revision), the satellites used and in view per constellation with the numbers of those used, the position of every tracked satellite with its C/N0 (skyplot), the receiver's operation mode, the clock state with its details and the estimated time quality, the oscillator, the power supplies, and CPU and RAM use.

Set it up in the admin area (server page, "Device API (meinbergOS)") or with the CLI:

```bash
t() { docker compose exec -T ticktrace /ticktrace "$@"; }
printf '%s\n' "$API_PASSWORD" | t api set 3 --user ticktrace-reader   # base URL https://<server host>
t api test 3                    # reads once, shows the certificate fingerprint and the decoded data
t api set 3 --user ticktrace-reader --keep-password --pin <SHA-256 fingerprint from api test>
t api show 3                    # settings and the status of the last poll (never the password)
t api disable 3 | enable 3 | remove 3
```

Options of `api set`: `--url https://host[:port]` (default `https://<server host>`; `http://` only when given explicitly), `--user` (required), `--interval` seconds, 10-600 (60), `--pin <fingerprint>` (`none` removes the pin), `--private receiver,antenna,system,skyplot,signal-env` (groups kept out of the public API), `--keep-password` (keep the stored password instead of reading one from stdin; same base URL only), `--disabled`. The password is read from stdin only, never from a flag, and is stored encrypted (AES-256-GCM) with `TICKTRACE_SECRET_KEY`, bound to the server. Changes are written to the audit log (`server.api.set`, `server.api.remove`; `server.api.test` in the admin area) with the password as a marker only.

**What is read.** Every poll sends exactly four requests with HTTP Basic authentication: `GET /api/v5/state/modules` (the receiver and system of each module, for example `clk1`), `GET /api/v5/state/references` (the global clock state and the estimated quality), `GET /api/v5/state/system` (power supplies, CPU, RAM, hardware) and `POST /api/v5/commands/modules/<module>/receiver/satellitePositions` with the body `{}`. That last one is the read-only satellite position query the device's own web interface polls every 60 s; it changes nothing on the device. Every 30 minutes (the first time 3 minutes after polling starts) TickTrace also reads the unit's own sky history with the two read-only queries its web interface uses for it, `POST …/receiver/satelliteHistoryFiles` (body `{}`) and `POST …/receiver/satelliteHistory` (body `{"id":"<file>"}`, 60 s timeout, at most 16 MB); see [Signal environment](#signal-environment). These three are the only POSTs TickTrace sends. TickTrace sends one request at a time per device: the poll, each history request (with a 10 s pause between files) and "Test now" in the admin area take turns and never reach the unit at the same time. The meinbergOS service behind the API is restarted by the unit's watchdog when it stops responding, and that restart discards the unit's own sky history (TickTrace keeps what it has already read). The configuration, the user list, the feature list and the API root are never requested. Requests follow no redirect, use no proxy, time out after 10 s (30 s for a whole poll) and refuse responses over 2 MB. Of the responses only the fields listed above are kept; network interfaces, addresses, host names and NTP peers are not read into the snapshot at all.

**TLS.** The certificate is verified against the system roots and the host name. A device with a self-signed certificate (as a microSync has out of the box) fails that check: "Test now" (or `api test`) then shows the SHA-256 fingerprint of the certificate it presented. After comparing it with the one the device shows, pin it ("Trust this certificate" in the admin area, `--pin` on the CLI): from then on exactly that certificate is accepted and every other one refused. There is no switch that turns verification off. A pin belongs to its base URL; changing the base URL removes the pin and asks for the password again.

**The account.** Create an account on the device for TickTrace that can read state and nothing else (no configuration rights, no user management, no firmware), and use it only for the API. The satellite position query is a command in the API's terms: if the account may not run it, the poll still succeeds and the skyplot stays empty (the admin page says so).

**Status.** API errors never change a server's NTP status. The admin page shows the state of the last poll: "API: last OK", "unauthorized" (HTTP 401/403), "unreachable", "certificate not trusted" or "error", with the time and text of the last error.

**Public data.** Each data group can be public or private per server: receiver and satellites, antenna, system (CPU, RAM, power supplies), the skyplot and the signal environment; all five are public by default. A private group is left out of the public API, not only hidden on the page. The position follows the server's SNMP position flag and the serial numbers and firmware its identifier flag; without an SNMP block both stay hidden. The skyplot shows where the satellites are seen at a known time, which tells roughly where the antenna is: make it private if the position must stay private. The card shows the receiver, antenna, satellites, power and CPU/RAM as chips and in the device details, with charts of the antenna temperature and the satellites used per constellation; the server page has a receiver section with the used satellite numbers per constellation, the skyplot (north up, rings at 0°, 30° and 60° elevation, dots coloured by C/N0 from red at 25 dB-Hz to green at 50 dB-Hz and above, hollow grey when not locked), the C/N0 bars per constellation and the C/N0 of the last hour. Data older than three poll intervals is not shown.

**Endpoints:** `GET /api/v1/servers/{id}/device-api` (the latest snapshot with its time, age, poll interval and `stale`) and `GET /api/v1/servers/{id}/device-api/metrics?key=&idx=` (`series` per index; without `idx`, every index of the key). The metrics endpoint serves only `antenna_temp_c` (antenna group), `sats_used` (receiver group, `idx` the constellation in lower case or `total`), `cn0_mean` (skyplot group, mean C/N0 of the locked satellites per constellation) and `gnss_interference_db` (signal environment group, `idx` `l1`, `g1` or `b1`); every other key, and a key of a private group, answers 404. Servers without a device API source answer 404. The `temperature` and `satellites` graph types use the antenna temperature and the satellites used and in view from the device API for a server whose SNMP has none (a microSync has no SNMP temperature), and say so in the footer.

Notes from a microSync (meinbergOS 2026.07): the antenna board temperature equals `tempVal` × 10^−`tempExp` (`tempVal` 150, `tempExp` 2: 1.5 °C) and is also reported directly as `boardTemperature`, which TickTrace uses; supply voltage and current are shown in V and mA as the device's web interface shows them; the estimated time quality is a text such as `100 ns` and is stored parsed as a series. The receiver firmware shown (`versionLegacy`) is the receiver card's; the meinbergOS version itself is in `state/firmware`, which TickTrace does not read.

## Signal environment

For a server with a device API source TickTrace analyses the C/N0 of every tracked satellite for signs of RF interference, multipath or obstructions and spoofing. Every result is a deviation from **this site's own normal**, worded as what deviated and by how much ("C/N0 fell 8 dB on all signals for 3 observations", "Wideband interference suspected"), never as a verdict.

**Data.** Every poll's satellites (constellation, number, azimuth, elevation, C/N0, locked, and the raw pseudorange residual) are stored per satellite (`gnss_obs`, retention 90 days like the device API series, compressed after 7 days). The unit also keeps its own sky history (SKY1 files, one record about every 61 s); TickTrace reads the files not read completely yet, and always the one being written, every 30 minutes, so gaps between polls (and while TickTrace was down) are filled. The history only fills gaps: a record within 30 s of a poll is not stored, and a poll removes history rows within 30 s of it that were read first, so a minute is counted once. Satellites below the horizon and the unit's placeholder entries (elevation −91) are dropped. "Test now" in the admin area also says whether the sky history can be read; a unit without it is analysed from the polls only.

**Baseline.** The site's normal C/N0 is the median per constellation and sky cell (5° of elevation × 10° of azimuth) over a trailing window, 14 days by default (`ticktrace setting set gnss_baseline_days 3..30`, audited as `signal_env.set`). A cell needs 20 observations, else the median of its elevation bin stands in. It is recomputed hourly. Nothing is judged before 3 days of data exist; the server page says how far the learning has come ("needs 3 days of data; 1.2 days so far").

**Interference index.** Per observation and frequency group (L1: GPS, Galileo, SBAS, QZSS at 1575.42 MHz; G1: GLONASS around 1602 MHz; B1: BeiDou at 1561.098 MHz) the median of C/N0 minus baseline over the group's locked satellites at 15° elevation or more; at least 4 satellites, else no value. Stored as the device metric `gnss_interference_db` (`idx` `l1`, `g1`, `b1`).

**Events.** A group at or below **−6 dB for 3 consecutive observations** opens an event; it closes when every affected group has had **3 consecutive observations above −3 dB**. An event whose next observation is more than 15 minutes away is closed at its last one. Every group with data affected: "wideband interference suspected"; only some: "narrowband interference suspected (G1)"; only one group observed at all: "interference suspected (L1; no other band observed)". Each event records its start and end, the worst deviation, the groups, and whether locks or satellites used dropped at the same time (by at least 2 and 20 % against the 10 observations before). The dashboard card shows a warning chip while one is open ("C/N0 −8 dB · all signals").

**Sky map.** Per sky cell over the window (1, 7 or 14 days): the clear-sky reference is the 90th percentile C/N0 of the constellation's locked satellites in the same elevation bin across all azimuths, the deficit is reference minus the cell's median; with the observation count, the share locked and the RMS of the raw residuals (poll rows). A cell is **obstruction-like** with a deficit of 8 dB or more and fewer than 80 % locked, or under 50 % locked at all; **multipath-like** with a deficit of 3 dB or more and a residual RMS above twice the site's median cell RMS (site-relative, because the residual's unit is not documented). For GPS the **sidereal repeatability** is the median over satellites of the correlation of each satellite's C/N0 residual with its own residual one sidereal day (86 164 s) earlier: high means the pattern follows the geometry (fixed reflectors), low that it is random.

**Spoofing hints.** Each says "indication" or "no indication" with its numbers: the C/N0 spread of the qualifying satellites collapsing (interquartile range below 2 dB with 6 or more satellites, median over the last 5 polls); C/N0 no longer rising with elevation (rank correlation at or below 0.1 while the baseline's is 0.3 or more); the receiver position more than 50 m from its median over the window (only the distance is shown, never a coordinate); a step in Δ against the reference or ensemble (median of the last 15 minutes against the day before) beyond 3 times its uncertainty. None of them, alone or together, shows that the receiver was spoofed.

**Limits.** The receiver reports C/N0 in whole dB-Hz, once per poll (and about once a minute in the sky history), so a short burst between observations goes unseen. C/N0 reacts only to interference above the thermal noise floor; a weak jammer or a careful spoofer may change nothing here. The pseudorange residual's unit is not documented (u-blox receivers report 0.1 m) and is shown as raw. Obstructions and multipath also lower the baseline's cells, which is why the index compares with the cell's own normal. When the first baseline is ready, the observations since the start of its window are indexed afterwards, so past events can appear at that point. The indicators are no proof of anything; they point at times and directions worth a closer look.

**Public data.** The analysis is its own data group, "signal environment" (public by default; private in the admin area or with `--private signal-env`). While private, the endpoint and the metric key answer exactly like a server without a device API source, and the card shows no chip. The report carries no serial number, firmware or coordinate, but the sky map shows where the sky around the antenna is obstructed.

**Endpoint:** `GET /api/v1/servers/{id}/gnss-env?window=1d|7d|14d` (default `1d`): `learning`, `current` (index per group of the latest poll), `active_event`, `events` (newest first), `hints`, `sky` (`cells`, `worst_cells`, `worst_sats`, `coverage` with the share from polls and from the sky history and the gaps, `repeatability`), `timeline` (the index per group, the lowest value per 1, 10 or 20 minutes) and the `thresholds`.

## Comparison

For every epoch (64 s grid) TickTrace computes the offset of each server relative to another clock, in two modes. Both are always computed. The setting `comparison_mode` only chooses which one the public API returns when `mode` is not given.

- **reference** (default), label "reference server": common-view double difference, `Δ = θ_server − θ_reference`, with uncertainty `u_server + u_reference`. Both servers must have a sample whose burst centre lies in the same 10 s window of the epoch. If the reference has no sample, LI = 3 or a stratum outside 1-15, there is no value and the reason is `reference_unavailable`. There is never a fallback to another server.
- **ensemble**, label "ensemble median": `Δ = θ_server − median(θ)` over the healthy servers of the epoch. It needs at least 3 healthy servers, otherwise the reason is `ensemble_too_few`. For an even count the median is the mean of the two middle values; Δ itself is computed exactly and rounded half away from zero.

With a sub-epoch [measurement interval](#measurement-intervals) a server has several samples per epoch; the comparison uses the minimum-delay one inside the 10 s window and records the count.

A gap is a row with no value and a reason: `outside_window`, `unhealthy`, `overflow`, `duplicate_sample`, `no_sample` (a probe was attempted but produced nothing), `reference_unavailable`, `ensemble_too_few`.

**Common-view caveat.** A shared monitor clock error (drift, steps) is common to both θ values and cancels in Δ. Path asymmetry does not: when the servers are on different networks, the asymmetry differences remain in Δ. The API response for mode reference says so in its `note`.

```bash
t() { docker compose exec -T ticktrace /ticktrace "$@"; }
t setting get comparison_mode
t setting set comparison_mode ensemble      # or: reference
t retention show                             # series, current and default retention
t retention set ntp_request 3d               # preview: prints up to how many rows would be deleted, changes nothing, exits 1
t retention set ntp_request 3d --yes         # apply
t retention set agg_1h forever
```

Retention series: `ntp_request` (7 days), `ntp_sample`, `ntp_cycle`, `comparison`, `host_clock`, `snmp_poll`, `snmp_metric`, `snmp_state`, `ntp_req_rate` (90 days each), `agg_1m` (365 days), `agg_1h` (forever), `audit_log` (365 days, at least 90; the admin audit trail).

- **Durations** are Go durations (`720h`, `1h30m`) or whole days (`30d`). `forever` is accepted for `agg_1h` only.
- **Minimums:** 2 days for every raw series, 7 days for `agg_1m` (and for `agg_1h` when it is not forever), and `agg_1m` must keep at least as long as `ntp_sample`. The reasons are in the window set below; a value that breaks a rule is rejected with the reason.
- **Lengthening** a period applies at once. **Shortening** it prints "would delete up to N rows older than <duration> from <series>; re-run with --yes", changes nothing and exits 1; run it again with `--yes` to apply. Retention drops whole chunks, asynchronously, so the count is an upper bound and the rows go when their chunk does.
- **An invalid stored value** falls back to the default, with a warning in the log. `retention show` marks it as `invalid (<value>), using <fallback>`, and `retention set` can overwrite it (only the new value is validated).
- Chunks older than 7 days are compressed.

**Window set.** Data can arrive late: the collector's buffer flush after a database outage writes rows up to about 18 h old, and the comparer recomputes epochs up to 24 h old (the late-data horizon). The 1-minute aggregates refresh the last 26 h every minute, so late rows are aggregated too. The 1-hour aggregates are built from the 1-minute aggregates and refresh the last 3 days every 30 minutes. The retention minimums keep the source of every refresh window in place: raw data at least 2 days (more than 26 h), 1-minute aggregates at least 7 days (more than 3 days). Otherwise a refresh would rebuild buckets from deleted data and erase history.

**Upgrading to this version:** the first start applies the retention policies, so data beyond the default periods is deleted (for example `ntp_request` rows older than 7 days). The migration also backfills the aggregates over the whole history once, which delays this first start on a large database. The retention and compression policies are applied in the background after measurement has started; a failure is logged and retried at the next start.

Downsampled history lives in continuous aggregates of 1 minute and 1 hour. Each bucket has `n`, `min`, `max`, the mean (exact: stored sums, mean = sum/n rounded to 6 decimal places of a nanosecond) and the offset and delay of the minimum-delay sample.

Comparison aggregates are split per reference server. `GET .../comparison/agg` returns `{"mode", "label", "note" (mode reference only), "points"}`; each point has the bucket fields above and `ref_server_id` (the reference of mode reference buckets, shown only when that server is public, as on the raw endpoint; `null` for mode ensemble). After a reference change, the comparer recomputes recent epochs (the last 15 epochs, and older epochs of the last 24 h it heals) with the new reference, and aggregate buckets that contain rows of both references appear once per reference.

## Statistics

`GET /api/v1/servers/{id}/stats?series=&stat=&from=&to=` returns the time and frequency stability of one server's series.

- **`series`:** `offset` (the server's own offset), `delta_reference` or `delta_ensemble` (the comparison Δ of the two modes), or `snmp_refclock_offset` (the device's internal refclock offset, needs an SNMP target, otherwise 404).
- **`stat`:** `oadev` (overlapping Allan deviation), `mdev` (modified Allan deviation), `tdev` (time deviation, seconds) or `mtie` (maximum time interval error, seconds).
- **`from`, `to`:** RFC 3339 times. The default is the last 24 h ending at the start of the current 64 s epoch, so repeated default requests share one cache entry. A `to` after the start of the current epoch is clamped to it (no data exists later); a window that lies entirely after it is rejected with `400`. The range is at most 3660 days.
- **Response:** the labels `series`, `stat`, `domain` (`monitor`, or `device_internal` for the SNMP series), `source` (`raw` or `agg_1h`), `tau0_s`, `tau0_original_s`, `decimated`, `n` (non-gap phase samples), `gaps`, `ci_level`, `approximate`, `interval_inferred`, `history_sparse`, `raw_capped`, `ref_server_id`, and `points`. Each point has `tau_s`, `value`, `terms` (valid terms), and `ci_lo`, `ci_hi`, `edf`, `alpha`, `alpha_raw`, `alpha_reused`, `alpha_clamped` (the CI fields are null when no interval is defined). `alpha` is the identified noise type used for the interval; `alpha_raw` is the identification before clamping to [-2, 2], `alpha_clamped` says it was clamped, and `alpha_reused` says it was taken from the previous τ because identification failed (fewer than 32 decimated points, or an undefined lag-1 autocorrelation). Short windows therefore reuse α at the larger τ.
- **`ci_level`** is exactly erf(1/√2) = 0.6826894921370859, the one-sigma interval.
- **Phase series.** Offsets and Δ are phase data in seconds on the 64 s epoch grid (per epoch the minimum-delay sample). A cycle without a value is a gap (NaN). Gaps are never interpolated. Exception: the offset series of a server probed only at a sub-epoch interval within the window is placed on that interval's grid (τ0 = 1 to 32 s, the real sampling interval; per grid cell the minimum-delay sample). If the window mixes sub-epoch intervals, τ0 is the longest and `tau0_original_s` the shortest. Δ exists once per epoch, so Δ series keep τ0 ≥ 64 s.

How the numbers are made (decisions of this release):

1. **Gaps are skipped, not filled.** A term of a statistic that touches a gap is left out, and the statistic divides by the number of valid terms. For OADEV this is allantools `gradev`.
2. **τ points** are octaves (τ0·2^k). OADEV, MDEV and TDEV run to N/4 samples, MTIE to N/2. A τ with fewer than 10 valid terms is not returned.
3. **Confidence intervals on gapped data are approximate.** The degrees of freedom use the number of non-gap samples, and the noise type is identified on the pairs that are present. The response sets `approximate` whenever the series has a gap.
4. **Series source.** A window inside raw retention uses the raw epoch series (τ0 from 64 s). Other windows use the 1-hour aggregate (`source: agg_1h`, τ0 3600 s): per hour the value with the minimum delay (for the Δ series, the value with the minimum uncertainty). Inside raw retention, raw is used when raw data reaches back to the window start, or when no older aggregate exists (a young server). A window spanning more than 200 000 epochs (about 148 days), or for a sub-epoch offset series more than 200 000 slots of its shortest interval (about 2.3 days at 1 s, 4.6 days at 2 s), uses `agg_1h` even inside raw retention and is labelled `raw_capped: true`, so a raised retention cannot make one request read millions of raw points. The 1 min aggregates are not used because 60 s buckets on a 64 s grid leave periodic holes.
5. **Interval changes are decimated, not averaged.** If the probe interval multiplier changed inside the window, τ0 is the largest interval and the series keeps the grid points of the most populated residue class. `tau0_original_s` is the finest interval, `decimated` says they differ. The collector records each cycle's multiplier; for history from before that column existed the spacing is inferred and `interval_inferred` is true.
6. **SNMP refclock offset** (`snmp_refclock_offset`, LANTIME-NG devices) comes from the device's decimal-millisecond string, parsed exactly, and is placed on the target's poll interval in bins that start at the window start (first value per bin, empty bins are gaps). It is a separate domain (`device_internal`) and is not comparable with the monitor-measured series. History from before the poller stored the integer value is absent: `history_sparse` is true when no value lies shortly before the window start.

Notes:

- **Reference changes.** If the reference server changed inside the window, the Δ series uses the dominant reference only and reports it in `ref_server_id` (null when that server is not public).
- **Caching and load.** Results are cached until the server's latest sample, comparison or SNMP time changes; a window ending more than the late-data horizon in the past is final. Identical concurrent requests share one build and at most two builds run at once. A request that finds no free slot within 10 s gets `503` with `Retry-After: 5` (`statistics busy`). It does not occur in normal use.
- **`agg_1h` timing.** Each hourly value is placed at the start of its bucket, but the sample it comes from can lie anywhere in that hour, so its time is uncertain by up to 3600 s. With a frequency offset y this adds up to |y|·3600 s of phase noise per point, which dominates short-τ values of a series with a noticeable frequency offset. Read `agg_1h` values at short τ accordingly.
- **`agg_1h` and long probe intervals.** The hourly series always has τ0 = 3600 s. If a server's probe interval is longer than an hour, most hourly buckets are empty and show up as gaps.
- **Limits of interval inference.** `ntp_cycle` is kept as long as its retention allows. If it is shorter than the samples, τ0 for older windows is inferred from the sample spacing. With mixed multipliers and a reference back-off between 1 and the multiplier, a residue class can be only partly filled; the holes count as gaps. A Δ exists only in epochs where both sides were probed, so its spacing can be coarser than the server's own: for `delta_reference` the reference's recorded multipliers (its real spacing, RATE back-off included) count towards τ0 together with the server's; for `delta_ensemble` the spacing is not recorded and is taken from the most frequent spacing between the Δ epochs present (a power of two up to 128 epochs, ties to the smaller, never finer than the server's own multiplier); a mixed ensemble cadence therefore stays on the finer grid and its missing points count as gaps, and `interval_inferred` is always true for a raw ensemble series. The raw path is capped at 200 000 epochs per window (see Series source); a longer window uses `agg_1h` and sets `raw_capped`.
- **SNMP bins** start at the window start, so poll jitter can put two polls in one bin and leave the next bin empty.
- **SNMP poll-interval changes** inside the window are not handled: the target's current poll interval is used for the whole window. Older data polled on a finer grid then shares bins (only the first value per bin is kept), and data polled on a coarser grid shows up as gaps.

## Server status

Once per 64 s epoch, 30 s after the epoch start (after the comparer), the service evaluates every enabled server as of the completed epoch. A server's status is the most severe state that applies:

| State | Condition |
|---|---|
| `refused` | kiss-o'-death DENY or RSTR received (probing stops until the server is re-enabled) |
| `unreachable` | the latest attempted cycle gave no usable sample and no kiss-o'-death RATE (a RATE reply means the server answered) |
| `unsynchronized` | the latest sample has LI = 3 or stratum 16, or the device (SNMP) reports NTP state `notSynchronized` (MEINBERG-OS: `notSync`) or its primary refclock `notSynchronized` |
| `rate_limited` | kiss-o'-death RATE received: probing is backed off (also when the latest cycle ended in RATE without a sample) |
| `refclock_degraded` | a synchronized refclock whose substate is not a synchronized value (it ends in `Sync`, or is `mrsSyncE`; `notAvailable` means the clock type has no substate), or no refclock with usage `primary`. Pending device alarms are listed on the card but do not change the status: they are system-wide notifications (for example SyncMon alerts about other time sources), not the refclock's state |
| `outside_limit` | an operator limit is exceeded, proven including uncertainty (policy, not a protocol fault) |
| `synchronized` | none of the above |

A change of state or reason is stored as a `status_event` row stamped with the evaluation time; an unchanged status writes nothing. Disabled servers are not evaluated; their public status is `disabled`, with no "since" time. A server with no stored status and no attempted cycle in the last two probing intervals (plus one epoch), such as one just added, gets no status until its first cycle has run; the dashboard shows "no status yet" for it. A gap on the monitor's side is not a fact about the server: a server with a stored status but no cycle in its window (monitor outage, collector stall) keeps its state. The Δ checked against a sample is the comparison of that sample's own epoch; if it is missing, the offset limit uses θ. After a backward clock step, no change is written for a server until the clock passes its newest stored event. Device data counts only for a server with an SNMP target and when its latest snapshot is at most 3 poll intervals old; status is never judged from stale device data.

**Operator limits** are optional per server (`limit_offset_ns`, `limit_root_dist_ns`, `limit_delay_ns`, `limit_temp_c`, all empty by default; the admin UI sets them):

- **Offset:** applies to |Δ| of the configured comparison mode (latest epoch, with its u) when the server has a Δ value. Δ removes the monitor clock's own error, so a breach then points at the server, not at the monitor. Without a Δ value (the reference server itself, or a comparison gap) it applies to |θ| with u = the sample's uncertainty. The two are never both checked, and the status reports which one was used (`theta`, `delta_reference` or `delta_ensemble`). The limit is exceeded only when |v| − u > limit. A value with |v| − u ≤ limit < |v| + u is reported as within uncertainty of the limit, not as a breach.
- **Root distance** (root delay / 2 + root dispersion), **δ** and **device temperature** (whole °C) are compared directly (value > limit). The root distance is self-reported by the server, δ is measured directly, and the temperature is a device reading, so none of them carries an uncertainty of ours.

## Public dashboard

The binary serves the dashboard on the same port as the API. Routes:

| Route | Content |
|---|---|
| `/` | The clock, one card per public server, the graphs (offset history, Δ, requests/s, device refclock offset, stability) and the admin-defined links and texts |
| `/server/{id}` | One server: its card, the current status with its reason, the status timeline of the last 7 days and the same graphs |
| `/compare` | Δ of all public servers overlaid, and the correlation matrix of Δ (Pearson r per pair with N; fewer than 10 pairs give n/a) |
| `/clock/{face}` | Full-screen kiosk clock for wall displays (below) |

The header has a theme switch (system, dark, light), kept per browser. Faces, the default face, the analog mode, the LED colour, the beep parameters, the display timezone and the site title are settings (see Dashboard settings). Links are managed with `ticktrace link add <title> <url> | list | remove <id> | move <id> <position>`, texts with `ticktrace text add` (Markdown on stdin) and the same `list`, `remove` and `move`. The server renders the Markdown with raw HTML disabled.

On the dashboard every face shows UTC; the line below shows the local time in the display timezone (`display_tz`, else the visitor's browser timezone) without milliseconds. Clicking (or tapping, or pressing Enter or Space on) the clock face shows it full screen in the kiosk view; leaving full screen returns to the dashboard.

### Kiosk URLs

`/clock/digital`, `/clock/analog` and `/clock/led` show one face full screen. `/analog`, `/led` and `/digital` are short addresses of the same views and take the same query options. A face that is unknown or not enabled falls back to the default face. Query options:

| Option | Values | Default |
|---|---|---|
| `tz` | an IANA timezone, e.g. `Europe/Berlin` | `display_tz`, else the browser timezone. An invalid name is ignored |
| `seconds` | `0`, `off`, `false`, `no` hide the seconds | shown |
| `beep` | `1`, `on`, `true`, `yes` show a "Tap to enable beep" button | off |
| `theme` | `dark` or `light` (wins over the stored choice) | the visitor's stored choice, else the system setting |

The `seconds` and `beep` values are case-insensitive; any other value counts as the default. Example: `/clock/analog?tz=Europe/Berlin&seconds=on&theme=dark&beep=1`.

All kiosk faces show the time in the chosen timezone. The kiosk holds a screen wake lock while it is visible and requests it again after the page becomes visible. Browsers grant it only in a secure context (HTTPS, or `localhost`), so elsewhere over plain HTTP a small note says so. The page reloads itself once a night at 03:17:23 in the kiosk's timezone, as soon as it has been open for more than 12 hours, so a wall display picks up new versions.

### Minute beep

The beep is off by default. Browsers start audio only after a user action, so it needs one click (on the dashboard) or one tap on "Tap to enable beep" (kiosk with `beep=1`). It plays short beeps at :55 to :59 and a long beep that starts on the minute (defaults: 100 ms and 500 ms at 1 kHz; settings `beep_*`). The beeps are scheduled on the Web Audio clock from the corrected time, only while the clock is synchronised or stale. A beep that would start more than 3 ms late is skipped, never played late. The label next to the button names the latency correction in use:

| Label | Meaning |
|---|---|
| `audio latency compensated (output timestamp)` | mapped through `getOutputTimestamp()`, which already includes the output latency |
| `audio latency compensated (outputLatency)` | mapped through `currentTime` minus the reported `outputLatency` |
| `audio latency uncompensated` | the browser reports neither, so the beep is late by the device's output latency |
| `audio latency too high to compensate` | the measured latency is above 1 s, so nothing is scheduled |
| `audio suspended — tap to resume` | the browser or the OS suspended audio |
| `audio not available in this browser` | no Web Audio |

### What the clock shows, and what it claims

- **Source.** The clock shows the monitor host's clock (the time of the machine TickTrace runs on), corrected for your network link. It does not correct the host's clock against the reference server or UTC. That is the job of the host's own NTP client. The dashboard shows no warning based on the host kernel's synchronisation flag: that flag is not set where no NTP daemon disciplines the kernel TickTrace runs on (for example inside Docker Desktop's VM), whatever the clock's actual error, so it says nothing reliable about the time shown. The host clock state the kernel reports is shown on the admin measurement health page; a reading older than three epochs (192 s) counts as no reading.
- **Correction.** The browser runs NTP-style exchanges with the host over a WebSocket: 8 when the page opens, then 4 every 60 s. It uses the one with the smallest round trip. The page states "Clock shows the monitor host's time, corrected for your network link (±u)".
- **The ± value** is a bound on the error of the displayed time against the host clock. It is half the round trip of the selected exchange (which bounds any path asymmetry), plus the browser's timer resolution (measured when the page opens; typically 0.1 ms in Chrome and 1 ms in Firefox and Safari). From then on it grows by 100 ppm of the time since that exchange. 100 ppm is a typical oscillator tolerance: an assumed bound on how fast the browser's clock may drift from the host's, not a measurement of your machine. The bound therefore rises by up to 6 ms between two periodic bursts and drops again after each one.
- **States.** Until the first exchange completes, and again when the page becomes visible after being hidden or the device clock jumps, the clock shows your device's own time, dimmed and without milliseconds, labelled "synchronising…" or "re-synchronising…". After 2 minutes without a successful exchange it is marked stale, and the ± keeps growing. The page uses its last correction; it never shows a corrected value it cannot bound.
- **Your device.** "Your device: offset" is your device clock minus the corrected time (positive means your device is ahead), with its own ± (including 0.5 ms because the device clock is read in whole milliseconds).
- **Not claimed.** The clock is not a traceable time source, and the milliseconds are not more precise than the ±. The display also updates only once per screen frame (about 17 ms at 60 Hz). The beep is as accurate as the browser's latency report.

## Embeddable graphs

TickTrace renders graphs as PNG images on the server, at stable addresses, for embedding in other pages (a wiki, a status page, a forum signature). A graph is a stored **definition**: a slug (its name in the address), a type, the servers it shows, a default time range, a title, and whether it is public.

### Defining a graph

In the admin area, **Graphs** lists the definitions and has a form to add one. The page of a definition shows a preview (also of a graph that is not public: the preview is rendered for the signed-in administrator only), the embed snippet of a public graph, and panels to rename and delete it. The form marks servers that do not fit the chosen type; the server decides and its message appears at the field.

On the command line:

```bash
docker compose exec ticktrace /ticktrace graph add --slug lab-offset --type offset --servers 1,2 --range 7d --title "Lab offset" --public
docker compose exec ticktrace /ticktrace graph list
docker compose exec ticktrace /ticktrace graph rename lab-offset site-offset
docker compose exec ticktrace /ticktrace graph remove site-offset
```

`--servers` takes server ids (`ticktrace server list`). Without `--public` the definition exists but is not served. Changing type, servers, range, title or visibility of an existing definition is done in the admin area.

Rules, the same in both places:

- The slug is 1 to 64 characters of `a-z`, `0-9` and `-`, and unique.
- A graph names 1 to 16 servers, each once. `stability` takes exactly one. `comparison` needs at least one server that is not the reference. `req_rate`, `refclock_offset`, `temperature` and `satellites` need servers with an SNMP target.
- The default range is one of `1h`, `24h`, `7d`, `30d`, `1y` (default `24h`).
- The title is at most 200 characters, without control or invisible formatting characters. It is drawn into the image.
- Only servers that are shown on the public dashboard are drawn. A server of the definition that is not public is left out of the image, and its name is not printed.

**Renaming changes the address.** The old address answers 404 from that moment, so every page that embeds it shows a broken image until its snippet is updated. The admin area warns before a rename and the CLI says so after it.

In the admin API, a change (`PATCH`) and a rename name the `version` of the definition they are based on (in the body or as `If-Match`). If someone else has changed the definition since, the answer is 409 `version_mismatch` and nothing changes; the page then offers to reload.

### The image address

```
/graph/<slug>.png?range=7d&w=2000&h=1200&theme=dark
```

| Parameter | Values | Default |
|---|---|---|
| `range` | `1h`, `24h`, `7d`, `30d`, `1y` | the definition's default range |
| `w` | width in px, 320 to 2000 | 2000 |
| `h` | height in px, 200 to 1200 | 1200 |
| `theme` | `dark`, `light` | `dark` |
| `bands` | `0`, `1` | `0` |

`bands` applies to offset and comparison graphs with several servers. By default they draw the lines only and the y scale fits the lines, so differences between servers stay readable when their uncertainty is much larger; the footer says that the bands are omitted, and the legend gives each server's last value ± u. With `bands=1` the ± u bands (raw data) or min–max bands (aggregated data) are drawn too, faintly, and the scale includes them. A graph of a single server always has its band.

A malformed query, an unknown value or a size out of bounds is answered with 400 and a text that says what is allowed. The image is never resized silently. Parameter names other than these five are ignored.

To embed a graph, use an `img` element with the full address:

```html
<img src="https://clock.example.org/graph/lab-offset.png?range=7d&amp;w=2000&amp;h=1200&amp;theme=light" width="2000" height="1200" alt="Lab offset">
```

The gallery at `/graphs` shows every public graph with controls for range, theme and size and a snippet to copy; the page of a public graph in the admin area has the snippet too. `GET /api/v1/graphs` lists the public definitions as JSON.

**Private definitions.** A definition that is not public is not in the gallery or the list, and its address answers 404, the same answer as for a slug that does not exist. Only the admin preview (`/api/admin/graphs/<slug>/preview.png`, behind the admin session, never cached, not embeddable elsewhere) shows it.

### Caching and load

- An image is rendered at most once every 60 seconds per combination of slug, range, size, theme and bands. Within that time every request gets the same bytes, so **an embedded graph is at most about 60 s behind the data**, plus whatever a cache between TickTrace and the reader adds within the limits below.
- A change to the definition, or to a server's label, visibility or reference flag, takes effect with the next request, not after 60 s.
- Responses carry `Cache-Control: public, max-age=60` and `Age` (seconds since the image was rendered). A cache that receives an image rendered 50 s ago may keep it for 10 s more, so the 60 s hold across caches.
- The `ETag` is the SHA-256 of the PNG. A request with `If-None-Match` (or `If-Modified-Since`) for an unchanged image is answered `304 Not Modified` without a body. `HEAD` is served.
- At most two images are rendered at a time, a limited number of others wait for a few seconds, and identical requests share one render. When that is not enough the answer is **`503 Service Unavailable` with `Retry-After: 5`** and a short text, never a late or partial image. A browser shows a broken image then; the next page load gets the graph.
- Error responses (400, 404, 503) are plain text and are not cached.

### Embedding from other sites

The image responses are made for hot-linking: they carry `Cross-Origin-Resource-Policy: cross-origin` and no frame restriction or Content Security Policy, so an `img` element on any site, and a page framed anywhere, can show them. They also carry `X-Content-Type-Options: nosniff` and `Referrer-Policy`. This applies to `/graph/` only; the pages of TickTrace itself, the gallery included, keep their own headers (see Reverse proxy and Administration), and the admin preview has the admin headers. Behind a reverse proxy, let `/graph/` pass through with its headers unchanged; a proxy cache may store the images, since the responses say for how long.

### What each type shows

Every image says what it shows in a footer: the site, the time range, the render time in UTC, and notes that belong to the type. Lines and bands are never drawn across missing data; the number of gaps is printed.

| Type | Shows | Stated in the image |
|---|---|---|
| `offset` | The offset θ of each server as this monitor measures it: individual values with their uncertainty band, or for longer ranges the minimum-delay value with the band from lowest to highest | What the band means; gaps |
| `comparison` | Δ = θ of each server minus θ of the reference server (or of the ensemble median, by the comparison mode) | The base of the comparison by name (a reference that is not public is not named); that a monitor clock error common to both cancels and path asymmetry does not; a change of reference inside the range |
| `req_rate` | NTP requests per second served by the device, averaged over each SNMP poll interval | That the value is the device's own count |
| `refclock_offset` | The offset of the device's reference clock | That the device reports it over SNMP and this monitor does not measure it |
| `temperature` | The device temperature in °C; for a server without one over SNMP, the antenna board temperature from the device API | That it is reported over SNMP, or by the device API |
| `satellites` | Satellites good and in view, per receiver (from the device API, used and in view over all constellations, when SNMP has none) | Which line is which, and the source |
| `stability` | The time deviation TDEV of the offset of one server over averaging time τ, on log-log axes with confidence intervals | The number of values N, the basic interval τ0, the gaps, the confidence level; values that cannot be drawn on a log axis are left out and counted; an inferred interval, sparse history or a range too long for raw values is noted |

A graph for which there is no data in the range says "No data in this range". For an SNMP type, a device profile that has not been verified against hardware is named as such in the footer.

## Administration

The admin area is at `/admin`: servers with their SNMP settings and a test, the definitions of the embeddable graphs, comparison mode and dashboard settings, links and text, retention, admin accounts, the audit log, measurement health, and the signed-in user's own account (password, two-factor authentication, recovery codes, sessions). Its API is under `/api/admin/`; the pages and the API are one area with one set of rules, described here.

### Setup

- **HTTPS at the proxy is required.** The session cookie is `__Host-tt_session` (`Secure`, `HttpOnly`, `SameSite=Strict`), and a browser that gets it over plain HTTP drops it, so signing in appears to do nothing. TickTrace itself speaks plain HTTP; terminate TLS in a reverse proxy (see [Reverse proxy](#reverse-proxy)) and keep the application port reachable only through it.
- **`TICKTRACE_PUBLIC_ORIGIN`** (e.g. `https://clock.example.org`) names the address users reach TickTrace at. The admin area's cross-site check trusts it, so it does not depend on the proxy passing `Host` through, and it is added to the CSP `connect-src` for the time WebSocket. Set it.
- **`TICKTRACE_TRUSTED_PROXIES`** lists the proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` TickTrace believes. Without it every request appears to come from the proxy's address, so the client address in the audit log is the proxy's, the per-client sign-in limits below are shared by all clients, and the per-client cap on time WebSocket connections (`TICKTRACE_WS_PER_CLIENT_MAX`, 8 by default only when proxies are trusted) is off. `X-Forwarded-Proto: https` is also what lets `TICKTRACE_HSTS` send its header.
- **HSTS** is opt-in: `TICKTRACE_HSTS=1` sends `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`, no `preload`) on requests a trusted proxy reports as HTTPS. Usually the proxy sends HSTS itself.
- **Framing.** The admin area can never be framed (`frame-ancestors 'none'`, `X-Frame-Options: DENY`). `TICKTRACE_FRAME_ANCESTORS` only sets who may embed the public pages; the default is `'self'`.

### First admin

Set `TICKTRACE_ADMIN_USER` and `TICKTRACE_ADMIN_PASSWORD_FILE` (or `TICKTRACE_ADMIN_PASSWORD`) for the first start. The account is created only while there is no admin account at all (several instances starting at once still create one), and its password must be changed at the first login: until then the admin area allows nothing but changing the password and signing out.

Afterwards the variables are ignored. Remove them: the log warns at every start while they stay set, and a password left in the environment is a secret kept for nothing. Prefer the password file (for example a Docker secret) to the variable; the file is not read once an admin exists.

The first password must meet the [password policy](#passwords), or the start is refused. `TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1` accepts a weaker one (the first login still forces a compliant password). It is a development switch, logged as a warning at every start. **Never set it in production.**

### Passwords

At least 15 characters (counted after Unicode NFC normalisation), at most 1024 bytes, no composition rules (no required digits or symbols), not on the bundled list of commonly used passwords, and not mostly made of `ticktrace`, the username or the site title. A new password must differ from the current one. A rejection says why. Passwords are stored as argon2id hashes (64 MiB, 3 passes, 4 lanes).

### Two-factor authentication

Optional per account, with any authenticator app (TOTP: 6 digits, 30 s steps, SHA-1).

- **Enrol** in the account page: enter the current password, add the account to the authenticator app (the page shows a QR code) and confirm with a code from the app. The 10 recovery codes are shown once, at that moment; store them somewhere safe.
- **Signing in** then asks for a code after the password. The current and the previous 30 s step are accepted, and a code works only once. A recovery code can be used instead of a code from the app; each recovery code works once.
- **Regenerate** the recovery codes with the current password and a code from the app. The 10 new codes are shown once and every old one stops working, used or not.
- **Disabling** needs the password and a code.

**If both the authenticator and the recovery codes are lost**, the operator removes two-factor authentication from the account with `ticktrace admin reset-2fa <user>` (see [Failed sign-ins, lockout, unlock and reset](#failed-sign-ins-lockout-unlock-and-reset)); the next sign-in asks for the password only, and the user can enrol again. `ticktrace admin reset-password` and another admin setting a new password both leave two-factor authentication in place. Keep the recovery codes where the authenticator is not.

### Failed sign-ins, lockout, unlock and reset

After each consecutive failed attempt (password, code or recovery code) the account waits 1 s, doubling per failure up to 15 min; the 50th consecutive failure locks it. A success resets the count. Each attempt is claimed against the account before it is checked, so parallel attempts cannot get around the delay or the lock. Every failure gets the same `invalid credentials` answer, whether the account exists, is locked or is waiting. The prompts for the current password and a code inside a session (changing the password, enrolling or disabling two-factor authentication, regenerating recovery codes, creating an account or setting another user's password) count against the same counter, delay and lock, so a stolen session cannot be used to guess the password unthrottled.

In addition each client address (IPv6: per /64) may make 10 credential attempts at once and then one every 6 s, and open 30 login sessions at once and then one every 2 s; beyond that it gets 429. This is why `TICKTRACE_TRUSTED_PROXIES` matters behind a proxy.

A locked account stays locked until someone lifts it; waiting does not help.

**Anyone who knows an admin username can keep that account waiting, and lock it after 50 attempts**, without knowing the password: the delay and the lock belong to the account, not to the attacker. This is by design (the alternative is unthrottled guessing). `ticktrace admin unlock <user>` or another admin recovers the account, and admin usernames that are not obvious (not `admin`) make it harder to aim at one.

- **By another admin**, in the users page: Unlock, or set a new password (this also unlocks the account). Setting a password ends that account's sessions and requires a change at the next login.
- **By the operator**, inside the container (`-T` so that stdin is piped):

  ```bash
  printf '%s\n' "$NEW_PASSWORD" | docker compose exec -T ticktrace /ticktrace admin reset-password <user>
  docker compose exec ticktrace /ticktrace admin unlock <user>
  docker compose exec ticktrace /ticktrace admin reset-2fa <user>
  ```

  `reset-password` reads the new password as one line from stdin (it is echoed on a terminal), checks it against the policy, requires a change at the next login, clears a lockout and ends the user's sessions. `unlock` clears a lockout and the failure counter. `reset-2fa` removes two-factor authentication from the account (the TOTP secret, an unfinished enrolment and the recovery codes) and ends its sessions; the password stays. None of them re-enables an account an administrator disabled, and only `reset-2fa` touches two-factor authentication. All three are written to the audit log with the actor `cli`.

### What the admin area manages

- **Servers:** add, edit, enable, disable and remove NTP servers (host, port, label, visibility, reference flag, interval, operator limits); the SNMP target of each (credentials are write-only: they are stored encrypted and never shown again); the device API source of each (see [Device API (meinbergOS)](#device-api-meinbergos), with its own test and certificate pinning); and **Test now**, which runs one NTP burst and one SNMP poll and shows the raw result without storing it. A test is allowed for a server once every 10 s, one at a time. Changing a server's host or port **clears its stored SNMP credentials** and disables its SNMP polling until they are entered again, so credentials entered for one address are never sent to another; the page says so.
- **Graphs:** the definitions of the embeddable images: add, edit, publish or hide, rename and delete, with a preview and the embed snippet (see Embeddable graphs).
- **Comparison mode, dashboard settings, links and text:** the same settings as the `setting`, `link` and `text` commands.
- **Retention:** the same series and floors as `ticktrace retention`, with a preview before a shortening is applied. The audit log keeps at least 90 days.
- **Users:** create, disable, enable, unlock, delete, set a password. An account cannot disable, delete or set the password of itself here (own password: account page), and the last enabled, unlocked admin cannot be disabled or deleted. Creating an account and setting another user's password need the acting admin's own current password (and a code, if the admin uses two-factor authentication); the new user must change the password at first login.
- **Audit log** and **measurement health** (network mode, timestamping, host clock, SNMP errors, kiss-o'-death events), both read-only.

### Audit log

Every sign-in step, logout, password and two-factor change, lockout, rejected cross-site request, first rate-limit hit of a client, bootstrap, `ticktrace admin` command and every change made in the admin area is recorded, and so is every change made with the `server`, `snmp`, `api`, `setting`, `retention`, `link`, `text` and `graph` commands (actor `cli`, with the admin area's action names such as `server.create` or `dashboard.set`; their read-only subcommands `list`, `get`, `show` and `test` are not recorded): time, actor, client address, user agent, action, object, result and reason, with a before/after diff for changes. A change gets a "requested" entry before it runs and an entry with the outcome after it; if the first cannot be written, the change is not made. Entries are also written as JSON log lines.

Passwords, codes, recovery codes, two-factor seeds, SNMP credentials, device API passwords, session tokens and attempted unknown usernames are never recorded; a changed secret shows as a marker only. The table is append-only: the database refuses updates, deletes and truncation, and only retention removes old chunks (365 days by default, never below 90; see `audit_log` under Comparison).

### Security model in brief

- **Sessions** are server-side with a random token in the cookie. They end after 30 minutes without a request or 12 hours after sign-in, whichever comes first; the half-finished sign-in between password and code expires after 5 minutes. The token is replaced at sign-in and when the password changes, which also ends the user's other sessions. Disabling or deleting an account ends its sessions.
- **CSRF** is defended in layers: Fetch Metadata and `Origin` checks (the public origin is trusted), a per-session token in the `X-CSRF-Token` header on every state-changing request, and `SameSite=Strict`. Rejections are audited.
- **Headers.** Admin responses are never cached and never framed, and carry `X-Content-Type-Options`, `Referrer-Policy` and `Permissions-Policy`. The Content Security Policy is **enforced** and allows only the application's own files, with its inline script allowed by hash: no inline styles, no third-party hosts. `TICKTRACE_CSP_REPORT_ONLY=1` sends it as `Content-Security-Policy-Report-Only` instead, to debug a blocked resource (the `frame-ancestors` rule stays enforced, and the log warns at every start).
- **Secrets** at rest: SNMP credentials and device API passwords are encrypted with `TICKTRACE_SECRET_KEY` and never returned by any endpoint or written to the logs.

### Trying it locally

Put a TLS proxy in front, also on your own machine. Plain `http://localhost:8080` is not a reliable test: Chromium 156 and Firefox 157 accept the cookie there, WebKit 27.2 (the engine of Safari, measured as the Playwright build on Linux) does not, and no browser accepts it over plain HTTP under any other host name. With Caddy and its internal CA, next to the compose stack:

```
caddy reverse-proxy --from https://localhost:8443 --to http://localhost:8080 --internal-certs
```

Then open `https://localhost:8443/admin` and accept the certificate of Caddy's local CA (or trust it with `caddy trust`). Set `TICKTRACE_PUBLIC_ORIGIN=https://localhost:8443` for the check to match. For a local first admin, `TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1` is acceptable, on your own machine only.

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

## API

- `GET /healthz`
- `GET /api/v1/servers` (the public servers: `id`, `label`, `is_reference`, `interval_s`, `state`, `snmp`, `device_api`; a server's host and port are private and appear in no public response, only in the admin API)
- `GET /api/v1/servers/{id}/samples?from&to`
- `GET /api/v1/servers/{id}/samples/agg?bucket=1m|1h&from&to` (1m: at most 31 days; 1h: at most 3660 days)
- `GET /api/v1/servers/{id}/comparison?mode=reference|ensemble&from&to` (mode defaults to the `comparison_mode` setting)
- `GET /api/v1/servers/{id}/comparison/agg?bucket=1m|1h&mode&from&to`
- `GET /api/v1/servers/{id}/stats?series=offset|delta_reference|delta_ensemble|snmp_refclock_offset&stat=oadev|mdev|tdev|mtie&from&to` (see Statistics)
- `GET /api/v1/config` (public settings, currently `comparison_mode`)
- `GET /api/v1/dashboard` (dashboard settings, links, rendered texts, and `host_clock: {available, synced, maxerror_us, as_of_ns}`; `as_of_ns` is the newest reading's time, and a reading older than 192 s is reported with `available` and `synced` false)
- `GET /api/v1/health/measurement`
- `GET /graph/{slug}.png?range=1h|24h|7d|30d|1y&w=320..2000&h=200..1200&theme=dark|light&bands=0|1` (a public graph definition as a PNG that may be hot-linked and embedded anywhere; cached for 60 s; an unknown and a non-public slug get the same 404)
- `GET /api/v1/graphs` (the public graph definitions; the page `/graphs` shows them with an embed snippet each)
- Admin API under `/api/admin/` (session and CSRF token required; see Administration), including the graph definitions: `GET`/`POST /api/admin/graphs`, `GET`/`PATCH`/`DELETE /api/admin/graphs/{slug}`, `POST /api/admin/graphs/{slug}/rename` and `GET /api/admin/graphs/{slug}/preview.png` (see Embeddable graphs)
- SNMP endpoints: see the SNMP section; device API endpoints: see [Device API (meinbergOS)](#device-api-meinbergos); signal environment: see [Signal environment](#signal-environment)

## Development

Go 1.26 is required. A shell with `GOTOOLCHAIN=local` must `export GOTOOLCHAIN=auto` first.

```bash
make test         # unit tests on the host
make test-linux   # full suite in a Linux container (kernel timestamp tests)
make test-db      # store, comparer, graph and admin tests against a throwaway TimescaleDB container
make db-image-check  # the database image is pinned to the same digest everywhere
make notices-check  # THIRD_PARTY_NOTICES is current (needs make web first)
```

### Web frontend

The public dashboard is a Svelte 5 + Vite + TypeScript app in `web/` (Node 22). The Go binary embeds the build.

```bash
make web        # npm ci and vite build into internal/web/dist/app (git-ignored)
make web-test   # svelte-check and the unit tests
make e2e        # Playwright tests against the app in docker compose
make build      # embeds whatever is in internal/web/dist
```

`internal/web/dist/index.html` is a committed placeholder, so `go build` and `go test ./...` work without Node. `web.Dist()` serves `dist/app` when it contains an `index.html`, else the placeholder. A build never modifies a tracked file, and the Docker image builds the frontend in a Node stage before the Go build. For frontend work, `npm run dev` in `web/` serves the app on Vite's port and proxies `/api` (including the time WebSocket) to a TickTrace on `127.0.0.1:8080`.

`make e2e` uses its own compose project (`ticktrace-e2e`; another name with `make e2e E2E_PROJECT=name`, so runs in several checkouts stay apart) with a throwaway database and a private network. The admin tests reach the app through a Caddy TLS proxy inside that network, with a test-only admin account that exists for the run. It publishes no ports, so it runs beside the development stack, and it removes only its own containers and volumes afterwards. The Playwright runner gets the Docker socket because one test stops and restarts the project's app container to check the WebSocket reconnect; that test finds the container by its compose labels and touches no other container. The `@playwright/test` version in `web/e2e/package.json` must equal the tag of the `mcr.microsoft.com/playwright` image in `web/e2e/compose.yaml`. The bundled font and its licence are listed in `web/THIRD_PARTY.md`.

## Credits

TickTrace is written and maintained by Bjoern Heller ([Sixtopia.net](https://sixtopia.net), GitHub [@techniker](https://github.com/techniker)).

It stands on the work of others:

- **Time and measurement:** the NTP specification (RFC 5905) and the NTP best current practices (RFC 8633); the stability estimators as defined in NIST SP 1065 (Handbook of Frequency Stability Analysis) and ITU-T G.810, checked against its published reference values; the common-view comparison technique.
- **Meinberg:** the LANTIME MIBs (MBG-SNMP-LTNG-MIB and its root MIB) from Meinberg Funkuhren, which the SNMP profiles decode, and the LANTIME units the profiles were tested against.
- **Database:** PostgreSQL and TimescaleDB; migrations with goose, access with pgx.
- **Server side:** Go and its extended libraries (`golang.org/x/…`), gosnmp and gosmi for SNMP, coder/websocket, goldmark for the dashboard texts, gonum and gonum/plot for statistics and the PNG graphs, the Go port of FreeType.
- **Web:** Svelte, Vite and TypeScript; uPlot for the interactive charts; uqr for the two-factor setup QR code.
- **Fonts:** JetBrains Mono and Liberation Sans (SIL OFL 1.1).
- **Password policy:** the common-password list derived from SecLists.

Licences and full texts are in `THIRD_PARTY_NOTICES` (see [Licensing](#licensing)).

## Licensing

TickTrace is released under the MIT License; see `LICENSE`. Copyright © 2026 Bjoern Heller, Sixtopia.net.

### Third-party notices

`THIRD_PARTY_NOTICES` (repository root, also at `/THIRD_PARTY_NOTICES` in the Docker image) lists every third-party component shipped in the image with its version, licence, source URL and full licence text: the Go modules linked into the binary, the Go standard library and runtime, the npm packages in the web bundle, the fonts (Liberation Sans, JetBrains Mono; both SIL OFL 1.1) and the common-password list of the password policy (derived from SecLists, MIT). It also carries the credit line the FreeType License asks for. The file is generated:

```bash
make notices        # regenerate after changing go.mod, go.sum or web/package-lock.json (runs the web build)
make notices-check  # fails when the file is stale; CI runs it
```

The generator is `tools/notices` (see its header comment); it runs from the repository root only. Hand-written entries go in `tools/notices/static/`. The Go licence text is read from the toolchain in use (`go env GOROOT`). Background on individual items is in `THIRD_PARTY.md`, `internal/auth/THIRD_PARTY.md` and `web/THIRD_PARTY.md`.

### TimescaleDB

Facts, with sources:

- TimescaleDB is "variously licensed under the Apache License Version 2.0 ... or the Timescale License" (https://github.com/timescale/timescaledb/blob/main/LICENSE). Code in `tsl/` is under the Timescale License (TSL), and the shared objects with `-tsl` in their name are TSL-licensed.
- The TimescaleDB HA image (`timescaledb-ha`, tag `pg17`, pinned by digest) referenced by `compose.yaml` contains those TSL components. Timescale's build repository offers `-oss` tags that exclude them (https://github.com/timescale/timescaledb-docker-ha). `SHOW timescaledb.license;` returns `timescale` or `apache`.
- TickTrace uses features that are available only in the Community (TSL) edition, not in the Apache-2 edition:
  - compression (`add_compression_policy`, `compress_chunk`),
  - continuous aggregates (`CREATE MATERIALIZED VIEW … WITH (timescaledb.continuous)`, `add_continuous_aggregate_policy`, `refresh_continuous_aggregate`),
  - retention policies (`add_retention_policy`).

  Two sources agree on all three. The editions page marks `add_retention_policy`, the columnstore (compression) functions and the continuous aggregate functions as Community only (https://www.tigerdata.com/docs/get-started/choose-your-path/timescaledb-editions, read 2026-11-24); it marks the manual `drop_chunks` as available in both editions, so it is the retention policy, not deleting chunks as such, that needs the Community edition. In the source, the three policy functions are implemented under `tsl/` (`tsl/src/bgw_policy/retention_api.c`, `compression_api.c`, `continuous_aggregate_api.c`, each headed "licensed under the Timescale License"), and the Apache-only build answers them with "not supported under the current license" (`src/cross_module_fn.c`).
- The same page says Community Edition can be installed "in your own on-premises or cloud infrastructure" and run for free, and that it cannot be sold as a service.
- TickTrace does not contain or redistribute TimescaleDB. `compose.yaml` only names the image, which each operator pulls from the registry. The licence terms are those of the Timescale License Agreement (https://github.com/timescale/timescaledb/blob/main/tsl/LICENSE-TIMESCALE, "Posted Date: September 24, 2020", read 2026-11-24): section 2.1(a) is the licence for internal use, section 2.1(b) the one for value added products or services (defined in section 3.10), and section 2.2 prohibits using the TSL-licensed software to provide database-as-a-service or time-sharing services.

Open question, not decided here: whether an operator running TickTrace falls under "internal use" (section 2.1(a), which is limited to use that does not expose the Timescale data definition and manipulation interfaces to anyone but the operator and their employees and contractors) or under "value added products or services" (section 2.1(b), with its notice and schema-modification conditions), for example when the public dashboard is open to third parties. TickTrace's own API exposes measurements, not SQL access. This is a legal reading of the agreement and has not been obtained from Timescale or a lawyer.
