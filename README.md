# better-acars-processor

A daemon that runs the steps you configure on ACARS and VDLM2 messages. Sources
receive messages, annotators add fields to them (for example an aircraft's
position), filters stop messages from reaching later steps, and receivers send
them on (configured as `Send`).

A step can hold any of the three. Start with the
[example config](config_example.yaml) or the
[Docker Compose example](#docker-compose). Moving from
`tyzbit/acars-processor`? Read [UPGRADING.md](UPGRADING.md) first.

# Why the name change

All of the features of the original acars-processor, without the bugs and
pretentiousness about AI. Enjoy better-acars-processor without a scolding!

This is a fork of [tyzbit/acars-processor](https://github.com/tyzbit/acars-processor).

# Notice of modification

As of 2026-12-21 this repository is a modified version of
[tyzbit/acars-processor](https://github.com/tyzbit/acars-processor), which is
licensed under the GNU General Public License version 3. This fork is licensed
under the same license, see [LICENSE](LICENSE). The changes are recorded in the
git history and in [CHANGELOG.md](CHANGELOG.md).

# Differences from upstream

This fork starts from upstream's v2.0.3 and numbers its releases from v3.0.0.

- Renamed, with the image at `ghcr.io/wptk-org/better-acars-processor`.
- Fixes for crashes, lost messages, filters that did not do what they said and
  a database that grew without limit.
- New sources, annotators, receivers and filter options, replay and dry runs,
  health and metrics, and a Windows service.
- No CGO, multi-platform images, and releases with checksums and attestations.
- Like upstream since v2.0.0, v3.0.0 has no AI or LLM features. Upstream's
  contribution rules are not carried over. The new features are this fork's, not
  upstream's.

[UPGRADING.md](UPGRADING.md) says what changes for an existing setup, and
[CHANGELOG.md](CHANGELOG.md) what changed.

# Privacy and legal notice

ACARS and VDL Mode 2 messages are radio transmissions that can contain personal
information, such as names, medical or passenger details. Receiving them and
re-posting them to Discord, Mastodon, a webhook or anywhere else are different
acts, and either may be restricted where you live. Examples include
[47 U.S.C. 605](https://www.law.cornell.edu/uscode/text/47/605),
[18 U.S.C. 2511(2)(g)](https://www.law.cornell.edu/uscode/text/18/2511),
[section 48 of the UK Wireless Telegraphy Act 2006](https://www.legislation.gov.uk/ukpga/2006/36/section/48),
[section 5 of the German TDDDG](https://externer-datenschutzbeauftragter-dresden.de/gesetze/en/tdddg/p-5)
and the GDPR. You are responsible for what you receive and publish. Check the
terms of the feeder networks you send data to; for example see the
[Airframes documentation](https://docs.airframes.io/docs/technology/acars/security).
Their terms do not shift responsibility for re-posting to you. Some fields
(`ACARSDramaTailNumberLink`, `TrackingLink`, `PhotosLink`) link to third-party
sites by tail number. This is not legal advice.

# Running it

Download a binary from the
[releases page](https://github.com/WPTK-org/better-acars-processor/releases)
(Linux, Windows and macOS) or use the image
`ghcr.io/wptk-org/better-acars-processor`, tagged with the version (`3.0.0`) or
`latest`. [RELEASING.md](RELEASING.md#checking-a-download) shows how to check
that a download or image is the one the release built. On Windows the program
runs as a service by itself: see [docs/windows.md](docs/windows.md).

The image runs as user `10001` and reads `/data/config.yaml`. Mount a folder at
`/data` that this user can write, or a named volume with the config file
mounted into it. A database with a relative path is kept there too.

The config file is the one `-c` names, or else `$ACARS_PROCESSOR_CONFIG`, or
else `config.yaml` in the working folder, or else beside the program.

| Flag | What it does |
| --- | --- |
| `-c FILE` | Use this config file |
| `-check` | Report everything wrong with the config, then exit (78 if it cannot be used) |
| `-replay FILE` | Run saved JSON lines (`-` is standard input) through the config and print totals. Nothing is sent or looked up, and annotators are skipped |
| `-dry-run` | Receive and process as usual, but log what would be sent. The database is in memory |
| `-takedown REF` | Delete a post from Discord, Mastodon, Telegram, Matrix or Bluesky, by the reference the log gave when it was made |
| `-i` | Read messages from standard input only |
| `-log FILE` | Write the log to this file instead of standard error |
| `-healthcheck` | Ask the running program's `/healthz`; exits 1 if unhealthy. Used by the image |
| `-s` | Regenerate `schema.json` and the other generated files, from the source folder. With `-check`, only compare them |
| `-version` | Print the version |

# Docker Compose

[examples/docker-compose.yml](examples/docker-compose.yml) runs acars_router,
tar1090 and better-acars-processor together. In `examples/`, copy
`.env.example` to `.env`, fill it in and run `docker compose up -d`. Its config
is [examples/config.yaml](examples/config.yaml), and the database is kept in a
volume.

# Sizing

The defaults suit one station. If the log shows that the queue is full, or the
counts logged every 10 minutes show a growing number `in the queue`:

- Put the cheap filters (`HasText`, `Labels`, `DuplicateWindowSeconds`) before
  any annotator step, so that fewer messages cause a lookup.
- Raise `ACARSHub.MaxConcurrentRequests` (1 when unset) to process several
  messages at once. They can then finish out of order.
- `MessageQueueSize` (1000 when unset) is how many wait in memory. When it is
  full, messages are dropped, unless the database is enabled: then they are
  saved and processed later.

Receivers with rate limits, such as Discord, set their own pace whatever these
are.

# Configuration

[config_example.yaml](config_example.yaml) is a place to start.
[config_all_options.yaml](config_all_options.yaml) shows every option with a
comment, and [schema.json](schema.json) lets your editor check the file as you
type.

`${NAME}` in the config is replaced from the environment before the file is
read. Secret settings, such as a receiver's `URL`, `APIKey`, `AccessToken`,
`BotToken`, `Password` or header `Value`, can also be `file:PATH`, which reads
the value from a file.

> [!NOTE]
>
> Quote your string values. An unquoted value is typed by YAML, so with
> `VALUE=1` the line `SomeValue: ${VALUE}` gives the number 1, not a string.

## Sources

Messages come from the decoders' JSON, under
`ACARSProcessorSettings.ACARSHub.ACARS` and `VDLM2`. Set `Host`, for example to
your [acars_router](https://github.com/sdr-enthusiasts/acars_router): without it
the program does not connect. `Port` then defaults to 15550 for ACARS and 15555
for VDLM2. `Transport: tcp-listen` or `udp-listen` waits on `Port`, which must be
set, for a decoder to send instead. `ACARSHub.Additional` lists more ACARS-format
connections, such as Inmarsat or Iridium, each with a `Tag`.
`ACARSHub.Intake` says which messages are kept: by default partial and repeated
blocks, frames without ACARS text, CPDLC replies that only say `WILCO` or
`ROGER` and labels `_d`, `Q0` and `SQ` are dropped. For a feed that sends no
block status, `Intake.WaitForLongestSeconds` keeps only the longest copy of a
block.

## Decoding

Each message is marked in `ACARSProcessor.Translation` as `plain language`,
`translated` or `untranslated`, and a translation is put in `TranslatedText`.
The [Airframes decoder](https://github.com/airframesio/acars-decoder-typescript)
runs inside the program (no Node needed), with our own decoders for some forms
of labels 18, 32, 39, 19 and 4R. A translation can hold only part of a message,
and is not a check that the message is right.
[Measuring the decode time](docs/decode-benchmark.md) says how to time it on a
Raspberry Pi.

CPDLC and ADS-C come out in words, with `ACARSProcessor.Kind` set to `CPDLC` or
`ADS-C`. Where a message gives a position, it is in `DecodedLatitude`,
`DecodedLongitude`, `DecodedAltitudeFeet` (not always given) and
`DecodedPositionSource`. These are what the message says, not a measurement.

## Fields

[default_fields.md](default_fields.md) lists every field that sources and
annotators produce. `SelectedFields`, on a source, an annotator or a `Filter`
step, limits which fields later steps get. A `Filter` step may hold only
`SelectedFields`.

## Filters

`Filter.Builtin` can filter on:

- text: `HasText`, `DictionaryPhraseLengthMinimum`, `FreetextTermPresent`,
  `RequireAllTerms`, `RequireTerms`, `RequireAllRegexMatches`,
  `RequireRegexMatches`
- the message: `Kinds`, `Labels`, `TailCode`, `FlightNumber`, `StationID`, `Frequency`,
  `ASSStatus`, `More`, `FromTower`, `FromAircraft`, `AboveSignaldB`,
  `BelowSignaldB`
- the aircraft, after an ADS-B annotator: `AboveDistanceNm`, `BelowDistanceNm`,
  `AboveDistanceMi`, `BelowDistanceMi`, `Emergency`
- repeats and age: `PreviousMessageSimilarity`, `DuplicateWindowSeconds`,
  `MaxAgeSeconds`

A message has to pass every option in the step. `Invert: true` turns each option
of the step around: with `DictionaryPhraseLengthMinimum: 4`, only messages
without 4 dictionary words in a row go on.

An option may be impossible to check, because of an error or because the message
lacks the data, such as a distance. **By default the message then passes.** Set
`FilterOnFailure: true` to filter it instead. `Invert` does not change either
answer.

`Filter.Geofence` passes messages by where their aircraft is, with named
circles and polygons. It reads the position in the message, or else the one an
ADS-B annotator in an earlier step added.

```yaml
Filter:
  Geofence:
    Mode: enter # inside (default), outside, enter or exit
    Zones:
      - Name: home
        Center: "35.55,139.78"
        RadiusNm: 25
      - Name: bay
        Polygon: ["35.7,139.7", "35.7,140.1", "35.4,140.1", "35.4,139.7"]
```

Most messages have no position. Under `inside` and `outside` they pass unless
`FilterOnFailure: true` is set on the geofence, so set it to get only what is
known to be there. `enter` and `exit` pass only a crossing: the aircraft has to
have been seen on the other side within the last hour, in a message that reached
this filter, so the first position of an aircraft is never one. What it saw is
kept in memory only.

## Annotators

Each is under `Annotate`. Those that ask an outside service send it the tail
code, ICAO address or callsign: see
[THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md) for their terms and credit.

- `Tar1090`: position and distance from your own tar1090. Set `PublicURL` to
  also get a link to it that readers can open.
- `ADSB`: position and distance from ADS-B Exchange (needs an API key).
- `ADSBProviders`: tries your tar1090, adsb.lol, airplanes.live and adsb.fi, in
  the order you list them.
- `Airline`: the airline's name and the flight number as `DL42` and `DAL42`,
  from a built-in list.
- `ADSBdb`: the aircraft and the flight's route from adsbdb.com. Its route data
  may not be published or stored.

## Receivers

Each is under `Send`: `Discord`, `Mastodon`, `Bluesky`, `Telegram`, `Matrix`,
`Apprise` (an Apprise API server you run), `MQTT` (with Home Assistant
discovery), `Webhook`, `NewRelic`, `JSONLines` (appends to a file) and
`Forward` (passes the decoder's own line on over TCP or UDP).

For ntfy, Pushover, Loki, InfluxDB and OpenSearch, see the
[webhook recipes](docs/webhook-recipes.md).

Settings that several of them have:

- `Delay`, such as `5m`, holds each message before it is sent. Held messages are
  lost if the program stops.
- `Public: true` marks a receiver anyone can read. The program then does not
  start without `AllowUnredactedPublic: true`, because messages are sent as
  received. While the file named by
  `ACARSProcessorSettings.PublicKillSwitchFile` exists, nothing is sent to
  public receivers.
- `MapURL` (`Discord` with `Embed`, and `Mastodon`) adds a static map from a
  service you name, which is told the aircraft's position.

A top-level `Digest` block sends a `daily` or `weekly` count of the saved
messages to its own `Send` receivers. It needs `Database.Enabled`.

### Templating for receivers

The Discord, Mastodon, Bluesky, Telegram, Matrix, Apprise and Webhook receivers
take [Go templates](https://pkg.go.dev/text/template). Fields have periods in
their names, so read them with `index`:

```yaml
PostGoTemplate: |
  Tail: {{ index . "ACARSProcessor.TailCode" }}
  {{ index . "ACARSProcessor.MessageText" }}
```

`{{ .ACARSProcessor.TailCode }}` does not work. A field the message does not
have prints `<no value>`, or use `| default "..."`. A field name that no message
can have is warned about at the start. The extra functions are `json`, `trunc`,
`default`, `code`, `ts`, `formatTime` and `footer`; `ACARSProcessorSettings.Timezone`
sets the time zone for `formatTime`. In a JSON payload, write values with
`json`: `"tail": {{ json (index . "ACARSProcessor.TailCode") }}`.

## Health, metrics and logs

`ACARSProcessorSettings.HTTPServer.Address`, such as `127.0.0.1:8080`, serves
`/healthz` (503 while a source has been disconnected for over 2 minutes),
`/metrics` for Prometheus, and the recent messages at `/api/messages` and
`/events`. There is no login, so keep it on loopback. `LogFormat: json` writes
one JSON object per log line.

`HTTPServer.Tracks: true` also keeps every position, from a message or an ADS-B
annotator, in the database. `/api/tracks` lists the aircraft, and
`/api/tracks/N00001` (tail code or ICAO address) gives one as GeoJSON, which
most map programs open. A gap of over an hour starts a new line, and a position
the aircraft could not have reached at 700 knots is left out. Positions are
deleted when messages are. Without a database they are kept for a day, or until
the program stops. Many are reported by the aircraft itself and are not checked
beyond that.

# Colors

Colors for log messages should follow the general guide below to help with
accessibility.

| Function   | Type of event                         | Color         | Example message                                      |
| ---------- | ------------------------------------- | ------------- | ---------------------------------------------------- |
| Success    | A likely desired state is achieved.   | Green         | Connected successfully                               |
| Content    | Meaningful info to the user.          | Magenta       | 10 filters enabled                                   |
| Note       | Important info.                       | Cyan          | No info back from annotators                         |
| Attention  | Information about a possible problem. | Yellow        | No receivers configured                              |
| Aside      | Less important, perhaps verbose info. | Grey          | "++86501,N8867Q,B7378MAX,250608,WN0393...."          |
| Emphasised | Output or results.                    | Bold & Italic | "Filtering due to excessive use of exclamations!!!!" |
| Custom     | Special and specific. Discouraged.    | Any           | N/A                                                  |

# Acknowledgements and Thanks

This project enables the use of the following web services. Please consider
supporting these service providers!

- FlightAware (photos and flight tracking)
- Planespotters.net (photos)
- ACARSDrama
- ADS-B Exchange, adsb.lol, airplanes.live, adsb.fi and adsbdb
- Discord
- New Relic

See [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md) for data built into the program
and the terms of the services it can ask.
