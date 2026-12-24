# TickTrace

[![CI](https://github.com/techniker/ticktrace/actions/workflows/ci.yml/badge.svg)](https://github.com/techniker/ticktrace/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

TickTrace monitors NTP servers and records how they behave over time. It measures each server's offset with a stated uncertainty, compares the servers with each other, reads the internal state of Meinberg time servers, and shows it all on a public dashboard with a clock.

<picture>
  <source media="(prefers-color-scheme: light)" srcset="docs/screenshots/dashboard-light.webp">
  <img src="docs/screenshots/dashboard-dark.webp" alt="Dashboard with the clock and one card per NTP server">
</picture>

## Features

- **NTP measurement** with kernel timestamps, at intervals from 1 s to 1024 s per server. Every offset carries its uncertainty.
- **Comparison** of all servers against a reference server or the ensemble median. The error of the monitor's own clock cancels out.
- **Stability statistics:** Allan, modified Allan and time deviation and MTIE, with confidence intervals for the deviations.
- **Meinberg devices** over SNMP (LANTIME, microSync) and the meinbergOS REST API: receiver, satellites, antenna, power supplies, PTP and alarms.
- **GNSS signal environment:** skyplot, interference index, obstruction and multipath map, spoofing hints.
- **Server status** with a 7-day history and optional limits.
- **Clock** with digital, analog and LED faces, a full-screen kiosk mode and a minute beep.
- **PNG graphs** at stable addresses for embedding in other pages.
- **Admin area** with two-factor authentication and an audit log.

## Screenshots

All screenshots show synthetic data.

**Comparison** of all servers against the reference

![Offset difference of all servers over 24 hours, with the correlation matrix](docs/screenshots/compare.webp)

**GNSS receiver** of a microSync, read over the device API

![Receiver state, antenna, skyplot and signal strength per satellite](docs/screenshots/receiver.webp)

**Signal environment** with two interference events

![Sky map, interference index, events and spoofing hints](docs/screenshots/signal-environment.webp)

| Analog kiosk clock | LED kiosk clock |
|---|---|
| ![Analog clock face](docs/screenshots/clock-analog.webp) | ![LED clock face](docs/screenshots/clock-led.webp) |

| Embeddable graph | Admin area |
|---|---|
| ![PNG graph of the offsets of three servers](docs/screenshots/graph.webp) | ![Overview page of the admin area](docs/screenshots/admin-overview.webp) |

## Quick start

You need Docker with Compose on a Linux host. TickTrace uses host networking, because Docker's bridge network distorts the timestamps ([details](docs/installation.md#why-host-networking-is-required)).

```bash
git clone https://github.com/techniker/ticktrace.git
cd ticktrace
cp .env.example .env
```

Edit `.env`:

- `DB_PASSWORD`: generate with `openssl rand -hex 24`
- `SECRET_KEY`: generate with `openssl rand -base64 32`. Back it up: it encrypts the stored device credentials.
- `ADMIN_USER` and `ADMIN_PASSWORD` (at least 15 characters): the first admin account

Start TickTrace and add your servers:

```bash
docker compose up -d --build
docker compose exec ticktrace /ticktrace server add --host 192.0.2.10 --label "ntp1" --public --reference
docker compose exec ticktrace /ticktrace server add --host ntp2.example.org --label "ntp2" --public
```

The dashboard is at `http://<host>:8080`. The admin area at `/admin` needs HTTPS, so put a [reverse proxy](docs/installation.md#reverse-proxy) in front.

To run the prebuilt image (`ghcr.io/techniker/ticktrace`, amd64 and arm64) instead of building it, use [`deploy/portainer-stack.yaml`](deploy/portainer-stack.yaml).

Keep intervals at 64 s or more for servers you do not operate.

## Documentation

| Page | Content |
|---|---|
| [Installation and configuration](docs/installation.md) | Docker, environment variables, host networking, reverse proxy |
| [Servers and measurement](docs/servers.md) | Adding servers, intervals, status and limits |
| [Meinberg devices](docs/meinberg.md) | SNMP, device API, signal environment |
| [Comparison, retention and statistics](docs/comparison-and-statistics.md) | How the numbers are made, how long data is kept |
| [Dashboard, kiosk and clock](docs/dashboard.md) | Settings, kiosk addresses, minute beep, accuracy of the clock |
| [Embeddable graphs](docs/graphs.md) | Graph types, image addresses, caching |
| [Administration](docs/administration.md) | Accounts, two-factor authentication, audit log, security |
| [HTTP API](docs/api.md) | Public endpoints |
| [Development](docs/development.md) | Building, tests, dependencies |

Changes are listed in the [changelog](CHANGELOG.md).

## License

TickTrace is released under the [MIT License](LICENSE). Copyright © 2026 Bjoern Heller, [Sixtopia.net](https://sixtopia.net).

The licences of all bundled components are in [`THIRD_PARTY_NOTICES`](THIRD_PARTY_NOTICES). TickTrace needs the Community edition of TimescaleDB, which is not part of TickTrace: the compose files pull its image, and the [Timescale License](https://github.com/timescale/timescaledb/blob/main/tsl/LICENSE-TIMESCALE) applies to it.

## Credits

TickTrace builds on Go, PostgreSQL with TimescaleDB, Svelte, uPlot, gonum and gosnmp, among others. The methods follow RFC 5905 and RFC 8633 (NTP), NIST SP 1065 and ITU-T G.810 (stability statistics). The SNMP profiles use the MIBs published by Meinberg Funkuhren.

Meinberg, LANTIME, microSync and meinbergOS are names of Meinberg Funkuhren GmbH & Co. KG. TickTrace is an independent project.
