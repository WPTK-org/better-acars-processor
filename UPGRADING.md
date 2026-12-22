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

## Unreleased: sources, messages and database

### Connecting

- The default host is `acars_router`, ports 15550 (ACARS) and 15555 (VDLM2).
  ACARS Hub no longer serves JSON on these ports. A config that names
  `acarshub` as the host needs to point at your router.
- A line that is not a message, or is longer than 1 MiB, is skipped and
  logged; the connection stays open.
- With `-i`, a bad line no longer ends the program, and at the end of the input
  it stops reading and keeps running.

### Which messages are processed

Fewer messages reach your steps and the database than before. All of this is
set under `ACARSProcessorSettings.ACARSHub.Intake`:

| Dropped by default | To keep them |
| --- | --- |
| Labels `_d`, `Q0` and `SQ` | `DropLabels: []`, or your own list |
| Blocks that are only part of a longer message | `KeepPartialBlocks: true` |
| Repeated blocks (status `duplicate`) | `KeepDuplicateBlocks: true` |
| VDLM2 CPDLC and ADS-C frames without ACARS text | `KeepCPDLC: true` |
| VDLM2 XID frames | `KeepXID: true` |
| Other VDLM2 X.25 frames | `KeepX25: true` |

Link control frames are always dropped. Blocks received out of sequence are
kept and marked partial; `DropOutOfSequence: true` drops them.

### Message fields

- `ACARSProcessor.From` (`Aircraft` or `Tower`) now comes from the VDLM2 source
  address type or the block ID, not from whether there is a flight number.
- `Acknowledge` is text: `true`, `false` or the letter sent.
- ACARS `App.Version` is now filled in (decoders send it as `ver`).
- New fields, listed in [default_fields.md](default_fields.md), include
  `ACARSProcessor.Kind`, `ICAO`, `Partial`, `BlockID`, `MessageNumber`,
  `Sublabel`, `MFI` and `ARINC622`. If you use `SelectedFields`, add the ones
  you want.
- `ACARSProcessor.ThumbnailLink` and `ImageLink` are empty: photos are no
  longer looked up while a message is received. The lookup returns as a step
  after the filters.

### Database

- An existing SQLite database is copied to
  `<database>.<date>-<time>.bak` beside it before new columns are added. Delete
  the copy when you are satisfied.
- With `Enabled: false`, nothing is written to the database, not even the one
  in memory, so `PreviousMessageSimilarity` has no earlier messages to compare
  with. Enable the database (`SQLiteDatabasePath: ':memory:'` keeps it in
  memory) to keep using it.
- `Type` must be empty, `sqlite`, `mariadb` or `mysql`. Anything else stops the
  program.
- A new database file is readable by its owner only, and missing folders are
  created.
- `SQLiteDatabasePath` unset or `""` still means `./messages.db`.

### Queue

- `MessageQueueSize` unset or 0 means 1000.
- When the queue is full, saved messages wait for room; without a database they
  are dropped and counted in the log.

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
- An existing v2.0.3 database is upgraded at the first start (see "Database"
  above).
