# Administration

The admin area is at `/admin`: servers with their SNMP settings and a test, the definitions of the embeddable graphs, comparison mode and dashboard settings, links and text, retention, admin accounts, the audit log, measurement health, and the signed-in user's own account (password, two-factor authentication, recovery codes, sessions). Its API is under `/api/admin/`; the pages and the API are one area with one set of rules, described here.

## Setup

- **HTTPS at the proxy is required.** The session cookie is `__Host-tt_session` (`Secure`, `HttpOnly`, `SameSite=Strict`), and a browser that gets it over plain HTTP drops it, so signing in appears to do nothing. TickTrace itself speaks plain HTTP; terminate TLS in a reverse proxy (see [Reverse proxy](installation.md#reverse-proxy)) and keep the application port reachable only through it.
- **`TICKTRACE_PUBLIC_ORIGIN`** (e.g. `https://clock.example.org`) names the address users reach TickTrace at. The admin area's cross-site check trusts it, so it does not depend on the proxy passing `Host` through, and it is added to the CSP `connect-src` for the time WebSocket. Set it.
- **`TICKTRACE_TRUSTED_PROXIES`** lists the proxies whose `X-Forwarded-For` and `X-Forwarded-Proto` TickTrace believes. Without it every request appears to come from the proxy's address, so the client address in the audit log is the proxy's, the per-client sign-in limits below are shared by all clients, and the per-client cap on time WebSocket connections (`TICKTRACE_WS_PER_CLIENT_MAX`, 8 by default only when proxies are trusted) is off. `X-Forwarded-Proto: https` is also what lets `TICKTRACE_HSTS` send its header.
- **HSTS** is opt-in: `TICKTRACE_HSTS=1` sends `Strict-Transport-Security: max-age=31536000` (no `includeSubDomains`, no `preload`) on requests a trusted proxy reports as HTTPS. Usually the proxy sends HSTS itself.
- **Framing.** The admin area can never be framed (`frame-ancestors 'none'`, `X-Frame-Options: DENY`). `TICKTRACE_FRAME_ANCESTORS` only sets who may embed the public pages; the default is `'self'`.

## First admin

Set `TICKTRACE_ADMIN_USER` and `TICKTRACE_ADMIN_PASSWORD_FILE` (or `TICKTRACE_ADMIN_PASSWORD`) for the first start. The account is created only while there is no admin account at all (several instances starting at once still create one), and its password must be changed at the first login: until then the admin area allows nothing but changing the password and signing out.

Afterwards the variables are ignored. Remove them: the log warns at every start while they stay set, and a password left in the environment is a secret kept for nothing. Prefer the password file (for example a Docker secret) to the variable; the file is not read once an admin exists.

The first password must meet the [password policy](#passwords), or the start is refused. `TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1` accepts a weaker one (the first login still forces a compliant password). It is a development switch, logged as a warning at every start. **Never set it in production.**

## Passwords

At least 15 characters (counted after Unicode NFC normalisation), at most 1024 bytes, no composition rules (no required digits or symbols), not on the bundled list of commonly used passwords, and not mostly made of `ticktrace`, the username or the site title. A new password must differ from the current one. A rejection says why. Passwords are stored as argon2id hashes (64 MiB, 3 passes, 4 lanes).

## Two-factor authentication

Optional per account, with any authenticator app (TOTP: 6 digits, 30 s steps, SHA-1).

- **Enrol** in the account page: enter the current password, add the account to the authenticator app (the page shows a QR code) and confirm with a code from the app. The 10 recovery codes are shown once, at that moment; store them somewhere safe.
- **Signing in** then asks for a code after the password. The current and the previous 30 s step are accepted, and a code works only once. A recovery code can be used instead of a code from the app; each recovery code works once.
- **Regenerate** the recovery codes with the current password and a code from the app. The 10 new codes are shown once and every old one stops working, used or not.
- **Disabling** needs the password and a code.

**If both the authenticator and the recovery codes are lost**, the operator removes two-factor authentication from the account with `ticktrace admin reset-2fa <user>` (see [Failed sign-ins, lockout, unlock and reset](#failed-sign-ins-lockout-unlock-and-reset)); the next sign-in asks for the password only, and the user can enrol again. `ticktrace admin reset-password` and another admin setting a new password both leave two-factor authentication in place. Keep the recovery codes where the authenticator is not.

## Failed sign-ins, lockout, unlock and reset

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

## What the admin area manages

- **Servers:** add, edit, enable, disable and remove NTP servers (host, port, label, visibility, reference flag, interval, operator limits); the SNMP target of each (credentials are write-only: they are stored encrypted and never shown again); the device API source of each (see [Device API (meinbergOS)](meinberg.md#device-api-meinbergos), with its own test and certificate pinning); and **Test now**, which runs one NTP burst and one SNMP poll and shows the raw result without storing it. A test is allowed for a server once every 10 s, one at a time. Changing a server's host or port **clears its stored SNMP credentials** and disables its SNMP polling until they are entered again, so credentials entered for one address are never sent to another; the page says so.
- **Graphs:** the definitions of the embeddable images: add, edit, publish or hide, rename and delete, with a preview and the embed snippet (see [Embeddable graphs](graphs.md)).
- **Comparison mode, dashboard settings, links and text:** the same settings as the `setting`, `link` and `text` commands.
- **Retention:** the same series and floors as `ticktrace retention`, with a preview before a shortening is applied. The audit log keeps at least 90 days.
- **Users:** create, disable, enable, unlock, delete, set a password. An account cannot disable, delete or set the password of itself here (own password: account page), and the last enabled, unlocked admin cannot be disabled or deleted. Creating an account and setting another user's password need the acting admin's own current password (and a code, if the admin uses two-factor authentication); the new user must change the password at first login.
- **Audit log** and **measurement health** (network mode, timestamping, host clock, SNMP errors, kiss-o'-death events), both read-only.

## Audit log

Every sign-in step, logout, password and two-factor change, lockout, rejected cross-site request, first rate-limit hit of a client, bootstrap, `ticktrace admin` command and every change made in the admin area is recorded, and so is every change made with the `server`, `snmp`, `api`, `setting`, `retention`, `link`, `text` and `graph` commands (actor `cli`, with the admin area's action names such as `server.create` or `dashboard.set`; their read-only subcommands `list`, `get`, `show` and `test` are not recorded): time, actor, client address, user agent, action, object, result and reason, with a before/after diff for changes. A change gets a "requested" entry before it runs and an entry with the outcome after it; if the first cannot be written, the change is not made. Entries are also written as JSON log lines.

Passwords, codes, recovery codes, two-factor seeds, SNMP credentials, device API passwords, session tokens and attempted unknown usernames are never recorded; a changed secret shows as a marker only. The table is append-only: the database refuses updates, deletes and truncation, and only retention removes old chunks (365 days by default, never below 90; see [Retention](comparison-and-statistics.md#retention)).

## Security model in brief

- **Sessions** are server-side with a random token in the cookie. They end after 30 minutes without a request or 12 hours after sign-in, whichever comes first; the half-finished sign-in between password and code expires after 5 minutes. The token is replaced at sign-in and when the password changes, which also ends the user's other sessions. Disabling or deleting an account ends its sessions.
- **CSRF** is defended in layers: Fetch Metadata and `Origin` checks (the public origin is trusted), a per-session token in the `X-CSRF-Token` header on every state-changing request, and `SameSite=Strict`. Rejections are audited.
- **Headers.** Admin responses are never cached and never framed, and carry `X-Content-Type-Options`, `Referrer-Policy` and `Permissions-Policy`. The Content Security Policy is **enforced** and allows only the application's own files, with its inline script allowed by hash: no inline styles, no third-party hosts. `TICKTRACE_CSP_REPORT_ONLY=1` sends it as `Content-Security-Policy-Report-Only` instead, to debug a blocked resource (the `frame-ancestors` rule stays enforced, and the log warns at every start).
- **Secrets** at rest: SNMP credentials and device API passwords are encrypted with `TICKTRACE_SECRET_KEY` and never returned by any endpoint or written to the logs.

## Trying it locally

Put a TLS proxy in front, also on your own machine. Over plain HTTP, Chromium and Firefox accept the session cookie on `localhost` only, and Safari not at all. With Caddy and its internal CA, next to the compose stack:

```
caddy reverse-proxy --from https://localhost:8443 --to http://localhost:8080 --internal-certs
```

Then open `https://localhost:8443/admin` and accept the certificate of Caddy's local CA (or trust it with `caddy trust`). Set `TICKTRACE_PUBLIC_ORIGIN=https://localhost:8443` for the check to match. For a local first admin, `TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1` is acceptable, on your own machine only.
