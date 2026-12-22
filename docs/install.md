# Installing

The [README](../README.md#install) has the Docker Compose route. This page has
the others, and more about that one.

## The Compose example

[examples/docker-compose.yml](../examples/docker-compose.yml) runs acars_router,
tar1090 and better-acars-processor. There is no released image yet, so Compose
builds better-acars-processor from the source in your clone. After a
`git pull`, run `docker compose up -d --build`. Its settings come from `.env`:

| Variable | What it is |
| --- | --- |
| `DISCORD_WEBHOOK` | Where messages are posted. Empty turns Discord off |
| `BEASTHOST` | The host serving your ADS-B receiver's Beast data on port 30005 |
| `LAT`, `LONG` | Where your receiver is. Distances are measured from here |
| `TZ` | Time zone for tar1090 |

tar1090 is served on port 8078. The database is kept in a named volume.

## The image on its own

Build it in the repository's folder. It runs as user `10001` and reads
`/data/config.yaml`. Mount a folder at `/data` that this user can write, or a
named volume with the config file mounted into it:

```sh
docker build -t better-acars-processor .
docker run -d --restart unless-stopped \
  -v bap-data:/data -v "$PWD/config.yaml:/data/config.yaml:ro" \
  better-acars-processor
```

The container has to be able to reach the decoders named in the config.

## A downloaded program

There is no release to download yet: until then, build [from
source](#from-source). The
[releases page](https://github.com/WPTK-org/better-acars-processor/releases)
will have programs for Linux (amd64, arm64, armv7), Windows (amd64, arm64) and macOS
(amd64, arm64). Copy [config_example.yaml](../examples/config_example.yaml) to
`config.yaml`, edit it, then:

```sh
chmod +x better-acars-processor-linux-amd64
./better-acars-processor-linux-amd64 -check
./better-acars-processor-linux-amd64
```

The example config filters on distance and posts to Discord, so it needs the
`reference_geolocation` and `acars_discord_webhook` environment variables. On
Windows the program can run as a service: see [windows.md](windows.md).

[RELEASING.md](RELEASING.md#checking-a-download) shows how to check that a
download or image is the one the release built.

## From source

With the Go version named in [go.mod](../go.mod):

```sh
go build .
```

## Upgrading

[UPGRADING.md](UPGRADING.md) says what changes for a setup from
`tyzbit/acars-processor`.
