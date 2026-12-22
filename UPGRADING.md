# Upgrading

Notes for people moving from `tyzbit/acars-processor`, and between releases of
this fork. Newest first.

## Versions

This fork continues the upstream numbering at **v3.0.0**. Before v3.0.0 ships,
test builds are prereleases named `v3.0.0-beta.1`, `v3.0.0-beta.2` and so on.
A tag containing `-` is a prerelease: it gets a GitHub prerelease and a
version-tagged image, and never moves the `latest` image tag. `latest` moves only
for a tag without a `-` that is the highest such version, so a fix to an older
release leaves it alone. Any other `v*` tag name fails the release workflow.
The tagged commit must be on `main`. Release notes are in
[CHANGELOG.md](CHANGELOG.md).

## Unreleased: outside calls, receivers and lookups

- Every call to a receiver or lookup service has a timeout (15 seconds, 10 for
  New Relic, 30 for a Mastodon post), and a reply outside 2xx is now a failure.
  Failures that were silent before will show up in the log.
- A webhook or lookup address that answers a POST with a 301, 302 or 303
  redirect is a failure. Put the final address in the config.
- Errors and debug logs show only the host of a URL, and reply bodies are no
  longer logged.
- One failing receiver no longer stops the others.
- Discord: messages never ping anyone, long text is cut to Discord's limits,
  and sends wait for the webhook's rate limit.
- Discord `EmbedColorGradientField`: any numeric field works, values are
  clamped to 1 to 100, and 0 counts as a value.
- Annotators: `AircraftDistanceNm` is new, so `AboveDistanceNm` and
  `BelowDistanceNm` now filter. If `SelectedFields` is set on an annotator or a
  filter step, add `ACARSProcessor.AircraftDistanceNm` to it.
- Annotators: values the service did not send, and positions of aircraft that
  were not found, are no longer filled with zeros. A template that names such a
  field gets `<no value>`.
- Annotators: an empty or invalid `ReferenceGeolocation` gives no distance
  fields. It used to measure from 0,0.
- ADS-B Exchange: `AircraftAltitudeFeet` is now the altitude (`alt_geom`), not
  `nic_baro`, and `AircraftBarometerAltitudeFeet` is new.
- Photo lookups are cached and happen when a message is sent.

## Unreleased: rename

- The binary is `better-acars-processor` (it was `acars-processor`). Update
  service files, scripts and anything that calls it by name.
- The container image is `ghcr.io/wptk-org/better-acars-processor`. The
  container's command is `/better-acars-processor`. Images are tagged with the
  version without a leading `v` (for example `3.0.0` or `3.0.0-beta.1`) and are
  only published from release tags, so `latest` no longer follows the main
  branch.
- Release binaries are named
  `better-acars-processor-<os>-<arch>` (with `.exe` on Windows) and are listed
  in `SHA256SUMS`.
- The webhook User-Agent is now `github.com/WPTK-org/better-acars-processor`.
  If a receiver filters on the old value, update it.
- The Discord footer names this fork.
- Editor schema URL: change the first line of your `config.yaml` to
  `# yaml-language-server: $schema=https://raw.githubusercontent.com/WPTK-org/better-acars-processor/refs/heads/main/schema.json`
  (or use `./schema.json`).
- If you build from source, the Go module path is
  `github.com/WPTK-org/better-acars-processor/v3`.
- The SQLite database now runs in WAL mode, so `messages.db-wal` and
  `messages.db-shm` sit beside `messages.db`. Keep and copy all three files
  together, even when the program is stopped: stopping it does not fold the
  `-wal` file into `messages.db`. In Docker, mount the folder that holds the
  database, not the single database file.
- The database must be on a local disk. SQLite's WAL mode does not work on
  network shares (SMB, NFS).
- An existing v2.0.3 database is used as it is.
