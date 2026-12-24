# Embeddable graphs

TickTrace renders graphs as PNG images on the server, at stable addresses, for embedding in other pages (a wiki, a status page, a forum signature). A graph is a stored **definition**: a slug (its name in the address), a type, the servers it shows, a default time range, a title, and whether it is public.

## Defining a graph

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

## The image address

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

## Caching and load

- An image is rendered at most once every 60 seconds per combination of slug, range, size, theme and bands. Within that time every request gets the same bytes, so **an embedded graph is at most about 60 s behind the data**, plus whatever a cache between TickTrace and the reader adds within the limits below.
- A change to the definition, or to a server's label, visibility or reference flag, takes effect with the next request, not after 60 s.
- Responses carry `Cache-Control: public, max-age=60` and `Age` (seconds since the image was rendered). A cache that receives an image rendered 50 s ago may keep it for 10 s more, so the 60 s hold across caches.
- The `ETag` is the SHA-256 of the PNG. A request with `If-None-Match` (or `If-Modified-Since`) for an unchanged image is answered `304 Not Modified` without a body. `HEAD` is served.
- At most two images are rendered at a time, a limited number of others wait for a few seconds, and identical requests share one render. When that is not enough the answer is **`503 Service Unavailable` with `Retry-After: 5`** and a short text, never a late or partial image. A browser shows a broken image then; the next page load gets the graph.
- Error responses (400, 404, 503) are plain text and are not cached.

## Embedding from other sites

The image responses are made for hot-linking: they carry `Cross-Origin-Resource-Policy: cross-origin` and no frame restriction or Content Security Policy, so an `img` element on any site, and a page framed anywhere, can show them. They also carry `X-Content-Type-Options: nosniff` and `Referrer-Policy`. This applies to `/graph/` only; the pages of TickTrace itself, the gallery included, keep their own headers (see [Reverse proxy](installation.md#reverse-proxy) and [Administration](administration.md)), and the admin preview has the admin headers. Behind a reverse proxy, let `/graph/` pass through with its headers unchanged; a proxy cache may store the images, since the responses say for how long.

## What each type shows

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
