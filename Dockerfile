FROM golang:1.27-alpine AS build

LABEL org.opencontainers.image.source="https://github.com/WPTK-org/better-acars-processor"

ARG VERSION=dev
ARG COMMIT=unknown
ARG DATE=unknown

WORKDIR /
COPY . ./

RUN apk add \
    build-base \
    git \
    &&  go build -o /better-acars-processor \
        -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${DATE}" .

FROM alpine

COPY --from=build /better-acars-processor /

CMD ["/better-acars-processor"]
