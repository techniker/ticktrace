# Changelog

All notable changes to TickTrace are listed here. Versions follow [Semantic Versioning](https://semver.org/).

## 0.1.5

### Changed
- Device API: requests to one device are sent one at a time (poll, sky history and "Test now" take turns), the sky history is read every 30 minutes instead of 15, the first time 3 minutes after polling starts, with a pause between files. This keeps TickTrace's load on the unit low; a meinbergOS service the unit's watchdog restarts discards the unit's own sky history.

## 0.1.4

### Added
- Device API (meinbergOS REST, firmware 2026.07 and newer) as an optional second data source per server: antenna status, temperature and supply, satellites used and in view per constellation with the numbers of those used, a skyplot with C/N0 per satellite, operation mode, clock state and estimated quality, oscillator, power supplies, CPU and RAM. Read-only (state paths plus the satellite position and sky history queries only), HTTP Basic authentication with the password encrypted at rest, TLS verified or pinned to a confirmed certificate fingerprint. Set up in the admin area or with `ticktrace api`; each data group can be kept private.
- Server page: a receiver section with the used satellites per constellation, the skyplot and C/N0 bars and charts; the card shows the device API data as chips and in the device details.
- The `temperature` and `satellites` graph types use the device API for servers whose SNMP has no such data.
- Signal environment for servers with a device API source: per-satellite C/N0 against this site's own baseline per sky cell, an interference index per frequency group (L1, G1, B1) with events ("Wideband interference suspected"), a sky map of the C/N0 deficit with obstruction-like and multipath-like cells and the GPS sidereal repeatability, spoofing hints (C/N0 spread, elevation dependence, position jump, Δ step), and the data coverage. The unit's own sky history is read every 15 minutes to fill the gaps between polls. Shown on the server page, as a warning chip on the card while an event is open, and at `GET /api/v1/servers/{id}/gnss-env`; a data group of its own that can be kept private. Indicators of a deviation, not proof.
- The skyplot data carries the raw pseudorange residual of each satellite.

### Changed
- A consistent layout on every page, public and admin, from phone to wide screen: summary cards on the dashboard with key device facts and a link to the server page; a server page with live readout, status and an always-open device panel; one header with a menu on phones; admin pages in sections with a navigation column; touch targets of at least 44 px on phones.
- Chart captions sit in a closed "About this chart" section; legend values appear while the cursor is on the plot.

### Fixed
- The small charts on the cards and in the receiver section show a cursor with the time and every line's value.
- Time charts at measurement intervals below 64 s no longer break into fragments when the server's replies arrive with uneven spacing.

## 0.1.3

### Fixed
- Meinberg microSync: the receiver state the unit reports as 4 reads as normal operation (the published MIB's "coldBoot" does not match the unit's own web interface), and a receiver card missing from the model table is classified as GNSS when the device says it is.
- MEINBERG-OS state chips are coloured: NTP "sync" and receiver "normal operation" show green, loss of sync and antenna faults red.
- The microSync's reference accuracy is shown as the raw device value; the MIB's nanosecond unit contradicts the unit's web interface.

## 0.1.2

### Added
- Meinberg microSync: system reference (master reference, accuracy, sync state), refclock offset as a chart and an embeddable graph, PTP status per instance (port state, clock class and accuracy, TAI−UTC offset, traceability, time source), power supply status, load average, CPU load and link states. PTP clock identities follow the "show identifiers" setting.
- Time charts: a cursor tooltip with the time and every visible series' value; legend entries hide or show their series.

### Changed
- Ten distinguishable series colours per theme (validated for contrast and colour-vision deficiency), so up to ten servers never share a colour; legend swatches are filled.

## 0.1.1

### Fixed
- Meinberg microSync (MEINBERG-OS): device data is now stored. Status-bit fields that the unit returns as binary are kept as hex text; before, every poll of a microSync failed to save its snapshot.
- A database test that failed once its fixed test data became old enough to be compressed.

### Changed
- The MEINBERG-OS profile is verified on a microSync trx and no longer marked untested (SNMPv3 with the microSync remains unverified).

## 0.1.0 — first release

### Measurement
- NTP polling of every configured server on a fixed 64 s epoch grid, with kernel receive timestamps where the platform provides them; measurement intervals from 1 s to 1024 s per server (below 16 s only for servers you operate).
- Offset θ with a stated uncertainty bound u for every measurement; Kiss-o'-Death and RATE back-off honoured.
- Common-view comparison Δ of every server against a reference server or the ensemble median, one per epoch, using the minimum-delay sample.
- Status per server (synchronized, refclock degraded, outside operator limit, unsynchronized, unreachable, rate limited, refused) with a 7-day timeline.
- Stability statistics (Allan, modified Allan and time deviation with confidence intervals), checked against published reference values.
- Raw data with compressed long-term aggregates and configurable retention on TimescaleDB.

### Meinberg devices
- SNMP profiles for LANTIME devices (LTNG MIB): refclock state, satellites, refclock offset, NTP state, clients and request rate, temperature, power supplies, links and pending alarms with their MIB descriptions.
- External events and alarm numbers unknown to the MIB are not listed; alarms can be hidden from the public dashboard.

### Public dashboard
- Server cards with θ ± u, Δ, a readable θ chart with axes, device status chips and expandable device details with their own charts; click a chart to enlarge it.
- Analog, LED and digital clocks corrected for the visitor's network link, with an optional minute beep, a full-screen view and direct addresses (`/analog`, `/led`, `/digital`).
- Compare page: Δ of all public servers and their correlation matrix.
- Light and dark themes; mobile friendly.
- No server addresses in any public response.

### Embeddable graphs
- PNG graphs at stable addresses (offset, comparison, request rate, refclock offset, temperature, satellites, stability) in light and dark, up to 2000 × 1200, with a gallery of copyable HTML snippets.

### Administration
- Admin area with argon2id passwords, optional TOTP two-factor authentication with recovery codes, server-side sessions, layered CSRF protection, sign-in throttling and lockout, an enforced Content Security Policy and an append-only audit log.
- Management of servers, SNMP targets, operator limits, comparison mode, dashboard settings, links and texts, graphs, retention and users.
- Command line for the same tasks, audited as `cli`; `ticktrace admin reset-2fa` for a lost authenticator; a health check that needs no configuration.

### Deployment
- Docker image (amd64, arm64) and a Portainer stack; third-party notices shipped in the image.
