.PHONY: test test-linux build test-db test-db-down db-image-check golden web web-test e2e notices notices-check

# The TimescaleDB image, pinned by digest (the tag is kept for readability;
# the digest decides). The same reference is in compose.yaml,
# deploy/portainer-stack.yaml, web/e2e/compose.yaml, the README and the CI
# workflow: bump them together (README, "Database image"). `make
# db-image-check` fails when they differ.
DB_IMAGE := timescale/timescaledb-ha:pg17@sha256:b286f9a93a551db170f79af2c7f8e1db5e49e200337322f92c9443810e173cc3
DB_IMAGE_FILES := Makefile compose.yaml deploy/portainer-stack.yaml web/e2e/compose.yaml .github/workflows/ci.yml README.md
# Any reference to the image, whatever its form: bare, with a tag, with a
# digest, or both. (Written h[a] so that this line is not itself one.)
DB_IMAGE_RE := timescale/timescaledb-h[a]([:@][A-Za-z0-9._:@-]*)?

TESTDB_NAME := ticktrace-testdb
TESTDB_PW := ticktrace-test-pw
TESTDB_PORT := 55432
TESTDB_URL := postgres://ticktrace:$(TESTDB_PW)@127.0.0.1:$(TESTDB_PORT)/ticktrace?sslmode=disable

test:
	go test ./...

# Runs the suite on Linux (kernel-timestamp tests) from macOS.
test-linux:
	docker run --rm -v "$(CURDIR)":/src -w /src golang:1.26 go test ./...

# Builds the frontend into internal/web/dist/app (git-ignored), which
# `make build` then embeds. Needs Node 22 (see web/package.json engines).
web:
	cd web && npm ci --no-audit --no-fund && npm run build

web-test:
	cd web && npm ci --no-audit --no-fund && npm run check && npm test

build:
	go build -o bin/ticktrace ./cmd/ticktrace

# Starts a throwaway TimescaleDB container (if not running) and runs the tests
# that need it. -p 1: the packages share the database. A running container
# is reused only if it was started from the pinned image: one left over from
# before a bump would test against another database version.
test-db:
	@id="$$(docker ps -q -f name=^$(TESTDB_NAME)$$)"; \
	if [ -n "$$id" ]; then \
		img="$$(docker inspect -f '{{.Config.Image}}' "$$id")"; \
		if [ "$$img" != "$(DB_IMAGE)" ]; then \
			echo "test-db: the running container $(TESTDB_NAME) was started from"; \
			echo "    $$img"; \
			echo "  but the pinned database image is"; \
			echo "    $(DB_IMAGE)"; \
			echo "  Run 'make test-db-down TESTDB_NAME=$(TESTDB_NAME)' and then this again."; \
			exit 1; \
		fi; \
	fi
	@if [ -z "$$(docker ps -q -f name=^$(TESTDB_NAME)$$)" ]; then \
		docker container rm -f $(TESTDB_NAME) >/dev/null 2>&1 || true; \
		docker run -d --name $(TESTDB_NAME) \
			-e POSTGRES_USER=ticktrace -e POSTGRES_PASSWORD=$(TESTDB_PW) -e POSTGRES_DB=ticktrace \
			-p 127.0.0.1:$(TESTDB_PORT):5432 $(DB_IMAGE) >/dev/null; \
	fi
	@# pg_isready over TCP: the init phase only listens on the unix socket.
	@until docker exec $(TESTDB_NAME) pg_isready -U ticktrace -d ticktrace -h 127.0.0.1 >/dev/null 2>&1; do sleep 1; done
	@sleep 2; until docker exec $(TESTDB_NAME) pg_isready -U ticktrace -d ticktrace -h 127.0.0.1 >/dev/null 2>&1; do sleep 1; done
	TICKTRACE_TEST_DB_URL='$(TESTDB_URL)' GOTOOLCHAIN=auto go test -p 1 ./internal/store/... ./internal/comparer/... ./internal/graphsvc/... ./internal/admin/... ./internal/cli/... -count=1

test-db-down:
	-docker container rm -f $(TESTDB_NAME)

# Every reference to the database image, in every file that names it, is the
# one pinned above, tag and digest. A reference without a digest, without a
# tag, or with neither fails too.
db-image-check:
	@refs="$$(grep -hoE '$(DB_IMAGE_RE)' $(DB_IMAGE_FILES) | sort -u)"; \
	if [ "$$refs" != "$(DB_IMAGE)" ]; then \
		echo "database image references differ from DB_IMAGE ($(DB_IMAGE)):"; \
		grep -nE '$(DB_IMAGE_RE)' $(DB_IMAGE_FILES) | grep -vF '$(DB_IMAGE)'; \
		exit 1; \
	fi; \
	for f in $(DB_IMAGE_FILES); do \
		grep -qF '$(DB_IMAGE)' $$f || { echo "$$f does not name the database image"; exit 1; }; \
	done; \
	echo "database image: $(DB_IMAGE) in $(words $(DB_IMAGE_FILES)) files"

# Regenerates the statistics golden files (internal/stats/testdata/golden) with
# the pinned oracle image. linux/amd64 is pinned so that libm/LAPACK-dependent
# values (chi-square quantiles, noise-identification fits) are byte-identical
# on every host; see tools/stats-oracle/README.md.
STATS_ORACLE_IMAGE := ticktrace-stats-oracle:allantools-2024.6
STATS_ORACLE_PLATFORM := linux/amd64

golden:
	docker build -q --platform $(STATS_ORACLE_PLATFORM) -t $(STATS_ORACLE_IMAGE) tools/stats-oracle
	docker run --rm --platform $(STATS_ORACLE_PLATFORM) --user "$$(id -u):$$(id -g)" \
		-v "$(CURDIR)":/w -w /w $(STATS_ORACLE_IMAGE) python tools/stats-oracle/generate.py

# Browser tests against the app in docker compose. Own compose project and
# private network (nothing published to the host), so it runs beside the dev
# stack. The stack is started first and the runner separately (not with
# --abort-on-container-exit), because the reconnect test stops and restarts
# the app container. The app log is printed when the run fails. Only this
# project is torn down afterwards. E2E_PROJECT names the compose project, so
# parallel runs (other worktrees) stay apart: `make e2e E2E_PROJECT=name`.
E2E_PROJECT ?= ticktrace-e2e
E2E_ARGS ?=
E2E_COMPOSE := E2E_PROJECT=$(E2E_PROJECT) E2E_ARGS="$(E2E_ARGS)" docker compose -p $(E2E_PROJECT) -f web/e2e/compose.yaml

e2e:
	@$(E2E_COMPOSE) up -d --build --wait db ticktrace seed tls && $(E2E_COMPOSE) run --rm playwright; rc=$$?; \
		if [ $$rc -ne 0 ]; then $(E2E_COMPOSE) logs --no-color --tail 200 ticktrace; fi; \
		$(E2E_COMPOSE) down -v --remove-orphans; exit $$rc

# THIRD_PARTY_NOTICES: licence texts of the Go modules linked into the binary
# (from the module cache) and of the npm packages in the web bundle (from the
# web build, hence the `web` prerequisite). Run `make notices` after any
# change to go.mod, go.sum, web/package-lock.json or tools/notices/static and
# commit the result; see tools/notices/main.go.
notices: web
	GOTOOLCHAIN=auto go mod download
	GOTOOLCHAIN=auto go run ./tools/notices

# Fails when THIRD_PARTY_NOTICES is stale. Needs the web build (make web).
notices-check:
	GOTOOLCHAIN=auto go run ./tools/notices -check
