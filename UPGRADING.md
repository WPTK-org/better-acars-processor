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

## Unreleased: filters

- A bad regex now stops the program when the config loads, with the step number
  and option name. A regex used twice no longer leaves the ones after it
  unusable.
- A filter option that cannot be checked, because of an error or because the
  message lacks the data (no distance, no frequency), now follows
  `FilterOnFailure`: with `true` the message is filtered, and the default lets it
  through. `Invert` no longer flips that answer. So a step with
  `FilterOnFailure: true` and `BelowDistanceMi` now drops aircraft with no known
  position, and an inverted distance filter no longer drops them. No annotator
  fills nautical miles yet, so `AboveDistanceNm` and `BelowDistanceNm` cannot be
  checked until one does.
- `HasText: false` now means "only messages without text". It used to act like
  `true`.
- `More` and `ASSStatus` work. They used to filter every message. `More: false`
  keeps only messages without the flag. `ASSStatus` can only be checked on ACARS
  messages that carry it, and `More` needs the field
  `ACARSMessage.More` or `VDLM2Message.VDL2.AVLC.ACARS.More`, so a
  `SelectedFields` list that drops it leaves the option unchecked.
- The signal options are now `AboveSignaldB` and `BelowSignaldB`: the level is
  relative to the decoder's reference, not dBm. `AboveSignaldBm` and
  `BelowSignaldBm` still work, with a warning, until the release after v3.0.
  None of them used to run (and with `FilterOnFailure: true` they filtered every
  message), so check the numbers before you rely on them. A message with no
  level, or a level of 0, cannot be checked.
- `Emergency` works. It reads the emergency state and squawk that tar1090 or
  ADS-B Exchange add, so it needs one of them in an earlier step.
- `Frequency` is in MHz (`136.975`) for both ACARS and VDLM2. A value written in
  Hz, which used to match VDLM2 only, now matches nothing.
- `DictionaryPhraseLengthMinimum` counts only words that follow one another. A
  shorter run used to carry on past other words, so some messages now have a
  lower count and are filtered. Line breaks and tabs now separate words, so text
  laid out over several lines can get a higher count.
- `PreviousMessageSimilarity` compares with the newest messages. It compared
  with the oldest ones, so on an existing database expect more messages to be
  filtered. A message with no text cannot be compared, so it follows
  `FilterOnFailure` and `Invert` does not apply.
- `FromTower` and `FromAircraft` use the direction in `ACARSProcessor.From`
  instead of the flight number. `FromAircraft` used to act like `FromTower`, so
  `FromAircraft: true` now gives the opposite result. `false` asks for the other
  direction. A `SelectedFields` list on a source now needs
  `ACARSProcessor.From`, or the direction cannot be checked.
- New, off unless set: `DuplicateWindowSeconds` filters exact repeats (same
  ICAO address or tail code, label, message number and text) and needs no
  database. A `SelectedFields` list on the source that drops
  `ACARSProcessor.ICAO`, `ACARSProcessor.TailCode`, `ACARSProcessor.Label`,
  `ACARSProcessor.MessageNumber` or `ACARSProcessor.MessageText` makes the match
  looser, and without both of the last two nothing is checked. A negative value
  here or in `MaxAgeSeconds` stops the program at load.
  `MaxAgeSeconds` filters messages older than that; do not use it when replaying
  saved traffic.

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
