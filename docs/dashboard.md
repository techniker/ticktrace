# Dashboard, kiosk and clock

## Public dashboard

The binary serves the dashboard on the same port as the API. Routes:

| Route | Content |
|---|---|
| `/` | The clock, one card per public server, the graphs (offset history, Δ, requests/s, device refclock offset, stability) and the admin-defined links and texts |
| `/server/{id}` | One server: its card, the current status with its reason, the status timeline of the last 7 days and the same graphs |
| `/compare` | Δ of all public servers overlaid, and the correlation matrix of Δ (Pearson r per pair with N; fewer than 10 pairs give n/a) |
| `/clock/{face}` | Full-screen kiosk clock for wall displays (below) |

The header has a theme switch (system, dark, light), kept per browser. Faces, the default face, the analog mode, the LED colour, the beep parameters, the display timezone and the site title are settings (see [Dashboard settings](#dashboard-settings)). Links are managed with `ticktrace link add <title> <url> | list | remove <id> | move <id> <position>`, texts with `ticktrace text add` (Markdown on stdin) and the same `list`, `remove` and `move`. The server renders the Markdown with raw HTML disabled.

On the dashboard every face shows UTC; the line below shows the local time in the display timezone (`display_tz`, else the visitor's browser timezone) without milliseconds. Clicking (or tapping, or pressing Enter or Space on) the clock face shows it full screen in the kiosk view; leaving full screen returns to the dashboard.

### Dashboard settings

`ticktrace setting get|set <key> [value]` reads and writes the public dashboard settings: `site_title`, `faces_enabled` (comma list of `digital,analog,led`), `default_face`, `analog_mode` (`sweep|step`), `led_color` (`red|amber|green`), `beep_short_hz`, `beep_short_ms`, `beep_long_hz`, `beep_long_ms`, `display_tz` (IANA name, or `browser`), `show_alarms_public` (`true|false`, default `true`; `false` keeps Meinberg devices' pending alarms out of the public API and the server cards), besides `comparison_mode`. Unset keys use their defaults. The default face must be one of the enabled faces, so to narrow the faces, set `default_face` first, then `faces_enabled`.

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
