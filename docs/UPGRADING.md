# Upgrading

Notes for people moving from `tyzbit/acars-processor` 1.x or 2.x to this fork,
and between releases of this fork.

## Upgrading from 1.x or 2.x

Do these in order. The sections under 3.0.0 give the details.

1. **Keep a way back.** Stop the old program and copy your config and database.
   For MariaDB, dump the database. 3.0.0 renames database columns, so going back
   needs the copy.
2. **From 1.x only: replace your LLM steps.** `Ollama` and `OpenAI` filters and
   annotators, `LLMProcessedNumberAbove`, `LLMProcessedNumberBelow` and the
   `ACARSProcessor.LLM...` fields are gone (upstream removed them in v2.0.0).
   The config still loads, with a warning, and **those steps now do nothing, so
   every message they stopped reaches your receivers.** Add other filters before
   you go live. One exception: a `Builtin` filter holding only
   `LLMProcessedNumberAbove` or `Below` with `FilterOnFailure` or `Invert` stops
   the program at the start ("the filter sets no check"), so remove it.
   An LLM filter and annotator are coming back: see
   [Unreleased](#unreleased).
3. **Install it under its new name**: the binary `better-acars-processor` or the
   image `ghcr.io/wptk-org/better-acars-processor` (not released yet: see
   [docs/install.md](install.md)). In Docker, mount a folder at
   `/data`, owned by user 10001, holding `config.yaml` and the database (see
   [Container](#container)).
4. **Point the sources at acars_router** (TCP 15550 and 15555) if they name ACARS
   Hub.
5. **Check the config** with `-check`, and fix what it reports. Remove
   `ColorOutput: true` and `ProfilingPort: 6060` if you copied them from the old
   example and do not want them.
6. **Look at your filters again.** Some never ran before and some did the
   opposite of what they said: see [Filters](#filters). The one most people meet:
   the old example has `BelowDistanceMi: 100.0` with `FilterOnFailure: true`, and an
   aircraft with no known distance used to count as 0 miles away. Now only messages
   of aircraft your tar1090 sees are posted, and the log says
   `BelowDistanceMi: no value to check` for the others. Without
   `FilterOnFailure` they are posted too. Partial and repeated
   blocks and labels `_d`, `Q0` and `SQ` are no longer processed. If you use
   `SelectedFields`, add the new fields you need, such as `ACARSProcessor.From`
   and `ACARSProcessor.ICAO`.
7. **Mark public receivers** `Public: true`.
8. **Try it without sending**: `-dry-run` receives as usual, uses a database in
   memory and logs what would be sent. Then start it.

The database tables of 1.0.0 to 2.0.3 have the same columns. The upgrade is
tested with a 2.0.3 database.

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

## Unreleased

Check these before you restart:

- `Public` and `AllowUnredactedPublic` are read only under a receiver, such as
  `Send.Discord`. Anywhere else, at any spelling of the case, the program now
  does not start: it used to warn and treat the feed as private. To share them
  between receivers, put the anchor under a top-level key starting `x-` and
  merge it with `<<:`. Run `-check` to find them. `Public:` with no value is an
  error too.
- A key set twice in one mapping, including two `<<:` lines, now stops the
  program. Before, one of them silently replaced the other. Merge several
  anchors with `<<: [*a, *b]`.
- Merges follow the YAML rule wherever the `<<:` line is: a mapping's own keys
  win over merged ones, and in a list the earlier anchor wins. Before, a `<<:`
  written after a key replaced it. A merge replaces a whole block such as
  `Webhook:`, it does not combine the two.
- A second YAML document, anything after a `---` line that follows settings, now
  stops the program. It was never read. A `!!binary` key stops it too.
- A setting that takes text is given what you wrote, with quotes or without.
  Before, YAML changed some text without quotes: `00` became `0`, `0123` became
  `83`, `1_000` became `1000`, and `NO` became `false`. Look for unquoted labels,
  flight prefixes, airline codes and passwords like these. A filter that never
  matched can match now. If a login worked only with the changed value, write
  that value. A `Redact.Salt` like these gives other pseudonyms than before.
- `MessageQueueSize` over 1,000,000 or `ACARSHub.MaxConcurrentRequests` over 1,000
  stops the program with an error. Such a number could use up the memory before
  the first message.
- A plain (`Embed: false`) Discord post whose text is over 2,000 characters now
  carries the whole text as an attached file, `message.txt`. The file has every
  field, including ones that used to be cut off, such as the raw decoder fields
  and the station ID. If the channel is public, choose what is sent with a
  `Filter` step's `SelectedFields`.
- Mastodon posts are cut by a stricter count of links: an address without a
  common ending such as `.com`, or not after a space, counts as written.
- Discord's `EmbedColorGradientSteps` now does something. A config that lists
  colors there, such as the green, yellow and red of
  `examples/config_all_options.yaml`, gets those colors from now on. Remove the list to
  keep the built-in gradient.
- `/api/messages` and `/events` no longer carry the `ADSBdbAnnotator.Route`
  fields, or weather for the destination of an adsbdb route.

The new annotators are off until you turn them on. See
[THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md) before using a new source.

- New annotators `Airframes`, `AircraftDB`, `FAA`, `Airports`, `Weather` and
  `GroundStation`: see the [configuration](configuration.md#annotators). The new
  fields appear wherever a receiver sends every field.
- `Weather` takes the destination from the message text, not the first airport
  named there.
- `AircraftDB` and `FAA` download data while running, into
  `ReferenceDataDirectory` (by default `reference-data` beside the config file,
  so `/data/reference-data` in the container, which must stay writable). A file
  with fewer than 100,000 aircraft, such as a trimmed copy named in `URL`, is
  refused.
- `Airframes` sends a `Public` receiver no flight, flight airline, origin or
  destination, and nothing else either unless `AllowPublicRepost` is set.
  `/api/messages` and `/events` carry none of those four either. It gives a
  route only for a message with a flight number. A `Filter`'s `SelectedFields`
  keeps the credit line with any Airframes field it keeps.
- `Airframes` also adds `AirframesAnnotator.Instruction` to a CPDLC reply from an
  aircraft: the ground's message it answers, sent in the 5 minutes before. No
  `Public` receiver, `/api/messages` or `/events` gets it. Replies that only say
  `WILCO` or `ROGER` are dropped by default (below), so they get one only with
  `Intake.KeepCPDLCAcknowledgments` on. Ground messages are heard less often
  than replies (about 1 reply in 6 found its instruction in one live hour), so
  the field is often absent.
- `Filter.LLM` and `Annotate.LLM` are new, off until configured: see
  [docs/llm.md](llm.md). For 1.x `Ollama` and `OpenAI` blocks: move them to
  `LLM`, end `URL` in `/v1`, keep `UserPrompt`, `SystemPrompt`, `Model`,
  `APIKey`, `Timeout`, `FilterOnFailure`, `Invert` and `SelectedFields`, and drop
  `Options` and the retry settings (context size is set in Ollama). A cloud
  service needs `MessageTextLeavesThisMachine: true`. `FilterOnFailure` defaults
  to false, and on an annotator it is gone, as it did nothing.
- `LLMProcessedNumberAbove`, `LLMProcessedNumberBelow` and the 1.x
  `ACARSProcessor.LLM...` fields work again.
- `ACARSProcessorSettings.LLM.DailyRequestLimit: 0` and `DailyTokenLimit: 0` now
  mean none, so no model is asked and messages go on as after a failed call. In
  `v3.0.0-rc.3` they meant the defaults. The defaults were raised too: unset was
  1,000 requests and 500,000 tokens a day, and is now 5,000 and 2,000,000. Write
  the old numbers to keep them.
- The database gains one small table, `llm_usages`, for the daily limits.
- A CPDLC reply whose whole content is `WILCO` or `ROGER` is now dropped when
  received. To keep these, set
  `ACARSProcessorSettings.ACARSHub.Intake.KeepCPDLCAcknowledgments: true`. A
  reply with anything more in it is always kept.
- `ACARSProcessor.Kind` is `CPDLC` or `ADS-C` for ACARS messages that carry one
  (it was `ACARS`).
- New fields: `ACARSProcessor.Translation`, `TranslatedText`,
  `DecodedLatitude`, `DecodedLongitude`, `DecodedAltitudeFeet` and
  `DecodedPositionSource`. If you use `SelectedFields`, add the ones you want.
  `DepartureAirport`, `DestinationAirport`, `ETA` and the gate and wheels times
  are now also filled from the message's text when the feed leaves them empty.
  A message that says them also has `ReportType`, `AlternateAirport`,
  `DepartureRunway`, `ArrivalRunway`, `OutsideAirTemperatureC`,
  `WindDirectionDegrees` and `WindSpeedKnots`.
- Since `v3.0.0-rc.3`, a message whose own time is more than 5 minutes before it
  was received has none of the `Decoded...` position fields, as its aircraft has
  moved on. The position stays in `TranslatedText`, with its time. Such messages
  go by the ADS-B position in `Geofence`, the tracks and the map, or have none.
  Only the time of day is compared, because the dates in these messages are not
  reliable, so a report more than 12 hours old can still pass for a new one.
- Since `v3.0.0-rc.3`, an altitude of exactly 0 feet that the Airframes decoder
  gives is left out of `DecodedAltitudeFeet` and `TranslatedText`: it is what
  the decoder makes of an altitude the message leaves blank. An altitude below
  -2,000 or above 60,000 feet, and an outside air temperature below -90 or above
  60 degrees Celsius, are left out of the words too.
- `MapURL` draws its map from the position the aircraft's message gives, and
  from an annotator's only without one, as `Geofence` does. More posts carry a
  map, and your map service is told those positions. A position in a message
  from the ground is not used: it is not where the aircraft is.
- The program is larger and uses more memory, about 30 MB, for the decoder,
  which is loaded at the first message.
- `Filter.Geofence` and `HTTPServer.Tracks` are new and off unless set. A source's
  or filter's `SelectedFields` does not affect them. An ADS-B annotator's does:
  keep its position fields there. A polygon that goes round a pole stops the
  program at load: use a circle there.

Filtering, watchlists and privacy, also off unless you set it:

- New filter options `TailCodes`, `FlightNumbers`, `FlightPrefixes`,
  `StationIDs` and their `Exclude...` forms, and `ExcludeLabels`. They ignore
  case, and tail codes also hyphens, periods and spaces. `TailCode`,
  `FlightNumber` and `StationID` still compare exactly.
- New `Filter.Cooldown` block: a per-aircraft, per-flight or per-station limit.
  It is kept in memory and never drops an emergency.
- New filter option `Fields`: conditions (`eq`, `in`, `regex`, `gt`, `gte`, `lt`,
  `lte`, `nonempty`) on any field. A missing field meets none.
- New filter option `Expression` (the `expr` language), checked when the config
  loads.
- New filter options `MaximumDecodeErrors` and `MaximumGarbledShare`.
- New `InvertResult` option, and `Unless` and `SkipRemainingFilters` in a filter
  step. `Invert` means what it did.
- New filter options `Squawks` and `EmergencyStatus`, and Discord
  `HighlightEmergency` and `EmergencyRoleID`.
- New `ACARSHub.Intake.DropBlankText`, which drops ACARS messages with no text
  before they are saved.
- New `WordAlerts` filter option: whole words, built-in keyword packs and
  regexes, with labels to skip and phrases to leave out. `RequireTerms` and the
  other old text options are unchanged.
- New filter options `MinTextLength` and `MaxTextLength`, in characters.
- New `DatabaseFlags` on `Tar1090` and `ADSBProviders`, and `Military` and
  `Interesting` filter options. They know only aircraft the database lists.
- New `Annotate.Label` annotator (`LabelDescription`), and `group:NAME` entries
  in label lists. Since `v3.0.0-rc.3`, `group:atc` also has `A0`, `A5`, `A7`,
  `A8`, `AC`, `AD`, `B0`, `B4`, `B5`, `B7`, `B8`, `BC` and `BD`, so a filter that
  uses it matches more messages.
- New `Annotate.Watchlist` annotator. With `URL` it downloads a list and keeps
  a copy (`plane-alert-db-<mark of the URL>.csv`) beside the config file, which
  must then be writable.
- New filter options `WatchlistHit` and `WatchlistCategories`.
- New `Redact` step member, off unless `Enabled`.
- In a step after a redacting one, tail, flight and station lists and most
  cooldowns are refused at start.
- Redaction hides the message's own flight number however its airline and number
  are split, and the number on its own even when it has one or two digits.
- A Mastodon receiver without `PostGoTemplate` posts the tail code and text
  instead of an empty status. A webhook without `PayloadGoTemplate` sends both as
  JSON instead of an empty body, except with `GET` or `HEAD`. On a Mastodon
  account others can read, set `Public: true` and `Redact` before you run it, as
  the default post holds the tail code and the text.
- A `Geofence` whose only ADS-B annotator comes after a redacting step is
  refused at start.
- `HTTPServer.Tracks` keeps no positions while any step redacts.
- A `Public` receiver now also starts without `AllowUnredactedPublic` when
  `Redact` is on in front of it. Masking text is a best effort: check what it
  leaves before posting. `Forward` and the digest still need the setting.
- `ACARSProcessor.From` (and `From` in the database) is now `Ground station`
  where it was `Tower`. A template, webhook consumer, script or query that
  compares it with `"Tower"` must compare with `"Ground station"`. Rows already
  in the database are rewritten at the next start (a backup is made first, as
  for any change). A Discord embed colored by `ACARSProcessor.From` takes a
  different color for ground stations, and the title reads "ACARS Message from
  Ground station".
- The filter option `FromTower` is now called `FromGroundStation`, in `Builtin`
  and in `Unless`. The old name works until 4.0, and `-check` warns. Setting
  both to different values stops the program.
- A condition or `Expression` on `From` that looks for `Tower`, and a template that
  does, is warned about: write `Ground station`.

The web interface (see [configuration.md](configuration.md#the-interface)):

- The web server is on by default, at `127.0.0.1:15580`; the image listens on
  `:15580`. If that port is taken the program stops: set `-listen` or
  `ACARS_PROCESSOR_LISTEN`. `off` turns the server off.
- `HTTPServer.Address` becomes `-listen` or `ACARS_PROCESSOR_LISTEN`, and
  `ProfilingPort` becomes `-profile-port` or `ACARS_PROCESSOR_PROFILE_PORT`. The
  old keys still work when no flag or variable is set, and the check warns.
  `-profile-port` on a port that cannot be bound stops the start with an error
  that names the port; `ProfilingPort` in the file still only warns.
  `HTTPServer.Tracks` no longer needs `HTTPServer.Address`.
- `/api/*` needs a login. The first start logs a setup code and saves it in
  `setup-code.txt` beside the config file; open the interface, enter the code
  and choose a password. Anything that read `/api/messages`, `/events` or
  `/api/tracks` needs a session now.
- `acars_processor_filtered_total` in `/metrics` has the label `step="s1"` for the
  first step, as the other step metrics do, where it had `step="1"`. Change the
  queries that use it.
- `/metrics` needs a session or the metrics token (`Authorization: Bearer`),
  also from the same machine. Make the token in Settings, Login and access.
  `/healthz` still answers 200 or 503 to any allowed host name, but the lines
  that say which source is down or why a start failed need a session. A
  container's health output shows only `down` or `not running`. It also answers
  503 when a `tcp-listen` or `udp-listen` source has been unable to use its port,
  or the database has taken no message, for over 2 minutes.
- The server answers only to allowed host names, with 421 otherwise. Behind a
  tunnel or reverse proxy, set the interface up through its public name, or add
  it under Login and access, and list the proxy's address as a trusted proxy:
  `127.0.0.1` for one on the same machine, and another address when this
  program runs in Docker. See
  [install.md](install.md#behind-a-reverse-proxy-or-a-tunnel).
- `/events` is gone. Use `/api/events`, which needs a login and sends typed
  events. `/api/messages` is no longer an array: it answers
  `{kept, keptAttention, attentionCap, total, since, preview, messages}`, and
  each message carries its trace.
- Apply restarts the pipeline. The counters, the duplicate and cooldown memory
  start again, and lines that arrive by UDP during the restart are lost. Apply,
  Restore and Load the file on disk in the interface refuse while delayed sends
  wait, or, with the database off, messages that have not had their turn, unless
  you confirm: they are dropped and logged. `SIGHUP` (Linux and
  macOS) reloads the file and drops them without asking.
- With the server on, a config that fails its check no longer exits 78. The
  program keeps running with no pipeline until a config that passes is applied
  or restored. A check that must stop the program, such as one in a script,
  should use `-check` or `-listen off`.
- A config that fails to start after Apply stays in place. Nothing starts the
  old one by itself: use Restore previous. `config.previous.yaml` holds the
  config that Apply replaced, or the one before it if that one never started.
  The program remembers that it never started until it restarts, so use Restore
  previous before a restart.
- The image sets `ACARS_PROCESSOR_LISTEN=:15580`, which wins over
  `HTTPServer.Address` in the file (the start warns) and over `off` in it. An
  upgraded container that published 8080 must publish 15580, and the server
  cannot be turned off from the file there. Use `-listen off` or set the
  variable. A container started with `-listen` must also set the variable, as the
  health check does not see flags.
- The compose example keeps the config in `./config/config.yaml`, mounted at
  `/config`, instead of `./config.yaml`. The folder must be writable by user
  10001, because the interface keeps the password (`auth.json`), the draft and
  the previous config beside the config file. Make it before you start the
  example, which on Linux does not start without it: see
  [installing](install.md#the-compose-example). The example needs Compose 2 or
  newer. The database stays in the `data` volume as `/data/messages.db`: set
  `SQLiteDatabasePath: /data/messages.db`, as `examples/config.yaml` does.
- `BlockPrivateAddresses` and `AllowedPrivateAddresses` now apply to `Forward`
  and `MQTT` receivers. If `BlockPrivateAddresses` is on and one of them points
  at a broker or server on your own network, list that host or range in
  `AllowedPrivateAddresses`.
- Log lines for filtered messages name only the option that filtered, and say
  "inverted" in words where they showed `_INVERTED_`. For a message that is
  filtered because an option could not be checked, they say `no value to check`.
- A message whose decoder JSON has no signal level no longer carries
  `ACARSProcessor.SignalLeveldB` (it used to carry 0). Rows saved earlier keep
  their 0.
- Recording is off unless `Recording.KeepMegabytes` is above 0. When on, the
  `recording` folder beside the config file holds the unredacted lines. See
  [legal.md](legal.md).
- A setting that names a file may not name one of the program's own files (the
  list is in [Secrets and files](configuration.md#secrets-and-files)). A config
  that does stops loading, with a line that names the setting: choose another
  file. A watchlist whose `CacheFile` and `URL` together give the name of one
  of them is refused the same way.
- The interface's session cookie is named for the port in the `Host` the program
  is reached by: `bap_session_15580`, and `__Host-bap_session_15580` over HTTPS.
  Sign in once more after you upgrade. A reverse proxy or tunnel on port 80 or
  443 that passes on the `Host` the browser sent gives the program a `Host` with
  no port, and then the names stay `bap_session` and `__Host-bap_session`. A
  proxy that sets `Host` to the program's own address gives the name with that
  port. A proxy rule that names the cookie, to pass it, strip it or pin a
  session to it, must name the one in use. Two programs on one machine, on
  two ports, no longer sign each other out. A second cookie, named the same with
  `bap_known` in place of `bap_session`, only gives a browser that has logged in
  before tries of its own at the password; let it through as well.
- `schema.json` gives `Host` and `Port` of the ACARS and VDLM2 connections as
  `examples`, where it had `default`. Nothing changes in a config: a source with
  no `Host` was never turned on by them. A tool that read these two as defaults
  should stop. The same goes for `Server` of Mastodon. Its `ClientID`,
  `ClientSecret` and `AccessToken` had a default that was a made-up text, and have
  none now.
- Going back to an older program: it ignores the new files (`auth.json`,
  `config.draft.yaml`, `config.previous.yaml`, `setup-code.txt` and
  `recording/`), and its `/api/messages` has no login on loopback.

## 3.0.0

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
- An existing database is upgraded at the first start (see "Database" below).

### Container

- The image has a health check. It does nothing until you set
  `ACARSProcessorSettings.HTTPServer.Address` (`127.0.0.1:8080` stays inside
  the container). Then the container is unhealthy while a source has been
  disconnected for over 2 minutes. No messages is not a failure. It reads the
  config the same way the program does without flags: if you name another file,
  use `ACARS_PROCESSOR_CONFIG` rather than `-c`. The server starts after the
  database is ready, and the first 10 minutes of failed checks are not counted,
  to leave time for the upgrade of a large database.
- [examples/docker-compose.yml](../examples/docker-compose.yml) is a complete
  setup with acars_router and tar1090.
- Release images are built for `linux/amd64`, `linux/arm64` and
  `linux/arm/v7`.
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
  in `/data`, the program stops and says so. Move the database (with its `-wal`
  and `-shm` files) into the folder mounted at `/data`, owned by user 10001.

### Sources, messages and database

#### Connecting

- New, off unless set: `Transport: tcp-listen` or `udp-listen` on
  `ACARSHub.ACARS` or `ACARSHub.VDLM2` waits on `Port` for a decoder or router
  to send JSON to this program, one message to a line. `Host` is then the
  address to listen on, and unset means every address. Nothing checks who sends,
  so do not open the port to a network you do not trust. In Docker, publish the
  port (`5550:5550/udp` for UDP). Unset `Transport` is `tcp`, which connects as
  before. ZMQ is not supported.
- No host is set for you: the program connects only where `Host` is set, and
  `Port` then defaults to 15550 (ACARS) or 15555 (VDLM2), which acars_router
  serves. The example config names `acars_router`.
  ACARS Hub v4 removed its relay ports (TCP 15550 to 15558), so a config that
  names `acarshub` as the host needs to point at your router. ACARS Hub itself
  now reads the router's ZMQ ports, which this program does not.
- New, off unless set: `ACARSHub.Additional` lists more connections that carry
  ACARS-format JSON, such as IMSL and IRDM, each with `Tag`, `Host`, `Port` and
  `Transport`. Their messages, and only theirs, have the tag in
  `ACARSProcessor.SourceTag`, and are handled as ACARS ones with `ACARS.SelectedFields`, so add that field to
  the list if it has one. For example:

  ```yaml
  ACARSHub:
    Additional:
      - { Tag: IMSL, Host: acars_router, Port: 15557 }
      - { Tag: IRDM, Host: acars_router, Port: 15558 }
  ```

- acars_router's ports, by kind of message:

  | Kind | It serves TCP (this program connects) | It can send to a listener here |
  | --- | --- | --- |
  | ACARS | 15550 | `AR_SEND_UDP_ACARS`, `AR_SEND_TCP_ACARS` |
  | VDLM2 | 15555 | `AR_SEND_UDP_VDLM2`, `AR_SEND_TCP_VDLM2` |
  | Inmarsat L-band (IMSL) | 15557 | `AR_SEND_UDP_IMSL`, `AR_SEND_TCP_IMSL` |
  | Iridium (IRDM) | 15558 | `AR_SEND_UDP_IRDM`, `AR_SEND_TCP_IRDM` |

  Each `AR_SEND_` variable takes `host:port`: this program's host and the `Port`
  of a `udp-listen` or `tcp-listen` connection. The router does not serve the
  ports inside its container to other hosts unless they are published.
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
| VDLM2 XID frames | `KeepXID: true` |
| Other VDLM2 X.25 frames | `KeepX25: true` |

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

- `ACARSProcessor.From` (`Aircraft` or `Tower`) now comes from the VDLM2 source
  address type or the block ID, not from whether there is a flight number.
- `Acknowledge` is text: `true`, `false` or the letter sent.
- ACARS `App.Version` is now filled in (decoders send it as `ver`).
- New fields, listed in [default_fields.md](default_fields.md), include
  `ACARSProcessor.Kind`, `ICAO`, `Partial`, `BlockID`, `MessageNumber`,
  `Sublabel`, `MFI` and `ARINC622`. If you use `SelectedFields`, add the ones
  you want.
- `ACARSProcessor.ThumbnailLink` and `ImageLink` are empty: photos are no
  longer looked up while a message is received. They are filled when a message
  is sent, after the filters, with the photographer in
  `ACARSProcessor.ImageCredit`.

#### Database

- An existing SQLite database is copied to
  `<database>.<date>-<time>.bak` beside it before new columns are added. Delete
  the copy when you are satisfied. If the upgrade does not finish, the next start
  keeps that copy and makes no other, unless messages were saved since. A copy
  that was cut off, ending in `.bak.partial`, is deleted at the next start.
- MariaDB users: dump the database before upgrading. No automatic backup is
  made for MariaDB.
- A MariaDB server has 10 seconds to accept a connection and 60 seconds to answer
  a query, or an hour for a change to the tables at the start. There was no limit.
  `timeout`, `readTimeout` and `writeTimeout` in `ConnectionString` set others.
- The VDLM2 columns `address`, `type` and `status` are renamed to
  `dst_address`, `dst_type` and `src_status`, and `src_address` and `src_type`
  are new. The source's address and type were not stored before, so old rows
  have none. MariaDB needs version 10.5.2 or later for the rename.
- The times a message was worked on are now empty in the database until it has
  been, not a date of all zeroes, which MySQL 8 refuses. Going back to
  3.0.0-rc.3 works: it reads an empty time as unset. With MySQL 8 it saves
  nothing, as before.
- `Type` must be empty, `sqlite`, `mariadb` or `mysql`. Anything else stops the
  program.
- A new database file is readable by its owner only, and missing folders are
  created. The file beside it that ends in `-wal`, which holds the newest messages,
  gets the permissions of the database.
- `SQLiteDatabasePath` unset or `""` still means `./messages.db`.
- The first start turns on SQLite's incremental `auto_vacuum`, which rewrites
  the whole file once (`VACUUM`), after the backup. It needs free disk space of
  about twice the database's size, and a large database takes a while.
  `VACUUM` writes its temporary copy to `SQLITE_TMPDIR`, or else the system's
  temporary folder (`/tmp` in the container), not beside the database. If it
  fails, the program logs a warning, runs without it and tries again at the
  next start. No backup is made when this is the only change.
- Indexes are added for reading recent and old messages.
- `Database.RetentionDays` is new. A database on disk keeps everything unless
  you set it. A database in memory (`:memory:`) now keeps processed messages for
  1 day instead of until the program stops. Unprocessed messages, and the newest
  `MaximumLookBehind` processed ones the similarity filter needs, are never
  deleted by age. A negative value stops the program.
- With `Database.Enabled: false`, only the messages that
  `PreviousMessageSimilarity` looks back at are kept in memory, and none
  without that filter.
- A database in memory, including a disabled one, takes at most 128 MB, or 16 MB
  in a 32-bit program. When it is three quarters full, the oldest processed
  messages and positions are deleted, with a warning. The similarity filter, the
  digest and the tracks then see less. Past the old limit the program ended.

#### Queue

- `MessageQueueSize` unset or 0 means 1000. It is at most 1,000,000, and
  `ACARSHub.MaxConcurrentRequests` at most 1,000.
- When the queue is full, saved messages wait for room; without a database they
  are dropped and counted in the log. Standard input (`-i`) instead stops
  reading until there is room.

### Configuration

- A config file that `-c` names and that is not there stops the program, with
  code 78 and a line that gives the path. It used to run as an empty config. With
  no `-c`, and also when `ACARS_PROCESSOR_CONFIG` names a file that is not there,
  the program starts on an empty config, to be set up in the web interface;
  `-check`, `-replay` and `-listen off` stop with 78.
- Unset settings now get their runtime value when the config loads:
  `LogLevel: info`, `MessageQueueSize: 1000`, `MaxConcurrentRequests: 1`,
  `Database.Type: sqlite` and `SQLiteDatabasePath: ./messages.db`. An ACARSHub
  `Host` without a `Port` uses 15550 (ACARS) or 15555 (VDLM2). A negative
  number stops the program.
- A webhook without `Method` uses `POST`. A Mastodon receiver without
  `Visibility` posts as `unlisted`, not with the account's own default.
- The schema now says that Discord `Embed`, `FormatText` and `FormatTimestamps`
  are off when unset, which is what the program always did.
- A `${VAR}` that is not set is still replaced with nothing, but is now
  reported with its line number. Write `${VAR:-}` to say that is intended.
- `-check` loads the config, reports every problem and exits without starting
  anything: 0 when it can be used, 78 when it cannot. With `-s` it checks the
  generated files without writing them.
- A key that is not a setting is now reported with its line number. It is a
  warning in every 3.x, and the key is ignored. A key in the wrong case
  (`loglevel`) is still used, with a warning, unless the right one is also there.
- Built-in filter settings that cannot work now stop the program: a filter with
  only `Invert` or `FilterOnFailure`; an empty list; `RequireTerms` or
  `RequireRegexMatches` with no `Terms`, or a `Count` (also when left out)
  outside 1 to the number of terms; a `Similarity` outside 0 to 1; and negative
  numbers. Some of these filtered every message and others none.
- A `LogLevel`, `Database.Type` or Mastodon `Visibility` that does not exist, a
  port out of range, a URL that is not `http://` or `https://`, and MariaDB
  enabled without a usable connection string stop the program when the config
  loads.
- A receiver or annotator without its required settings (`URL` for Discord,
  webhook and tar1090; `Server` and `AccessToken` for Mastodon; `APIKey` for New
  Relic and ADS-B Exchange) is now off and reported once at the start, instead
  of failing on every message.
- A receiver template that does not parse stops the program when the config
  loads, instead of failing on each message.
- Templates have a `json` function, which writes a value with its quotes and
  escaping: `{"tail_code": {{ json (index . "ACARSProcessor.TailCode") }}}`.
  The examples use it. The old webhook example looked up a field name with
  quotes in it and always sent `<no value>`, and the Discord and Mastodon ones
  did so for VDLM2 messages. If you copied them, use
  `ACARSProcessor.TailCode` and `ACARSProcessor.MessageText`.
- Secrets can be read from files: a `URL` (Discord, webhook, tar1090),
  `APIKey`, `ClientID`, `ClientSecret`, `AccessToken`, `ConnectionString` or
  header `Value` of the form `file:PATH` is replaced with the trimmed contents of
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
- `ColorOutput` unset colours the log only when standard error is a terminal,
  so files and `docker logs` get no escape codes. `true` and `false` force it on
  or off. Copies of the old example config set `true`; remove that line to get
  the new behaviour.
- The profiler listens on `127.0.0.1` only. The old example config set
  `ProfilingPort: 6060`, which turns it on; remove that line unless you want it.
- Without `-c`, a `config.yaml` beside the program is used when the working
  folder has none.
- A relative `SQLiteDatabasePath` still names an existing file from the working
  folder. A new database at a relative path is now created relative to the
  config file's folder, so Docker users with a mounted data folder should use an
  absolute `SQLiteDatabasePath` (an existing database is still found).
- `AboveSignaldB: 0` and `BelowSignaldB: 0` are now used. They were ignored.

### Filters

- A bad regex now stops the program when the config loads, with the step number
  and option name. A regex used twice no longer leaves the ones after it
  unusable.
- A filter option that cannot be checked, because of an error or because the
  message lacks the data (no distance, no frequency), now follows
  `FilterOnFailure`: with `true` the message is filtered, and the default lets it
  through. `Invert` no longer flips that answer. So a step with
  `FilterOnFailure: true` and `BelowDistanceMi` now drops aircraft with no known
  position, and an inverted distance filter no longer drops them.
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
  level cannot be checked; a level of 0 is one like any other.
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
  looser, and without both of the last two nothing is checked. A negative value,
  or one above 2147483647, here or in `MaxAgeSeconds` stops the program at load.
  `MaxAgeSeconds` filters messages older than that; do not use it when feeding
  saved traffic through `-i` (`-replay` handles it).

### Receivers, fields and links

- The webhook sends `Content-Type: application/json` unless `Headers` sets one.
- A webhook template written as `"text": "{{ index . "ACARSProcessor.MessageText" }}"`
  still renders as before, but a quote or line break in a message makes its JSON
  invalid. `-check` and the start now warn about it. Write
  `"text": {{ json (index . "ACARSProcessor.MessageText") }}`, without quotes.

- Templates have the functions `trunc`, `default`, `code`, `ts`, `formatTime`
  and `footer`. A Discord template can use `ts`, `code` and `footer` for what
  `FormatTimestamps`, `FormatText` and the field list do on their own.
  `ts` takes the value last, with an optional style before it:
  `{{ index . "ACARSProcessor.UnixTimestamp" | ts "F" }}`.
- New: the `ACARSProcessor.ReceivedAtISO8601` field, the
  `ACARSProcessorSettings.Timezone` setting (unset is UTC) and Discord
  `TimestampStyle`. A time zone or style that does not exist stops the program.
  Time zone data is built into the program. If you use `SelectedFields`, add
  `ACARSProcessor.ReceivedAtISO8601` to get it.
- New field `ACARSProcessor.UnixTimestampMs`, the time in milliseconds.

- Tracking, photo and ACARS Drama links are escaped, and empty when a message
  has no tail code. `TranslateLink` carries at most 1000 characters of the text
  and is empty without text.
- ADS-B Exchange and the photo lookup ask by `ACARSProcessor.ICAO` first, then by
  tail code. An aircraft ADS-B Exchange does not know by address now costs two
  calls. If `SelectedFields` is set on a source, add `ACARSProcessor.ICAO`.

- `ACARSHub.VDLM2.SelectedFields` now applies to VDLM2 messages. They used the
  ACARS list, so check the VDLM2 one has every field your steps need.

- tar1090 `SelectedFields` is now applied to the fields tar1090 adds. It did
  nothing before, so check the list, or remove it to keep every field.
- The default field lists of both annotators now name the fields they really add
  (`Tar1090Annotator.Squawk`, `ADSBExchangeAnnotator.Aircraft.[0].Squawk`). The
  old lists had `Tar1090.` names that nothing emits. Selecting a list such as
  `Tar1090Annotator.NavModes` keeps all of its items.

- Message text is cleaned when it is received: line endings become `\n`, other
  control characters are removed and space at both ends is trimmed.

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

  The last four and `ACARSMessage.SignaldB` are new since `v3.0.0-rc.3`.
  `RSSISignalPowerdB` is in dB below the receiver's full scale, and `SignaldB` is
  relative to the decoder's reference. They never were in dBm. The database column
  is still `signald_bm`.

- `-check` and the start warn about a field name that no message has, in
  `SelectedFields`, the Discord color fields, a template, a condition or an
  `Expression`.

- Discord without a template: empty fields are left out, the `ACARSProcessor.`
  fields come first, so that a message too long for Discord loses the source's
  own copies and the decoded JSON, not those. Only the known time fields are shown as Discord timestamps.
- `ADSBExchangeAnnotator.APITimestamp` is in seconds. It was in milliseconds.

- A Mastodon post over 500 characters is cut instead of refused by the server.
  Set `MaxCharacters` if your server allows more.

- New, off unless set: mark a receiver `Public: true` when anyone can read it.
  The program then stops at the start unless that receiver also has
  `AllowUnredactedPublic: true`. Set `Public` on existing public channels and
  accounts.

### Outside calls, receivers and lookups

- Every call to a receiver or lookup service has a timeout (15 seconds, 30 for
  a Mastodon post, 5 for a photo lookup), and a reply outside 2xx is now a failure.
  Failures that were silent before will show up in the log.
- A webhook or lookup address that answers a POST with a 301, 302 or 303
  redirect is a failure. Put the final address in the config.
- A redirect to a different host (or port) is not followed and is a failure.
  Followed redirects carry no `Referer`.
- Errors and debug logs show only the host of a URL, and reply bodies are no
  longer logged.
- One failing receiver no longer stops the others.
- Mastodon: an `@` in a field value gets a zero-width space after it, so radio
  text cannot mention accounts.
- A message still being processed when the program is stopped is processed
  again at the next start, so a receiver that already had it can get it twice.
- Discord: messages never ping anyone, long text is cut to Discord's limits,
  and sends wait for the webhook's rate limit.
- Discord: the embed title names the sender from `ACARSProcessor.From`, not
  from the flight number, and names none if that field is not selected.
- Discord: without a template, the decoded JSON fields (`Libacars`, `ARINC622`,
  `XID`, `X25`) are listed last, so they are what a long message loses.
- Discord `EmbedColorGradientField`: any numeric field works, values are
  clamped to 1 to 100, and 0 counts as a value.
- tar1090 finds an aircraft by `ACARSProcessor.ICAO` first, then by tail code.
  If `ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields` is set, add
  `ACARSProcessor.ICAO` to it.
- tar1090: for an aircraft without a current position, the last known one is
  used while it is at most 5 minutes old, with its age in seconds in
  `Tar1090Annotator.SeenPosition`. An older one is left out, and with it the
  distance; tar1090 itself keeps it for 14 days.
- Annotators: `AircraftDistanceNm` is new, so `AboveDistanceNm` and
  `BelowDistanceNm` now filter. If `SelectedFields` is set on an annotator or a
  filter step, add `ACARSProcessor.AircraftDistanceNm` to it.
- Annotators: values the service did not send, and positions of aircraft that
  were not found, are no longer filled with zeros. A template that names such a
  field gets `<no value>`.
- Annotators: an empty `ReferenceGeolocation` gives no distance fields, and an
  invalid one stops the program when the config loads. Both used to measure
  from 0,0.
- ADS-B Exchange: `AircraftAltitudeFeet` is now the altitude (`alt_geom`), not
  `nic_baro`, and `AircraftBarometerAltitudeFeet` is new.
- Photo lookups are cached.
- The callsigns from tar1090 (`Tar1090Annotator.Callsign`) and ADS-B Exchange
  (`...Aircraft.[0].FlightNumber`) have no padding spaces at the end any more.

### Delivery and shutdown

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
  while it was down is lost for that receiver.
- A receiver with a `Delay`, such as `1s`, has a queue of its own, so it never
  holds up the others, and it keeps its tries. Its messages are held in memory
  only: those still waiting at a stop or Apply are lost. Use one for a service
  that answers, but takes many seconds to.
- A Discord webhook that answers 404 (deleted) is logged once and not called
  again until restart. The messages for it count and show as failed.
- On `SIGINT` or `SIGTERM` the program stops receiving, gives the messages
  being processed 10 seconds to finish, cancels the rest and closes the
  database. A second signal ends it at once. A container stop should allow more
  than the Docker default of 10 seconds, for example `stop_grace_period: 120s`.
- With the database enabled, queued and unfinished messages are picked up again
  after a restart. Without a database that is not promised: they are lost.

### Inputs, ADS-B providers and routes

- The `Tar1090` and `ADSB` annotators you already use now cache what they were
  told. The `ADSB` annotator asks ADS-B Exchange about the same aircraft once in
  30 seconds, so a position can be up to 30 seconds old, and once in 5 minutes
  about one it did not know. tar1090's list is read at most once a second. A
  failed or unreadable reply is not remembered. After tar1090 fails to answer
  in time or replies with a server error, it is not asked again for a minute.
- `-check` and the start now refuse a `tcp-listen` or `udp-listen` `Host` that
  is not empty, `localhost` or an IP address, and two listeners on one address
  and port.
- New, off unless set: `Annotate.ADSBProviders` looks an aircraft up in your
  tar1090 and in adsb.lol, airplanes.live and adsb.fi, in the order you list
  them. These are outside services: the tail code or ICAO address is sent to
  them. Read their terms in [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md).
- The ADS-B annotators add map links for the aircraft they find:
  `ACARSProcessor.ADSBExchangeLink`, `OSMLink` and `GoogleMapsLink`, and
  `Tar1090Link` once the new `PublicURL` setting is set. A receiver that sends
  every field, such as Discord without `SelectedFields`, now shows them.
- New, off unless set: `Annotate.Airline` adds the airline's name and the flight
  number as both `DL42` and `DAL42`, from a list built into the program.
- New, off unless set: `Annotate.ADSBdb` looks up the aircraft and the flight's
  route at adsbdb.com. Its route data may not be copied or published. Receivers
  marked `Public: true` are not sent the `ADSBdbAnnotator.Route` fields, and no
  setting changes that; a template naming one finds no value there. Keeping
  them from receivers not marked `Public`, and from databases and services that
  store messages, is up to you: see [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md).

### Outputs

- A Discord webhook is now called with `?wait=true`, so that it answers with
  the ID of the post.
- After a Discord or Mastodon post the log gives a takedown reference,
  `<step>/<receiver>/<post ID>`. `-takedown <reference>` loads the config,
  deletes that post and exits. The step is counted in the config as it is then,
  so take a post down before you reorder the steps.
- New setting `ACARSProcessorSettings.PublicKillSwitchFile`: while a file
  exists at that path, nothing is sent to any receiver marked `Public`.
  Skipped messages are logged and are not sent later. So that they are not, a
  send of such a message that failed at another receiver is not tried again at
  the next start either.
- New receiver `JSONLines` appends each message to the file at `Path`, one
  JSON object per line. It does not rotate the file.
- New receiver `Forward` sends each message as the decoder wrote it to
  `Address`, over TCP or UDP (`Protocol`). It adds `InstanceID` to
  `app.forwarded_by` (`vdl2.app.forwarded_by` for VDLM2) and does not forward a
  message that already lists it. acars_router removes that mark, so do not
  forward to a router this program also reads from. The whole line is sent,
  whatever `SelectedFields` says.
- With a `Forward` receiver configured, each saved message also keeps the line
  it came from, in a new `raw_line` column that the first start adds. A message
  saved without it, such as one still waiting from before the upgrade, is not
  forwarded and is counted as a failed send.
- New receiver setting `Delay`, such as `5m`, holds each message that long
  before it is sent. Held messages are in memory only: those still waiting at a
  stop are dropped and counted in the log, and at most 5000 wait per receiver.
  A delayed send that fails in a way worth trying again is queued again, three
  tries in all, each after the delay; it is not tried again at the next start. The kill switch is checked when the message is sent.
- New `MapURL` setting on `Discord` (with `Embed` on) and `Mastodon`: a static
  map address with `{lat}` and `{lon}`, shown with messages that have a position.
  There is no default, and the service you name receives aircraft positions.
- New top-level `Digest` block: a `daily` or `weekly` count of the saved
  messages, sent to its own `Send` receivers. It needs `Database.Enabled`, and
  `RetentionDays` unset, or 2 or more for a daily one and 8 or more for a
  weekly one. One due while the program was
  stopped is skipped, and `-dry-run` sends none. Its posts are taken down with `digest/<receiver>/<post ID>`.
- New receiver `Apprise` posts to an [Apprise API](https://github.com/caronc/apprise-api)
  server you run, with a saved `ConfigKey` or a list of `URLs`. `@` in the text
  is broken up, the text of a message is escaped when `Format` is `html` or
  `markdown`, and the body is cut at 8000 characters.
- New receiver `MQTT` publishes each message as JSON to `<TopicPrefix>/message`
  and keeps `online` or `offline` in the retained `<TopicPrefix>/status`, with a
  Last Will. The broker must speak MQTT 3.1.1, and a `Password` needs a
  `Username`. `HomeAssistant: true` also announces an event entity through MQTT
  discovery, at the first message and again when Home Assistant starts.
- New receiver `Telegram` posts through a bot (`BotToken`, `ChatID`). The text
  of messages is escaped and its `@` broken up, link previews are off, and a
  message over 4096 characters is sent cut and without markup. `-takedown` can
  delete a post for 48 hours.
- New receiver `Matrix` posts to a room (`Homeserver`, `AccessToken`, `RoomID`),
  mentions nobody, and cuts the text at 8000 characters. It does not encrypt. An
  event ID starts with `$`, so quote the reference you give `-takedown`, such as
  `-takedown '1/Matrix/$abc'`.
- New receiver `Bluesky` posts with an app password (`Identifier`,
  `AppPassword`). A post is cut at 300 characters and links in it are not
  clickable.

### Outbound addresses

- A Discord `URL` that is not a Discord webhook address
  (`https://discord.com/api/webhooks/...`) is now warned about at the start. It
  is still used.
- New, off unless set: `ACARSProcessorSettings.BlockPrivateAddresses: true`
  refuses HTTP calls to private, loopback and link-local addresses. List what
  you do use on your network, such as tar1090, in `AllowedPrivateAddresses`
  (host names, addresses or ranges). With an HTTP proxy, only the proxy's
  address is checked.

### Replay, stats and health

- A summary of the counts since the start (received, skipped, dropped, filtered,
  finished, sent, failed, and how many are in the queue) is logged every 10
  minutes.
- New: `-replay FILE` (`-` is standard input) runs saved JSON lines through the
  config, one at a time, and prints totals. Nothing is sent or looked up,
  annotators are skipped and the configured database is not opened.
  `MaxAgeSeconds` and `DuplicateWindowSeconds` go by the time each message was
  recorded, so they can stay on.
- An argument that is not a flag, and `-replay` without a file, now stop the
  program with the usage and code 2. Extra arguments used to be ignored.
- New: `-dry-run` receives, filters and annotates as usual, but logs what would
  be sent instead of sending it, without photo lookups. Its database is in
  memory, so a saved backlog is left alone. If the HTTP server's address is
  taken, a dry run warns and carries on without it.
- New: `LogFormat: json` writes one JSON object per log line, without colour.
- With `ColorOutput` unset, a non-empty `NO_COLOR` environment variable turns
  colour off.
- New: the `ACARS_PROCESSOR_CONFIG` environment variable names the config file
  when `-c` is not given.
- The first log line after loading the config now also names it, with the
  number of steps, the sources, the receiver types and the database.
- New, off unless set: `ACARSProcessorSettings.HTTPServer.Address`, such as
  `127.0.0.1:8080`, serves `/healthz` (503 while a source has been disconnected
  for over 2 minutes), `/metrics` for Prometheus, `/api/messages` (the last 200
  messages and what became of them) and `/events` (the same as they happen).
  There is no login. Anyone who can reach an address that is not loopback can
  read message text and positions. Such an address has no Host check, so a web
  page can reach it through DNS rebinding even if it is published only to
  localhost. A loopback address only answers requests
  that name it as `localhost`, `127.0.0.1` or `::1`.

### Templates and log lines

- A photo link from planespotters.net or adsbdb that is not a plain web address,
  or holds a quote, backslash or space, is left out.
- `ACARSProcessor.TailCode` has all the periods that pad a tail code removed
  for VDLM2 too, as for ACARS. VDLM2 kept the third and later ones.
- A receiver template that looks up a field no message can have, such as
  `{{ index . "ACARSProcessor.TailCod" }}` or `{{ .ACARSProcessor.TailCode }}`,
  is now reported at the start, as such names in `SelectedFields` are, also
  inside `{{ block }}` and `{{ template }}`. It is a warning: the config still
  loads.
- The log line for a message no filter stopped says "finished after all N
  steps, took ..." instead of naming a step after the last one, and a filtered
  one says "filtered in step N by ..., took ...". Update anything that matches
  these lines.
