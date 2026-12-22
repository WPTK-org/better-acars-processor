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
blocks, frames without ACARS text and labels `_d`, `Q0` and `SQ` are dropped.
`DropBlankText: true` also drops ACARS messages with no text.

## Fields

[default_fields.md](default_fields.md) lists every field that sources and
annotators produce. `SelectedFields`, on a source, an annotator or a `Filter`
step, limits which fields later steps get. A `Filter` step may hold only
`SelectedFields`.

## Filters

`Filter.Builtin` can filter on:

- words: `WordAlerts`, described below
- text: `HasText`, `MinTextLength`, `MaxTextLength`, `DictionaryPhraseLengthMinimum`, `FreetextTermPresent`,
  `RequireAllTerms`, `RequireTerms`, `RequireAllRegexMatches`,
  `RequireRegexMatches`
- the message: `Labels`, `ExcludeLabels`, `TailCode`, `TailCodes`,
  `ExcludeTailCodes`, `FlightNumber`, `FlightNumbers`, `ExcludeFlightNumbers`,
  `FlightPrefixes`, `ExcludeFlightPrefixes`, `StationID`, `StationIDs`,
  `ExcludeStationIDs`, `Frequency`, `ASSStatus`, `More`, `FromTower`,
  `FromAircraft`, `AboveSignaldB`, `BelowSignaldB`
- the aircraft, after an ADS-B annotator: `AboveDistanceNm`, `BelowDistanceNm`,
  `AboveDistanceMi`, `BelowDistanceMi`, `Emergency`, `Squawks`,
  `EmergencyStatus`, `Military`, `Interesting` (the last two with
  `DatabaseFlags: true` on `Tar1090` or `ADSBProviders`)
- reception: `MaximumDecodeErrors`, `MaximumGarbledShare`
- repeats and age: `PreviousMessageSimilarity`, `DuplicateWindowSeconds`,
  `MaxAgeSeconds`
- any field: `Fields`, a list of conditions that all have to hold. A field the
  message does not have meets none. To ignore what ground stations send about
  link tests: `Fields: [{Field: ACARSProcessor.From, Op: eq, Value: Aircraft}]`

### Word alerts

`WordAlerts` keeps a message when any one entry finds something in its text:

```yaml
WordAlerts:
  - Words: [smoke, A/C, "737-800"]
    ExcludePhrases: [no smoking, smoke detector]
    SkipLabels: [H1]
  - Words: [thanks, lol]
    SkipLabels: [H1]
  - Packs: [medical, diversion]
```

`Words` and `Packs` find whole words as ACARS Hub does (no letter, digit or
underscore on either side), whatever the case, but the word is taken as written:
`A.C` finds only `A.C`. For regular expressions use `Regexes`.
`ExcludePhrases` are taken out of the text first, so the word still counts when
it also appears elsewhere. `SkipLabels` matters in practice: on one receiver
`LOL` outside label `H1` was pilots joking, while inside `H1` it was encoded
data. The packs (`emergency`, `medical`, `diversion`, `maintenance`) are short
starter lists; try them with `-replay` before relying on them.

A message has to pass every option in the step. `Invert: true` turns each option
of the step around: with `DictionaryPhraseLengthMinimum: 4`, only messages
without 4 dictionary words in a row go on.

An option may be impossible to check, because of an error or because the message
lacks the data, such as a distance. **By default the message then passes.** Set
`FilterOnFailure: true` to filter it instead. `Invert` does not change either
answer.

`Filter.Cooldown` lets only `Messages` (default 1) of one aircraft through in
`Seconds`. `By: flight` or `By: station` counts those instead. It runs after the
`Builtin` filter of the step, and an emergency (known after an ADS-B annotator)
always goes on. For exact repeats use `DuplicateWindowSeconds`.

`Expression` takes what one list of options cannot say, such as "either of these":

```yaml
Expression: Label == "H1" and (DistanceNm < 50 or Text contains "DIVERT")
```

The language is [expr](https://expr-lang.org/docs/language-definition). A number
the message does not have compares false both ways, so `not (DistanceNm < 50)`
is true for an unknown distance. An expression that does not compile stops the
program at the start; one that fails on a message follows `FilterOnFailure`.

A step can also say more about its filters:

- `InvertResult: true`, under `Builtin`, filters only what the step would
  otherwise keep. `Invert` turns each option around on its own instead.
- `Unless`, beside `Builtin`, takes the same options. A message the step would
  drop is kept when it passes all of them, such as `Unless: {Emergency: true}`.
- `SkipRemainingFilters: true` lets a message this step keeps past the filters of
  later steps. A message kept only because something could not be checked does
  not count.

`WatchlistCategories` (matched against `Category`, `CMPG` and the tags) and
`WatchlistHit` read what the `Watchlist` annotator of an earlier step added.
`WatchlistHit: true` keeps listed aircraft, `false` the others:

```yaml
Steps:
  - Annotate:
      Watchlist:
        URL: https://raw.githubusercontent.com/sdr-enthusiasts/plane-alert-db/main/plane-alert-db.csv
  - Filter:
      Builtin:
        WatchlistCategories: [Mil, Flying Doctors]
        FilterOnFailure: true # also filter while there is no list
    Send:
      Discord:
        URL: https://discord.com/api/webhooks/...
```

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
- `Label`: with `Enabled: true`, adds `LabelDescription`, what the message's
  label is for. `Descriptions` adds or replaces texts. In `Labels`,
  `ExcludeLabels` and `SkipLabels`, `group:link`, `group:oooi`, `group:atc` and
  `group:freetext` stand for sets of labels.
- `Watchlist`: marks aircraft listed in a CSV in the format of
  [plane-alert-db](https://github.com/sdr-enthusiasts/plane-alert-db), from
  `Path`, or downloaded from `URL`, kept in `CacheFile` and looked for again
  every `RefreshHours` (168). It matches the ICAO address, then the tail code,
  and adds `WatchlistAnnotator.Hit` and for a hit `Operator`, `Type`, `CMPG`,
  `Category`, `Tag1` to `Tag3`, `Link` and `Credit`. Nothing about your messages
  is sent. The list is under ODbL: credit it where you publish from it.
- `ADSBdb`: the aircraft and the flight's route from adsbdb.com. Its route data
  may not be published or stored.

## Redaction

A step with `Redact: {Enabled: true}` removes what names the aircraft from the
messages this and later steps send. Only the label, direction, kind, time,
frequency, label description and the masked text are kept: the tail code, flight
number, ICAO address, links, decoder output and everything an annotator added
are gone, and so are photos and maps. With `Identifiers: hash` and a `Salt` of 16 characters or more (or
`file:PATH`), an aircraft keeps one made-up value instead, so its messages can be
told apart. Put private receivers in earlier steps. The database and `Forward`
receivers still have the message as received.

In the text, the message's own tail code, flight number and address are hidden,
and so are other registrations and flight numbers, positions, mail and web
addresses, telephone numbers and long numbers, seats, booking and staff numbers,
and names after words such as `CAPT` or `PAX` or written `SURNAME/FIRSTNAME`. A
text with medical words is hidden whole. `Patterns` adds your own regular
expressions, and `Text: remove` drops the text altogether.

**Masking is a best effort.** It does not find a name written on its own, and
the time and what is left of a message may still identify a flight. Read what a
`-dry-run` or your own copy of the output shows before posting anything.

A `Public` receiver is accepted without `AllowUnredactedPublic` when `Redact` is
on in its step or an earlier one and no step in between annotates. `Forward`
(it sends the decoder's own line) and the `Digest` (it lists tail codes) cannot
be redacted and still need `AllowUnredactedPublic`.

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
  start without `AllowUnredactedPublic: true` or [redaction](#redaction),
  because messages are otherwise sent as received. While the file named by
  `ACARSProcessorSettings.PublicKillSwitchFile` exists, nothing is sent to
  public receivers.
- `HighlightEmergency` (`Discord`) colors the embed red for an emergency, and
  `EmergencyRoleID` pings that role. Both need an ADS-B annotator, and an
  emergency aircraft often sends no ACARS at all.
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
