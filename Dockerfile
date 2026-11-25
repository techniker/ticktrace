# Both builder stages run on the build host's own platform and cross-compile
# for the target, so a multi-arch build needs no emulation.

# Node 22.23.4 (alpine), pinned by digest.
FROM --platform=$BUILDPLATFORM node:26.13.0-alpine@sha256:8996bb5821d62a8fd9bb27c1cb07462f3fdce6e47d640c6a881ead0b064ce216 AS web
# vite.config.ts writes to ../internal/web/dist/app, i.e. /src/internal/web/dist/app.
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/ ./
RUN npm run build

# golang:1.26.10 (image published 2026-11-05), multi-arch index digest.
FROM --platform=$BUILDPLATFORM golang:1.26.10@sha256:cfa27959837144bf4649802ba38e59daffd0dd2a7994aa83daaf113285b0f551 AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/web/dist/app internal/web/dist/app
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /ticktrace ./cmd/ticktrace

# distroless static-debian13 (debian12 is no longer updated), pinned by digest
# (multi-arch index, resolved 2026-11-24).
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
ARG VERSION=dev
LABEL org.opencontainers.image.title="TickTrace" \
      org.opencontainers.image.description="NTP and clock-source monitoring with a public dashboard" \
      org.opencontainers.image.source="https://github.com/techniker/ticktrace" \
      org.opencontainers.image.version="${VERSION}" \
      org.opencontainers.image.licenses="MIT"
COPY --from=build /ticktrace /ticktrace
COPY --from=build /src/LICENSE /LICENSE
COPY --from=build /src/THIRD_PARTY_NOTICES /THIRD_PARTY_NOTICES
# No added capabilities: verified on the test host with host networking.
USER nonroot:nonroot
ENTRYPOINT ["/ticktrace"]
CMD ["serve"]
