# Development

Go 1.26 is required. With `GOTOOLCHAIN=local` in the environment, run `export GOTOOLCHAIN=auto` first.

```bash
make test         # unit tests on the host
make test-linux   # full suite in a Linux container (kernel timestamp tests)
make test-db      # store, comparer, graph and admin tests against a throwaway TimescaleDB container
make db-image-check  # the database image is pinned to the same digest everywhere
make notices-check  # THIRD_PARTY_NOTICES is current (needs make web first)
```

## Web frontend

The public dashboard is a Svelte 5 + Vite + TypeScript app in `web/` (Node 22). The Go binary embeds the build.

```bash
make web        # npm ci and vite build into internal/web/dist/app (git-ignored)
make web-test   # svelte-check and the unit tests
make e2e        # Playwright tests against the app in docker compose
make build      # embeds whatever is in internal/web/dist
```

`internal/web/dist/index.html` is a committed placeholder, so `go build` and `go test ./...` work without Node. `web.Dist()` serves `dist/app` when it contains an `index.html`, else the placeholder. A build never modifies a tracked file, and the Docker image builds the frontend in a Node stage before the Go build. For frontend work, `npm run dev` in `web/` serves the app on Vite's port and proxies `/api` (including the time WebSocket) to a TickTrace on `127.0.0.1:8080`.

`make e2e` uses its own compose project (`ticktrace-e2e`; another name with `make e2e E2E_PROJECT=name`, so runs in several checkouts stay apart) with a throwaway database and a private network. The admin tests reach the app through a Caddy TLS proxy inside that network, with a test-only admin account that exists for the run. It publishes no ports, so it runs beside the development stack, and it removes only its own containers and volumes afterwards. The Playwright runner gets the Docker socket because one test stops and restarts the project's app container to check the WebSocket reconnect; that test finds the container by its compose labels and touches no other container. The `@playwright/test` version in `web/e2e/package.json` must equal the tag of the `mcr.microsoft.com/playwright` image in `web/e2e/compose.yaml`. The bundled font and its licence are listed in `web/THIRD_PARTY.md`.

## Database image

The TimescaleDB image is pinned by digest, `pg17@sha256:…`: the tag is there for the reader, the digest decides what is pulled, so every installation and every test run uses the same database build. The pinned build is the `pg17` multi-architecture index of 2026-10-20 (also tagged `pg17.11-ts2.30.2`). The same reference stands in `compose.yaml`, `deploy/portainer-stack.yaml`, `web/e2e/compose.yaml`, the `Makefile` (`DB_IMAGE`) and `.github/workflows/ci.yml`. To bump it:

1. Pick the new build and read the digest of its index (not of one platform): `docker buildx imagetools inspect` on the repository's `pg17` tag prints it as `Digest:`. Prefer a build that has been out for at least two weeks.
2. Replace the digest in all of those files (search for `timescaledb-ha:pg17@sha256:`), and the date and version tag in this paragraph and in the comment in `ci.yml`.
3. Run `make db-image-check` (fails when the references differ; CI runs it), then `make test-db` on a fresh container and `make e2e`.

An existing installation keeps its data volume across the bump; read the TimescaleDB release notes first when the new build changes the PostgreSQL minor or the TimescaleDB version.

## Recording an SNMP fixture

To record an SNMP test fixture from a MEINBERG-OS unit, run one walk per root and append both to one file (net-snmp):

```bash
snmpwalk -v2c -c <community> -On -Oe -Ot <host> .1.3.6.1.2.1.1       >  microsync.walk
snmpwalk -v2c -c <community> -On -Oe -Ot <host> .1.3.6.1.4.1.5597    >> microsync.walk
for c in .1.3.6.1.2.1.2.2.1.2 .1.3.6.1.2.1.2.2.1.3 .1.3.6.1.2.1.2.2.1.8 .1.3.6.1.2.1.31.1.1.1.1 \
         .1.3.6.1.2.1.25.3.3.1.2 .1.3.6.1.4.1.2021.10.1.3; do
  snmpwalk -v2c -c <community> -On -Oe -Ot <host> $c                 >> microsync.walk
done
```

Redact the result before committing it: drop the configuration subtrees, and replace contact, name, location, serial numbers, position and MAC-derived identities (PTP clock and port identities).

The existing fixtures are in `internal/snmp/meinberg/testdata/`.

## Third-party notices

`THIRD_PARTY_NOTICES` (repository root, also at `/THIRD_PARTY_NOTICES` in the Docker image) lists every third-party component shipped in the image with its version, licence, source URL and full licence text: the Go modules linked into the binary, the Go standard library and runtime, the npm packages in the web bundle, the fonts (Liberation Sans, JetBrains Mono; both SIL OFL 1.1) and the common-password list of the password policy (derived from SecLists, MIT). It also carries the credit line the FreeType License asks for. The file is generated:

```bash
make notices        # regenerate after changing go.mod, go.sum or web/package-lock.json (runs the web build)
make notices-check  # fails when the file is stale; CI runs it
```

The generator is `tools/notices` (see its header comment); it runs from the repository root only. Hand-written entries go in `tools/notices/static/`. The Go licence text is read from the toolchain in use (`go env GOROOT`). Background on individual items is in `THIRD_PARTY.md`, `internal/auth/THIRD_PARTY.md` and `web/THIRD_PARTY.md`.
