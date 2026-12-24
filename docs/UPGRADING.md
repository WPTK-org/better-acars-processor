# Upgrading

Notes for people moving from `tyzbit/acars-processor` 1.x or 2.x to this fork,
and from a release candidate of 3.0.0.

## Upgrading from 1.x or 2.x

What most people notice:

- **Fewer messages arrive.** Partial and repeated blocks, some labels and data
  without text are dropped before the first step: see
  [Which messages are processed](#which-messages-are-processed).
- **Filters do what they say.** Some never ran before and some did the opposite: see
  [Filters](#filters). With the old example, only aircraft your tar1090 sees are
  posted now. It has `BelowDistanceMi: 100.0` with `FilterOnFailure: true`, and an
  aircraft with no known distance used to count as 0 miles away. The log says
  `BelowDistanceMi: no value to check` for the others. Without `FilterOnFailure`
  they are posted too.
- **ACARS Hub no longer sends to this program.** Its version 4 has no relay ports
  (TCP 15550 to 15558), so `Host` has to name your acars_router.
- **A source with `Port: 0` connects.** `Port: 0` with a `Host` turned a source off
  in v2. It now means the default port, 15550 (ACARS) or 15555 (VDLM2). To turn a
  source off, leave out its `Host`.
- **`Database.Type: mysql` is a real server now.** It did nothing in v2: the program
  used SQLite. To keep your history, take `Type` out or set it to `sqlite`. The
  messages in `messages.db` are not copied to the server.
- **In Docker it is no longer root**, and it wants a folder at `/data`: see
  [Container](#container).
- **There is a web interface**, with a login, on port 15580 of the same machine: see
  [The web interface](#the-web-interface).
- **A config with a mistake in it can be refused** where v2 went on: see
  [Configuration](#configuration).

### Do these in order

1. **Keep a way back.** Stop the old program and copy your config and database.
   For MariaDB, dump the database. 3.0.0 renames database columns, so going back
   needs the copy. In Docker, a database you did not mount is inside the old
   container and goes with it. Copy it out before you remove or replace that
   container: `docker cp <container>:/messages.db .`
2. **From 1.x only: move your LLM steps**, as [below](#llm-steps-from-1x) says.
3. **Install it under its new name**: the binary `better-acars-processor` or the
   image `ghcr.io/wptk-org/better-acars-processor` (not released yet: see
   [docs/install.md](install.md)). In Docker, mount a folder at
   `/data`, owned by user 10001, holding `config.yaml` and the database.
4. **Point the sources at acars_router** (TCP 15550 and 15555) if they name ACARS
   Hub.
5. **Check the config** with `-check`, and fix what it reports. Remove
   `ColorOutput: true` and `ProfilingPort: 6060` if you copied them from the old
   example and do not want them. In Docker, put the program's path before a flag:
   `docker compose run --rm --no-deps better-acars-processor /better-acars-processor -check`.
   See [Running it once with a flag](install.md#running-it-once-with-a-flag).
6. **Look at your filters again**, with the list under [Filters](#filters) beside
   you. If you use `SelectedFields`, add the new fields you need, such as
   `ACARSProcessor.From` and `ACARSProcessor.ICAO`.
7. **Mark public receivers** `Public: true`, together with
   `AllowUnredactedPublic: true` to go on posting as you do now, or with a
   [`Redact`](configuration.md#redaction) step before them. Without one of the two
   the config is refused. Then run `-check` again.
8. **Try it without sending**: `-dry-run` receives as usual, uses a database in
   memory and logs what would be sent. Then start it, and give the first start
   time: it copies and changes the [database](#database).

Old names of settings and fields work in all of 3.x, with a warning, and go in 4.0.

The database tables of 1.0.0 to 2.0.3 have the same columns. The upgrade is
tested with a 2.0.3 database.

### LLM steps from 1.x

The `Ollama` and `OpenAI` blocks of 1.x are ignored, with a warning. **Until you move
them to `LLM`, they filter nothing, and what they stopped reaches your receivers.**
Under `Filter` and under `Annotate`:

- Rename the block to `LLM`. Keep `UserPrompt`, `SystemPrompt`, `Model`, `APIKey`,
  `Timeout`, `Invert` and `SelectedFields`.
- For Ollama, set `URL`, ending in `/v1`. For OpenAI, set `Provider: openai`, and a
  `Model`. If the `OpenAI` block named a server of your own, keep its `URL` and set
  no `Provider`.
- A cloud service needs `MessageTextLeavesThisMachine: true`, or the config is
  refused.
- `Timeout` unset is 10 seconds. It was 120 for Ollama, so set `Timeout: 120` for a
  slow local model.
- Drop `Options` and the retry settings. The context size is set in Ollama.
- `FilterOnFailure` is false when unset. An annotator has none.
- In templates and `SelectedFields`, `OllamaAnnotator.` and `OpenAIAnnotator.`
  become `LLMAnnotator.`.

`LLMProcessedNumberAbove`, `LLMProcessedNumberBelow` and the `ACARSProcessor.LLM...`
fields work, but they need the moved annotator in an earlier step. Without it there
is no number to check: with `FilterOnFailure: true` every message is dropped, and
otherwise all pass. See [docs/llm.md](llm.md).

**A daily limit is new, also for a model of your own:** 5,000 requests and 2,000,000
tokens. That is about 1,900 messages with one filter, or 600 with a filter and an
annotator. After that, until midnight, a filter with `FilterOnFailure: true` drops
every message, and one without it lets every message through. For your own model, set
higher numbers: `DailyRequestLimit` and `DailyTokenLimit` under
`ACARSProcessorSettings.LLM`. See [daily limits](llm.md#daily-limits).

## From 3.0.0-rc.3

This is what is new since the third candidate. The parts under [3.0.0](#300) hold
the details. Keep a copy of your config before you change it.

Change these first:

- **The web server is on by default, and needs a login.** The first start gives a
  setup code: see [The web interface](#the-web-interface). `/api/messages` and
  `/api/tracks` need a session. `/metrics` needs a session or the metrics token
  (`Authorization: Bearer`), also from the same machine. Make the token in Settings,
  Login and access.
- `/events` is gone. `/api/events` has typed events. `/api/messages` is no longer a
  list, but an object with the list in `messages`. Both are for the interface and can
  change.
- A `Host` name the program does not know gets 421. Behind a tunnel or proxy, see
  [install.md](install.md#behind-a-reverse-proxy-or-a-tunnel).
- `HTTPServer.Address` becomes `-listen` or `ACARS_PROCESSOR_LISTEN`, and
  `ProfilingPort` becomes `-profile-port` or `ACARS_PROCESSOR_PROFILE_PORT`. The old
  keys work, with a warning, when neither is set. The image sets
  `ACARS_PROCESSOR_LISTEN=:15580`, so a container that published 8080 must publish
  15580, and `off` in the file does nothing there.
- The Compose example keeps the config in `./config`, which user 10001 must be able
  to write: see [installing](install.md#the-compose-example). It needs Compose 2 or
  newer. The database stays in the `data` volume.
- `ACARSProcessor.From` says `Ground station` where it said `Tower`, and `FromTower`
  is now `FromGroundStation`. Templates, webhook consumers and queries that look for
  `Tower` must change. `-check` warns about the ones in the config. Rows already in
  the database are rewritten.
- `acars_processor_filtered_total` labels a step `s1`, not `1`.
- With no limits set, a language model can now cost more. It gets up to 5,000 requests
  and 2,000,000 tokens a day, where it was 1,000 and 500,000. To keep the old numbers,
  write them under `ACARSProcessorSettings.LLM`, as `DailyRequestLimit` and
  `DailyTokenLimit`. A limit of 0 now means none, so no model is asked. It meant the
  default.

These now stop a config from loading:

- `MessageQueueSize` over 1,000,000, or `ACARSHub.MaxConcurrentRequests` over 1,000.
- A `file:` value on a network share or a device path, such as `\\server\share`. Copy
  the file to a local disk.
- A setting that names one of the program's [own files](configuration.md#secrets-and-files).
- A `Geofence` polygon that goes round a pole. Use a circle there.
- `MaxAgeSeconds` or another time over 2,147,483,647 seconds.
- `FromTower` and `FromGroundStation` in one filter with different values.

What a start does:

- With the server on, a config that cannot be used no longer ends the program with
  78, and a database that cannot be opened no longer ends it either. It stays up, and
  `/healthz` answers 503. See [Configuration](#configuration) and
  [Database](#database).
- A `-c` that names no file stops the program. With no `-c`, a missing file means an
  empty config.
- `/healthz` also answers 503 when a listening source could not use its port, or the
  database has taken no message, for over 2 minutes.
- `SIGHUP` reloads the config file, and drops messages that wait out a `Delay`.
- The database is copied and changed once more. A database in memory now has a size
  limit, and a MariaDB server has time limits: see [Database](#database).

What messages and filters do:

- Text without quotes is taken as you wrote it: see [Configuration](#configuration). A
  filter on `00` or `NO` that never matched can match now. A `Redact.Salt` like these
  gives other pseudonyms.
- A signal level of 0 is a value like any other: `BelowSignaldB: -20` now drops such a
  message. One whose decoder gives no level has no `ACARSProcessor.SignalLeveldB`,
  where it had 0. Rows saved earlier keep their 0.
- A line over 64 KiB is skipped. The limit was 1 MiB.
- `group:atc` also has the labels `A0`, `A5`, `A7`, `A8`, `AC`, `AD`, `B0`, `B4`,
  `B5`, `B7`, `B8`, `BC` and `BD`, so a filter that uses it matches more messages.
- A message whose own time is more than 5 minutes old gives no `Decoded...`
  position: see [Decoding](configuration.md#decoding). An altitude of exactly 0 from
  the Airframes decoder is left out, as it means a blank. So are altitudes below
  -2,000 or above 60,000 feet, and temperatures below -90 or above 60 degrees Celsius.
- tar1090's last position is left out when it is over 5 minutes old, and with it the
  distance.
- `MapURL` uses the position the aircraft's message gives, and an annotator's only
  without one. A position in a message from the ground is not used.
- `BlockPrivateAddresses` also covers `Forward` and `MQTT`. List a broker on your own
  network in `AllowedPrivateAddresses`.
- Airports, times, runways, wind and temperature are read from more messages, so posts
  can have more fields.
- `ACARSMessage.SignaldBm`, `NacAltitudeMCP` and the three `RSSISignalPowerdBm` fields
  have [new names](#receivers-fields-and-links).
- `Frequency` of 1,000,000 or more is read as Hz.
- `PhotoLookup: false` turns the question to planespotters.net for each sent message
  off. A template that shows the photo should show `ACARSProcessor.ImageCredit`.
- A receiver that is down no longer holds up the others: see [Delivery and
  shutdown](#delivery-and-shutdown). Allow a container 120 seconds to stop.
- The wording of the log lines for filtered messages changed.

In `schema.json`, `Host` and `Port` of the sources and `Server` of Mastodon are
`examples`, where they were `default`. Nothing changes in a config.

To go back to rc.3, put your old config back and start rc.3. It does not know the new
names, such as `FromGroundStation`, and ignores a filter that uses them. It ignores
the new files beside the config, and reads the database. Its `/api/messages` has no login on the machine itself.

## Versions

This fork continues the upstream numbering at **v3.0.0**. After that, versions
have two numbers: 3.1, 3.2, and 3.10 follows 3.9. Test builds are prereleases
named such as `v3.0.0-rc.1` or `v3.1-beta.1`.
A tag containing `-` is a prerelease: it gets a GitHub prerelease and a
version-tagged image, and never moves the `latest` image tag. `latest` moves only
for a tag without a `-` that is the highest such version. Any other `v*` tag name
fails the release workflow.
The tagged commit must be on `main`. Release notes are in
[CHANGELOG.md](CHANGELOG.md). [What 3.x keeps](configuration.md#what-3x-keeps)
says what stays the same until 4.0.

## 3.0.0

What is different from 2.x. New features that are off until you set them are not
here: the [changelog](CHANGELOG.md) lists them, and [configuration.md](configuration.md)
explains them. Read [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md) before you turn on a
new lookup.

### Rename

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
- The User-Agent of webhooks and lookups is now
  `better-acars-processor/<version> (+https://github.com/WPTK-org/better-acars-processor)`.
  If a receiver filters on the old value, match the name without the version, which
  changes with each release.
- The Discord footer names this fork.
- Editor schema URL: change the first line of your `config.yaml` to
  `# yaml-language-server: $schema=https://raw.githubusercontent.com/WPTK-org/better-acars-processor/refs/heads/main/schema.json`
  (or use `./schema.json`). For the schema of your own version, put
  `refs/tags/v3.0.0` in place of `refs/heads/main`.
- If you build from source, the Go module path is
  `github.com/WPTK-org/better-acars-processor/v3`.

### Container

- The container runs as user `10001`, not root, and works in `/data`. It reads
  `/data/config.yaml`, and a new database with a relative path is created in
  `/data`.
- Mount a folder at `/data` instead of the file at `/config.yaml`, and give it
  to that user. With your config and any database in `./data`:

  ```bash
  sudo chown -R 10001:10001 ./data
  ```

  ```yaml
  volumes:
    - ./data:/data
  ```

  If you keep the database somewhere else (an absolute `SQLiteDatabasePath`),
  `chown` that folder too: a volume that the old image wrote belongs to root,
  and the program cannot open it. Files named by `file:` settings, and Compose
  secrets, must be readable by user 10001. For a named volume:

  ```bash
  docker run --rm -v yourvolume:/data alpine chown -R 10001:10001 /data
  ```

- A config still mounted at `/config.yaml` is read, with a warning, when there
  is no `/data/config.yaml`.
- A database mounted at `/messages.db` is **not** found by a relative path any
  more. When there is one, and `SQLiteDatabasePath` would create a new database
  in `/data`, the program makes none and receives no messages, and the log says why.
  Move the database (with its `-wal` and `-shm` files, if there are any) into the
  folder mounted at `/data`, owned by user 10001.
- To open the web interface, publish port 15580: `127.0.0.1:15580:15580`.
- The image has a health check, and it is on. The container is unhealthy while a
  source has been disconnected, a listening source could not use its port, or the
  database has taken no message, for over 2 minutes, and when the program could not
  start on its config or database. No messages is not a failure. The server answers
  before the database is open, and the check is well while a large database gets its
  first-start upgrade. The first 10 minutes of failed checks are not counted, for a
  slow machine.
- The check does not see flags. To move the port, set `ACARS_PROCESSOR_LISTEN`, not
  only `-listen`.
- A stop can take longer than the 10 seconds Docker allows. Set
  `stop_grace_period: 120s`.
- [examples/docker-compose.yml](../examples/docker-compose.yml) is a complete
  setup with acars_router and tar1090. It keeps the config in `./config`, mounted at
  `/config`: see [installing](install.md#the-compose-example).
- Release images are built for `linux/amd64`, `linux/arm64` and
  `linux/arm/v7`.
- The program takes 100 to 130 MB of memory once the first message has loaded the
  decoder, which is about 50 MB of it.

### The web interface

The program serves a [web interface](configuration.md#the-interface) at
`127.0.0.1:15580`. The image listens on `:15580` in the container.

- The first start logs a setup code and saves it in `setup-code.txt` beside the
  config file. Open the interface, enter the code and choose a password.
- If the port is taken, the program stops. Set another with `-listen` or
  `ACARS_PROCESSOR_LISTEN`; `off` turns the server off.
- It keeps the password (`auth.json`), the draft and the previous config beside the
  config file, so it must be able to write in that folder.
- You need not use it. The YAML file works as before.

### Sources, messages and database

#### Connecting

- No host is set for you: the program connects only where `Host` is set, and
  `Port` then defaults to 15550 (ACARS) or 15555 (VDLM2), which acars_router
  serves. The example config names `acars_router`.
- ACARS Hub v4 itself reads the router's ZMQ ports, which this program does not.
- A decoder or router can also send to this program: see
  [Sources](configuration.md#sources).
- A line that is not a message, or is longer than 64 KiB, is skipped and
  logged; the connection stays open. v2.0.3 had no limit. The longest text among
  157,768 messages received by one station in a week had 3,291 bytes. A file that
  `dumpvdl2` unpacked from a MIAM message could be longer than the limit.
- With `-i`, a bad line no longer ends the program, and at the end of the input
  it stops reading and keeps running.

#### Which messages are processed

Fewer messages reach your steps and the database than before. All of this is
set under `ACARSProcessorSettings.ACARSHub.Intake`:

| Dropped by default | To keep them |
| --- | --- |
| Labels `_d`, `Q0` and `SQ` | `DropLabels: []`, or your own list |
| Blocks that are only part of a longer message | `KeepPartialBlocks: true` |
| Repeated blocks (status `duplicate`) | `KeepDuplicateBlocks: true` |
| VDLM2 CPDLC and ADS-C frames without ACARS text | `KeepCPDLC: true` |
| CPDLC replies that only say `WILCO` or `ROGER` | `KeepCPDLCAcknowledgments: true` |
| VDLM2 XID frames | `KeepXID: true` |
| Other VDLM2 X.25 frames | `KeepX25: true` |

acars_router [leaves out](configuration.md#sources) what some of these go by.

If your receiver misses one block of a long VDLM2 message, the decoder cannot
join it, and acars_router does not say so. The earlier blocks are dropped as
partial. The last one is processed alone, as a block received out of sequence.
The program knows it by its number and by its length: a block after the first
with fewer than 190 characters cannot hold the whole message. Set
`KeepPartialBlocks: true` if you need the earlier pieces. Partial messages can
affect filter results: a filter sees only that part of the text.

acarsdec without libacars joins no blocks. The program now reads its mark that
more blocks follow (`end`, given as `More`), so all but the last block of a long
message are dropped as partial there too.

Link control frames, and messages with neither a label nor a text, are always
dropped. Blocks received out of sequence are kept and marked partial;
`DropOutOfSequence: true` drops them.

#### Message fields

If you use `SelectedFields`, add the new fields you want. They are in
[default_fields.md](default_fields.md).

- `ACARSProcessor.From` is `Aircraft` or `Ground station`. It was `Tower` for the
  ground. It now comes from the VDLM2 source address type or the block ID, not from
  whether there is a flight number. A template, webhook consumer or script that
  looks for `Tower` must look for `Ground station`. In the database it is the column
  `direction`.
- `ACARSProcessor.Kind` says what a message is. It is `CPDLC` or `ADS-C` for an ACARS
  message that carries one.
- `Acknowledge` is text: `true`, `false` or the letter sent.
- ACARS `App.Version` is now filled in (decoders send it as `ver`).
- `DepartureAirport`, `DestinationAirport`, `ETA` and the gate and wheels times are
  also filled from the message's text when the feed leaves them empty. See
  [Decoding](configuration.md#decoding).
- A message whose decoder gives no signal level has no
  `ACARSProcessor.SignalLeveldB`. It used to have 0.
- `ACARSProcessor.ThumbnailLink` and `ImageLink` are empty in a filter: photos are
  no longer looked up while a message is received. They are filled when a message
  is sent, with the photographer in `ACARSProcessor.ImageCredit`.
- Message text is cleaned when it is received: line endings become `\n`, other
  control characters are removed and space at both ends is trimmed.
- `ACARSProcessor.TailCode` has all the periods that pad a tail code removed
  for VDLM2 too, as for ACARS.

#### Database

- An existing SQLite database is copied to
  `<database>.<date>-<time>.bak` beside it before new columns are added. Delete
  the copy when you are satisfied. If the upgrade does not finish, the next start
  keeps that copy and makes no other, unless messages were saved since. A copy
  that was cut off, ending in `.bak.partial`, is deleted at the next start.
- MariaDB users: dump the database before upgrading. No automatic backup is
  made for MariaDB, and the rename below needs version 10.5.2 or later.
- The VDLM2 columns `address`, `type` and `status` are renamed to
  `dst_address`, `dst_type` and `src_status`, and `src_address` and `src_type`
  are new. The source's address and type were not stored before, so old rows
  have none.
- The first start turns on SQLite's incremental `auto_vacuum`, which rewrites
  the whole file once (`VACUUM`), after the backup. It needs free disk space of
  about twice the database's size, and a large database takes a while.
  `VACUUM` writes its temporary copy to `SQLITE_TMPDIR`, or else the system's
  temporary folder (`/tmp` in the container), not beside the database. If it
  fails, the program logs a warning, runs without it and tries again at the
  next start. No backup is made when this is the only change.
- The SQLite database now runs in WAL mode, so `messages.db-wal` and
  `messages.db-shm` sit beside `messages.db` while the program runs. In Docker,
  mount the folder that holds the database, not the single database file. A script
  that copies `messages.db` while the program runs must change: see [Copying the
  database](install.md#copying-the-database).
- The database must be on a local disk. SQLite's WAL mode does not work on
  network shares (SMB, NFS).
- A database that cannot be opened at the start no longer ends the program while the
  web server is on. `/healthz` answers 503, no messages are received, and the program
  tries again: after 5 seconds, then less often, down to once a minute. A change of
  the tables that fails is not tried again until you restart. With `-listen off` the
  program ends with code 1.
- `Type` must be empty, `sqlite`, `mariadb` or `mysql`. Anything else stops the
  program. `mysql` was taken for SQLite before: it now needs a server and a
  `ConnectionString`.
- A MariaDB server has 10 seconds to accept a connection and 60 seconds to answer
  a query, or an hour for a change to the tables at the start. There was no limit.
  `timeout`, `readTimeout` and `writeTimeout` in `ConnectionString` set others.
- The times a message was worked on are empty in the database until it has
  been, not a date of all zeroes, which MySQL 8 refuses.
- A new database file is readable by its owner only, and missing folders are
  created.
- `SQLiteDatabasePath` unset or `""` still means `./messages.db`. A relative path
  still names an existing file from the working folder, but a new database is made
  relative to the config file's folder.
- A database on disk keeps everything unless you set `Database.RetentionDays`. One in
  memory (`:memory:`) now keeps processed messages for
  1 day instead of until the program stops. Unprocessed messages, and the newest
  `MaximumLookBehind` processed ones the similarity filter needs, are never
  deleted by age. A negative value stops the program.
- With `Database.Enabled: false`, only the messages that
  `PreviousMessageSimilarity` looks back at are kept in memory, and none
  without that filter.
- A database in memory, including a disabled one, takes at most 128 MB, or 16 MB
  in a 32-bit program. When it is three quarters full, the oldest processed
  messages and positions are deleted, with a warning. The similarity filter, the
  digest and the tracks then see less.

#### Queue

- `MessageQueueSize` unset or 0 means 1000. It is at most 1,000,000, and
  `ACARSHub.MaxConcurrentRequests` at most 1,000.
- When the queue is full, saved messages wait for room; without a database they
  are dropped and counted in the log. Standard input (`-i`) instead stops
  reading until there is room.

### Configuration

Finding the file:

- A config file that `-c` names and that is not there stops the program, with
  code 78 and a line that gives the path. It used to run as an empty config.
- With no `-c`, a missing file means an empty config, to be set up in the web
  interface. **So a typing mistake in `ACARS_PROCESSOR_CONFIG` starts a program that
  receives nothing and looks healthy.** `-check`, `-replay` and `-listen off` stop with
  78.
- Without `-c`, a `config.yaml` beside the program is used when the working
  folder has none.
- A config that cannot be used no longer ends the program while the web server is on.
  It runs with no pipeline, `/healthz` answers 503, and the interface shows what is
  wrong. With `-listen off` it ends with code 78. A script that looks for a bad config
  should use `-check`, which reports every problem and exits with 0 or 78.
- `SIGHUP` (Linux and macOS) reloads the file. It used to end the program.

What now stops a config from loading:

- A key set twice in one mapping, including two `<<:` lines. One of them silently
  replaced the other. Merge several anchors with `<<: [*a, *b]`.
- A second YAML document, anything after a `---` line that follows settings. It was
  never read. A `!!binary` key too.
- A filter that cannot work: one with only `Invert` or `FilterOnFailure`; an empty list;
  `RequireTerms` or `RequireRegexMatches` with no `Terms`, or a `Count` (also when left
  out) outside 1 to the number of terms; a `Similarity` outside 0 to 1; and negative
  numbers. Some of these filtered every message and others none.
- A regex, a receiver template or a `ReferenceGeolocation` that cannot be read.
- A `LogLevel`, `Database.Type` or Mastodon `Visibility` that does not exist, a
  port out of range, a negative number, a URL that is not `http://` or `https://`, and
  MariaDB enabled without a usable connection string.
- `Public` or `AllowUnredactedPublic` anywhere but under a receiver, or with no value.
  `Public: true` without `AllowUnredactedPublic: true` or a step that redacts. See
  [Receivers](configuration.md#receivers).
- A setting that names one of the program's [own
  files](configuration.md#secrets-and-files).

What is read differently:

- A setting that takes text is given what you wrote, with quotes or without.
  Before, YAML changed some text without quotes: `00` became `0`, `0123` became
  `83`, `1_000` became `1000`, and `NO` became `false`. Look for unquoted labels,
  flight prefixes, airline codes and passwords like these. A filter that never
  matched can match now. If a login worked only with the changed value, write
  that value.
- Merges follow the YAML rule wherever the `<<:` line is: a mapping's own keys
  win over merged ones, and in a list the earlier anchor wins. Before, a `<<:`
  written after a key replaced it. A merge replaces a whole block such as
  `Webhook:`, it does not combine the two.
- A key that is not a setting is now reported with its line number. It is a
  warning in every 3.x, and the key is ignored. A key in the wrong case
  (`loglevel`) is still used, with a warning, unless the right one is also there.
- A `${VAR}` that is not set is still replaced with nothing, but is now
  reported with its line number. Write `${VAR:-}` to say that is intended.
- A receiver or annotator without its required settings (`URL` for Discord,
  webhook and tar1090; `Server` and `AccessToken` for Mastodon; `APIKey` for New
  Relic and ADS-B Exchange) is now off and reported once at the start, instead
  of failing on every message.
- A webhook without `Method` uses `POST`. A Mastodon receiver without
  `Visibility` posts as `unlisted`, not with the account's own default.
- `ColorOutput` unset colours the log only when standard error is a terminal,
  so files and `docker logs` get no escape codes. `true` and `false` force it on
  or off. Copies of the old example config set `true`; remove that line to get
  the new behaviour.
- The profiler listens on `127.0.0.1` only. The old example config set
  `ProfilingPort: 6060`, which turns it on; remove that line unless you want it. The
  setting still works, with a warning. It is now `-profile-port`.
- An argument that is not a flag stops the program with the usage and code 2. Extra
  arguments used to be ignored.

Secrets can be read from files. In a `URL` (Discord, webhook, tar1090),
`APIKey`, `ClientID`, `ClientSecret`, `AccessToken`, `ConnectionString` or
header `Value`, `file:PATH` is replaced with the trimmed contents of
that file. A relative path starts at the config file's folder. A Docker
Compose example:

```yaml
services:
  better-acars-processor:
    secrets: [discord_webhook]
secrets:
  discord_webhook:
    file: ./discord_webhook.txt
```

with `URL: file:/run/secrets/discord_webhook` in the config.

### Filters

- A filter option that cannot be checked, because of an error or because the
  message lacks the data (no distance, no frequency), now follows
  `FilterOnFailure`: with `true` the message is filtered, and the default lets it
  through. `Invert` no longer flips that answer. So a step with
  `FilterOnFailure: true` and `BelowDistanceMi` now drops aircraft with no known
  position, and an inverted distance filter no longer drops them.
- A regex used twice no longer leaves the ones after it unusable.
- `HasText: false` now means "only messages without text". It used to act like
  `true`.
- `More` and `ASSStatus` work. They used to filter every message. `More: false`
  keeps only messages without the flag. `ASSStatus` can only be checked on ACARS
  messages that carry it, and `More` needs the field
  `ACARSMessage.More` or `VDLM2Message.VDL2.AVLC.ACARS.More`, so a
  `SelectedFields` list that drops it leaves the option unchecked.
- The signal options are now `AboveSignaldB` and `BelowSignaldB`: the level is
  relative to the decoder's reference, not dBm. `AboveSignaldBm` and
  `BelowSignaldBm` work until 4.0, with a warning.
  None of them used to run (and with `FilterOnFailure: true` they filtered every
  message), so check the numbers before you rely on them. A message with no
  level cannot be checked; a level of 0 is one like any other, and so is a setting
  of 0.
- `Emergency` works. It reads the emergency state and squawk that tar1090 or
  ADS-B Exchange add, so it needs one of them in an earlier step.
- `Frequency` is in MHz (`136.975`) for both ACARS and VDLM2. It used to match
  only a value in Hz (`136975000`). One of 1,000,000 or more is still read as Hz,
  with a warning. One in kHz never matched, and is warned about.
- `DictionaryPhraseLengthMinimum` counts only words that follow one another. A
  shorter run used to carry on past other words, so some messages now have a
  lower count and are filtered. Line breaks and tabs now separate words, so text
  laid out over several lines can get a higher count.
- `PreviousMessageSimilarity` compares with the newest messages. It compared
  with the oldest ones, so on an existing database expect more messages to be
  filtered. A message with no text cannot be compared, so it follows
  `FilterOnFailure` and `Invert` does not apply.
- `FromTower` is now called `FromGroundStation`. The old name works until 4.0, with a
  warning. It and `FromAircraft` use the direction in `ACARSProcessor.From`
  instead of the flight number. `FromAircraft` used to act like `FromTower`, so
  `FromAircraft: true` now gives the opposite result. `false` asks for the other
  direction. A `SelectedFields` list on a source now needs
  `ACARSProcessor.From`, or the direction cannot be checked.

### Receivers, fields and links

- Renamed fields. Messages carry both names until 4.0, and a `SelectedFields`
  list with an old name still selects the field. `-check` and the start name each
  old name your config uses, so move templates and lists to the new names:

  | Old | New |
  | --- | --- |
  | `ACARSProcessor.SignalLeveldBm` | `ACARSProcessor.SignalLeveldB` |
  | `ACARSMessage.SignaldBm` | `ACARSMessage.SignaldB` |
  | `Tar1090Annotator.GsFIXME` | `Tar1090Annotator.GroundSpeedKnots` |
  | `Tar1090Annotator.NICFIXME` | `Tar1090Annotator.NavigationIntegrityCategory` |
  | `Tar1090Annotator.RCFIXME` | `Tar1090Annotator.RadiusOfContainment` |
  | `Tar1090Annotator.AircraftTailCode` | `Tar1090Annotator.Callsign` |
  | `ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettinghPa` | `...NavAltimeterSettingHPa` |
  | `ADSBExchangeAnnotator.Aircraft.[0].NacAltitudeMCP` | `...NavAltitudeMCP` |
  | `ADSBExchangeAnnotator.Aircraft.[0].RSSISignalPowerdBm` | `...RSSISignalPowerdB` |
  | `Tar1090Annotator.RSSISignalPowerdBm` | `Tar1090Annotator.RSSISignalPowerdB` |
  | `ADSBProvidersAnnotator.RSSISignalPowerdBm` | `ADSBProvidersAnnotator.RSSISignalPowerdB` |

  `RSSISignalPowerdB` is in dB below the receiver's full scale, and `SignaldB` is
  relative to the decoder's reference. They never were in dBm. The database column
  is still `signald_bm`.
- `-check` and the start warn about a field name that no message has, in
  `SelectedFields`, the Discord color fields, a template, a condition or an
  `Expression`.
- `ACARSHub.VDLM2.SelectedFields` now applies to VDLM2 messages. They used the
  ACARS list, so check the VDLM2 one has every field your steps need.
- tar1090 `SelectedFields` is now applied to the fields tar1090 adds. It did
  nothing before, so check the list, or remove it to keep every field.
- The default field lists of both annotators now name the fields they really add
  (`Tar1090Annotator.Squawk`, `ADSBExchangeAnnotator.Aircraft.[0].Squawk`). The
  old lists had `Tar1090.` names that nothing emits. Selecting a list such as
  `Tar1090Annotator.NavModes` keeps all of its items.
- Templates have a `json` function, which writes a value with its quotes and
  escaping. The old webhook example looked up a field name with
  quotes in it and always sent `<no value>`, and the Discord and Mastodon ones
  did so for VDLM2 messages. If you copied them, use
  `ACARSProcessor.TailCode` and `ACARSProcessor.MessageText`.
- A webhook template written as `"text": "{{ index . "ACARSProcessor.MessageText" }}"`
  still renders as before, but a quote or line break in a message makes its JSON
  invalid. `-check` and the start now warn about it. Write
  `"text": {{ json (index . "ACARSProcessor.MessageText") }}`, without quotes.
- The webhook sends `Content-Type: application/json` unless `Headers` sets one.
- A Mastodon receiver without `PostGoTemplate` posts the tail code and text
  instead of an empty status. A webhook without `PayloadGoTemplate` sends both as
  JSON instead of an empty body, except with `GET` or `HEAD`. On a Mastodon
  account others can read, set `Public: true` and `Redact` before you run it.
- Mastodon: a post over 500 characters is cut instead of refused by the server.
  Set `MaxCharacters` if your server allows more. An `@` in a field value gets a
  zero-width space after it, so radio text cannot mention accounts.
- Discord: messages never ping anyone, long text is cut to Discord's limits,
  and sends wait for the webhook's rate limit. The webhook is called with
  `?wait=true`, so that it answers with the ID of the post.
- Discord: a plain post (`Embed: false`) whose text is over 2,000 characters
  carries the whole text as an attached file, `message.txt`. The file has every
  field, including ones that used to be cut off, such as the raw decoder fields
  and the station ID. If the channel is public, choose what is sent with a
  `Filter` step's `SelectedFields`.
- Discord without a template: empty fields are left out, the `ACARSProcessor.`
  fields come first and the decoded JSON fields (`Libacars`, `ARINC622`,
  `XID`, `X25`) last, so they are what a long message loses. Only the known time
  fields are shown as Discord timestamps.
- Discord: the embed title names the sender from `ACARSProcessor.From`, not
  from the flight number, and names none if that field is not selected.
- Discord `EmbedColorGradientField`: any numeric field works, values are
  clamped to 1 to 100, and 0 counts as a value. `EmbedColorGradientSteps` now does
  something: a config that lists colors there gets them. Remove the list to
  keep the built-in gradient.
- A Discord `URL` that is not a Discord webhook address
  (`https://discord.com/api/webhooks/...`) is warned about at the start. It
  is still used.
- Tracking, photo and ACARS Drama links are escaped, and empty when a message
  has no tail code. `TranslateLink` carries at most 1000 characters of the text
  and is empty without text.
- The ADS-B annotators add map links for the aircraft they find:
  `ACARSProcessor.ADSBExchangeLink`, `OSMLink` and `GoogleMapsLink`. A receiver that
  sends every field, such as Discord without `SelectedFields`, now shows them.

### Lookups

- ADS-B Exchange, tar1090 and the photo lookup ask by `ACARSProcessor.ICAO` first,
  then by tail code. If `SelectedFields` is set on a source, add
  `ACARSProcessor.ICAO`. An aircraft ADS-B Exchange does not know by address now costs
  two calls.
- The `Tar1090` and `ADSB` annotators now remember what they were
  told. ADS-B Exchange is asked about the same aircraft once in
  30 seconds, so a position can be up to 30 seconds old, and once in 5 minutes
  about one it did not know. tar1090's list is read at most once a second. After
  tar1090 fails to answer in time or replies with a server error, it is not asked
  again for a minute. Photo lookups are remembered too.
- tar1090: for an aircraft without a current position, the last known one is
  used while it is at most 5 minutes old, with its age in seconds in
  `Tar1090Annotator.SeenPosition`. An older one is left out, and with it the
  distance; tar1090 itself keeps it for 14 days.
- `AircraftDistanceNm` is new, so `AboveDistanceNm` and
  `BelowDistanceNm` now filter. If `SelectedFields` is set on an annotator or a
  filter step, add `ACARSProcessor.AircraftDistanceNm` to it.
- Values the service did not send, and positions of aircraft that
  were not found, are no longer filled with zeros. A template that names such a
  field gets `<no value>`.
- An empty `ReferenceGeolocation` gives no distance fields. It used to measure
  from 0,0.
- ADS-B Exchange: `AircraftAltitudeFeet` is now the altitude (`alt_geom`), not
  `nic_baro`, and `AircraftBarometerAltitudeFeet` is new. `APITimestamp` is in
  seconds. It was in milliseconds.
- The callsigns from tar1090 (`Tar1090Annotator.Callsign`) and ADS-B Exchange
  (`...Aircraft.[0].FlightNumber`) have no padding spaces at the end any more.

### Delivery and shutdown

- Every call to a receiver or lookup service has a timeout (15 seconds, 30 for
  a Mastodon post, 5 for a photo lookup), and a reply outside 2xx is now a failure.
  Failures that were silent before will show up in the log.
- A webhook or lookup address that answers a POST with a 301, 302 or 303
  redirect is a failure, and so is a redirect to a different host or port. Put the
  final address in the config.
- Errors and debug logs show only the host of a URL, and reply bodies are no
  longer logged.
- One failing receiver no longer stops the others.
- A failed send is retried up to 3 times, waiting about 30 seconds in all. A
  service that asks for a longer wait with `Retry-After` gets it, up to a minute
  for one message. Every receiver retries a rate limit (429) and a
  server that could not be reached. Discord also retries server errors (5xx)
  and lost connections, so it may now and then post twice. Other errors are not
  retried, and neither are lookups.
- When a receiver is still out of reach after those tries, the messages after it
  get one try each and no waiting, until a send works or the service answers. So
  a receiver that is down does not hold up the others.
- After a try that took more than a second to fail, such as one that ran into its
  time limit, the receiver is left alone for a minute: messages for it fail at
  once, without a try. Then one message tries it again. Once the receiver is
  back, it can take up to a minute until messages reach it.
- With the database enabled, a message counts as processed once every send
  worked or failed for good. If a send still fails in a way worth retrying, or
  was not tried, the message stays unprocessed. It goes through the steps again at
  the next start or Apply, and out to the receivers that have not got it, unless two
  receivers have the same settings: those get it again. You may move their steps
  meanwhile. A receiver whose settings you change, other than its password, counts
  as a new one and gets the message again. So does one with a `Delay`, as what it
  holds is lost at a stop. After 3 starts a message is given up and logged.
- Without a database nothing is kept: each message that a receiver could not get
  while it was down is lost for that receiver, and so are queued and unfinished
  messages at a stop.
- For a service that answers, but takes many seconds to, give the receiver a
  `Delay`, such as `1s`. It then has a queue of its own and never holds up the others.
- A Discord webhook that answers 404 (deleted) is logged once and not called
  again until restart. The messages for it count and show as failed.
- On `SIGINT` or `SIGTERM` the program stops receiving, gives the messages
  being processed 10 seconds to finish, cancels the rest and closes the
  database. A second signal ends it at once.

### Log lines

- The first log line after loading the config names it, with the
  number of steps, the sources, the receiver types and the database.
- A summary of the counts since the start (received, skipped, dropped, filtered,
  finished, sent, failed, and how many are in the queue) is logged every 10
  minutes.
- The line for a message no filter stopped says "finished after all N
  steps, took ..." instead of naming a step after the last one, and a filtered
  one says "filtered in step N by ..., took ...". It names only the option that
  filtered. For a message that is filtered because an option could not be checked, it
  says `no value to check`. Update anything that matches these lines. The wording can
  change again in any 3.x.
