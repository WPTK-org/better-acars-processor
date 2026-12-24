FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine3.24@sha256:73ccbb50bd7aee45389a12248d61e76f144a841429551fd6208201b535b09868 AS build

ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown
ARG TARGETOS
ARG TARGETARCH
ARG TARGETVARIANT

WORKDIR /src
# The modules change less often than the sources, so they get their own layer.
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . ./

# TARGETVARIANT is v7 for linux/arm/v7; GOARM is only read for arm.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    if [ "$TARGETARCH" = arm ]; then export GOARM="${TARGETVARIANT#v}"; fi \
    && CGO_ENABLED=0 GOOS="$TARGETOS" GOARCH="$TARGETARCH" go build -trimpath -o /out/better-acars-processor \
        -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" . \
    && mkdir /out/data
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go run scripts/licences.go > /out/THIRD_PARTY_LICENSES.txt

FROM alpine:3.24@sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf

LABEL org.opencontainers.image.source="https://github.com/WPTK-org/better-acars-processor" \
      org.opencontainers.image.title="better-acars-processor" \
      org.opencontainers.image.licenses="GPL-3.0-only"

# The program stays in / and works in /data: config.yaml and the database are
# read from there.
COPY --from=build /out/better-acars-processor /better-acars-processor
COPY --from=build --chown=10001:10001 /out/data /data
# What the licences of the program and of the code in it ask to go along.
COPY --from=build /out/THIRD_PARTY_LICENSES.txt /usr/share/licenses/better-acars-processor/
COPY LICENSE docs/THIRD_PARTY_DATA.md /usr/share/licenses/better-acars-processor/
WORKDIR /data
# Keeps the database, and downloaded reference data (ReferenceDataDirectory),
# when nothing is mounted.
VOLUME /data
USER 10001:10001

# The web interface listens on 15580 inside the container. Publish the port on
# 127.0.0.1 unless HTTPS is in front of it.
ENV ACARS_PROCESSOR_LISTEN=:15580
EXPOSE 15580

# The check asks /healthz from inside. It fails while a source has been
# disconnected or without its port, or the database has taken nothing, for over
# 2 minutes, not when no messages come.
# The server answers before the database is open, and while a large one gets its
# first-start upgrade the check is well. So the start period is only there for a
# slow machine. It ends at the first success.
HEALTHCHECK --interval=1m --timeout=10s --start-period=10m CMD ["/better-acars-processor", "-healthcheck"]

CMD ["/better-acars-processor"]
