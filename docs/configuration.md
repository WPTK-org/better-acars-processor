# Configuration

The program reads one YAML file. [config_example.yaml](../config_example.yaml) is
a place to start, [config_all_options.yaml](../config_all_options.yaml) shows
every option with a comment, and [schema.json](../schema.json) lets your editor
check the file as you type.

A message comes in from a **source** and goes through the **steps** in order. A
step can filter it, annotate it (add fields) or send it to a receiver.

```yaml
ACARSProcessorSettings:
  ACARSHub:
    ACARS:
      Host: acars_router
    VDLM2:
      Host: acars_router
Steps:
  - Filter:
      Builtin:
        HasText: true
  - Send:
      Discord:
        URL: "${DISCORD_WEBHOOK}"
```

## The file and the command line

The config file is the one `-c` names, or else `$ACARS_PROCESSOR_CONFIG`, or else
`config.yaml` in the working folder, or else beside the program.

| Flag | What it does |
| --- | --- |
| `-c FILE` | Use this config file |
| `-check` | Report everything wrong with the config, then exit (78 if it cannot be used) |
| `-dry-run` | Receive and process as usual, but log what would be sent. The database is in memory |
| `-replay FILE` | Run saved JSON lines (`-` is standard input) through the config and print totals. Nothing is sent or looked up, so annotators are skipped |
| `-i` | Read messages from standard input only |
| `-takedown REF` | Delete a post from Discord, Mastodon, Telegram, Matrix or Bluesky, by the reference the log gave when it was made |
| `-log FILE` | Write the log to this file instead of standard error |
| `-healthcheck` | Ask the running program's `/healthz`; exits 1 if unhealthy |
| `-s` | Regenerate `schema.json` and the other generated files, from the source folder. With `-check`, only compare them |
| `-version` | Print the version |

## Secrets

`${NAME}` anywhere in the file is replaced from the environment before the file
is read. Quote it (`"${NAME}"`), because YAML types an unquoted value: `1` would
arrive as a number.

A secret setting, such as a receiver's `APIKey`, `AccessToken`, `BotToken`,
`Password`, Discord `URL` or header `Value`, can also be `file:PATH`, which reads
the value from that file. A relative path starts at the config file's folder.

## Sources

Messages are the JSON the decoders write, under
`ACARSProcessorSettings.ACARSHub`, in `ACARS` and `VDLM2`.

- Set `Host`, for example to your
  [acars_router](https://github.com/sdr-enthusiasts/acars_router). Without it the
  program does not connect. `Port` is 15550 for ACARS and 15555 for VDLM2.
- `Transport: tcp-listen` or `udp-listen` waits on `Port`, which must be set, for
  a decoder to send instead.
- `Additional` lists more ACARS-format connections, such as Inmarsat or Iridium,
  each with its own `Tag`.
- `Intake` says which messages are kept. By default partial and repeated blocks,
  frames without ACARS text, CPDLC replies that only say `WILCO` or `ROGER` and
  labels `_d`, `Q0` and `SQ` are dropped. For a feed that sends no block status,
  `WaitForLongestSeconds` keeps only the longest copy of a block.
- `Intake.KeepPartialBlocks: true` also keeps blocks that are only part of a
  longer message, with `ACARSProcessor.Partial` set. **Partial messages can
  affect filter results:** a filter sees only that part of the text, so it can
  miss a word, or pass a fragment that the whole message would not. The program
  warns at startup while it is on.

## Decoding

Each message is marked in `ACARSProcessor.Translation` as `plain language`,
`translated` or `untranslated`, and a translation is put in `TranslatedText`.
The [Airframes decoder](https://github.com/airframesio/acars-decoder-typescript)
runs inside the program (no Node needed), with our own decoders for some forms
of labels 18, 32, 39, 19 and 4R. A translation can hold only part of a message,
and is not a check that the message is right.
[Measuring the decode time](decode-benchmark.md) says how to time it on a
Raspberry Pi.

CPDLC and ADS-C come out in words, with `ACARSProcessor.Kind` set to `CPDLC` or
`ADS-C`. Where a message gives a position, it is in `DecodedLatitude`,
`DecodedLongitude`, `DecodedAltitudeFeet` (not always given) and
`DecodedPositionSource`. These are what the message says, not a measurement.

## Filters

A message must pass every option set in a `Filter.Builtin` step.

| About | Options |
| --- | --- |
| Text | `HasText`, `DictionaryPhraseLengthMinimum`, `FreetextTermPresent`, `RequireTerms`, `RequireAllTerms`, `RequireRegexMatches`, `RequireAllRegexMatches` |
| The message | `Kinds`, `Labels`, `TailCode`, `FlightNumber`, `StationID`, `Frequency`, `ASSStatus`, `More`, `FromTower`, `FromAircraft`, `AboveSignaldB`, `BelowSignaldB` |
| The aircraft (after an ADS-B annotator) | `AboveDistanceNm`, `BelowDistanceNm`, `AboveDistanceMi`, `BelowDistanceMi`, `Emergency` |
| Repeats and age | `PreviousMessageSimilarity`, `DuplicateWindowSeconds`, `MaxAgeSeconds` |

`Invert: true` turns each option in the step around.

An option can be impossible to check, because of an error or because the message
lacks the data, such as a distance. **The message then passes.** Set
`FilterOnFailure: true` to filter it instead. `Invert` changes neither answer.

`Filter.Geofence` passes messages by where their aircraft is, with named circles
and polygons. It reads the position in the message, unless a ground station sent
it, or else the one an ADS-B annotator in an earlier step added. `SelectedFields`
on a source or filter does not hide either from it; on the annotator, keep the
position fields. A polygon's edges go the short way round the world.

```yaml
Steps:
  - Filter:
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
kept in memory only, and a message received before the last one seen for its
aircraft is filtered.

## Annotators

Each goes under `Annotate`. The ones that ask an outside service send it the tail
code, ICAO address or callsign. [THIRD_PARTY_DATA.md](../THIRD_PARTY_DATA.md)
has their terms and credit.

| Annotator | What it adds |
| --- | --- |
| `Tar1090` | Position and distance from your own tar1090. `PublicURL` also adds a link readers can open |
| `ADSB` | Position and distance from ADS-B Exchange (needs an API key) |
| `ADSBProviders` | The same from your tar1090, adsb.lol, airplanes.live and adsb.fi, tried in the order you list them |
| `Airline` | The airline's name and the flight number as `DL42` and `DAL42`, from a built-in list |
| `ADSBdb` | The aircraft and the flight's route from adsbdb.com, which does not allow its route data to be published or stored. Receivers marked `Public` are not sent it; keeping it from private receivers, databases and services that store messages is up to you |
| `Airframes` | Type and airline, and the route of a message that has a flight number, from Airframes, with your API key |
| `AircraftDB` | Registration, type and database flags from the tar1090-db database, downloaded weekly |
| `FAA` | Make, model and year of US aircraft from the FAA registry, downloaded daily. The owner's name and state only with `IncludeOwner` |
| `Airports` | Names the airports the message text mentions, from a built-in table |
| `Weather` | METAR, and optionally TAF, at the destination |
| `GroundStation` | Names the ground station a VDL2 message was sent to, from a file of yours |

### Reference data and lookups

```yaml
Steps:
  - Annotate:
      AircraftDB: {Enabled: true}
      Airframes:
        Enabled: true
        APIKey: file:airframes.key
      Airports: {Enabled: true}
      Weather: {Enabled: true, TAF: true}
      GroundStation: {File: ground-stations.csv}
```

`ground-stations.csv` holds lines of `ADDRESS,NAME`, the address being the six
hex digits in `VDL2.AVLC.Destination.Address`:

```csv
# address,name
10A1B2,Newark
```

`Weather` reads what the annotators before it found. No looked-up route is sent
to a receiver marked `Public`: not the Airframes flight, flight airline, origin
or destination, and the weather is not taken from a route while any receiver is
`Public`. The `ADSBdb` route fields are not sent to one either.

`AircraftDB` and `FAA` keep what they download in
`ACARSProcessorSettings.ReferenceDataDirectory`, by default `reference-data`
beside the config file, so on the data volume in the container. It needs about
100 MB of disk. A download that fails changes nothing, and until the first one
works those annotators add nothing. A file that looks cut short is refused the
same way: one with fewer than 100,000 aircraft, or with under four fifths of
those in use. If the source really has shrunk that much, delete the saved copy
and restart.

The FAA's server refused the program's download with a 403 in December 2026. For
`FAA`, download
[ReleasableAircraft.zip](https://registry.faa.gov/database/ReleasableAircraft.zip)
in a browser and name it: `FAA: {Enabled: true, File: ReleasableAircraft.zip}`,
a relative path starting at the config file's folder. The file is read again
when it changes.

## Fields

[default_fields.md](../default_fields.md) lists every field sources and
annotators produce. `SelectedFields`, on a source, an annotator or a `Filter`
step, limits which fields later steps get.

## Receivers

Each goes under `Send`: `Discord`, `Mastodon`, `Bluesky`, `Telegram`, `Matrix`,
`Apprise` (an Apprise API server you run), `MQTT` (with Home Assistant
discovery), `Webhook`, `NewRelic`, `JSONLines` (appends to a file) and `Forward`
(passes the decoder's own line on over TCP or UDP). For ntfy, Pushover, Loki,
InfluxDB and OpenSearch, see the [webhook recipes](webhook-recipes.md).

- `Delay`, such as `5m`, holds each message before it is sent. Held messages are
  lost if the program stops.
- `Public: true` marks a receiver anyone can read. The program then does not
  start without `AllowUnredactedPublic: true`, because messages are sent as
  received. The one exception: it is not sent the `ADSBdbAnnotator.Route`
  fields, and no setting changes that. `Public` and `AllowUnredactedPublic`
  anywhere else stop the program, as does one with no value, except in a
  top-level `x-` anchor merged into receivers. A key set twice in one mapping,
  including a second `<<`, stops it too. A mapping's own keys win over merged
  ones, and in `<<: [*a, *b]` those of `*a` win over `*b`:

  ```yaml
  x-public: &public {Public: true, AllowUnredactedPublic: true}
  Steps:
    - Send:
        Webhook:
          <<: *public
          URL: https://example.com/hook
  ```
- While the file named by `ACARSProcessorSettings.PublicKillSwitchFile` exists,
  nothing is sent to public receivers.
- `MapURL` (`Discord` with `Embed`, and `Mastodon`) adds a static map from a
  service you name, which is told the aircraft's position.

A top-level `Digest` block sends a `daily` or `weekly` count of the saved
messages to its own `Send` receivers. It needs `Database.Enabled`.

## Templates

Discord, Mastodon, Bluesky, Telegram, Matrix, Apprise and Webhook take
[Go templates](https://pkg.go.dev/text/template). Field names have periods in
them, so read them with `index`:

```yaml
Steps:
  - Send:
      Mastodon:
        Server: https://mastodon.example
        AccessToken: "${MASTODON_TOKEN}"
        PostGoTemplate: |
          {{ index . "ACARSProcessor.TailCode" }}: {{ index . "ACARSProcessor.MessageText" }}
```

`{{ .ACARSProcessor.TailCode }}` does not work. A field the message lacks prints
`<no value>`; use `| default "..."`. A field name no message can have is warned
about at the start.

The extra functions are `json`, `trunc`, `default`, `code`, `ts`, `formatTime`
and `footer`. `ACARSProcessorSettings.Timezone` sets the zone for `formatTime`.
In a JSON payload, write each value with `json`:

```yaml
Steps:
  - Send:
      Webhook:
        URL: https://example.com/hook
        Method: POST
        PayloadGoTemplate: |
          {"tail": {{ json (index . "ACARSProcessor.TailCode") }}}
```

## Health, metrics and logs

`ACARSProcessorSettings.HTTPServer.Address`, such as `127.0.0.1:8080`, serves
`/healthz` (503 while a source has been disconnected for over 2 minutes),
`/metrics` for Prometheus, and recent messages at `/api/messages` and `/events`,
without a route looked up at Airframes or adsbdb, or the weather at the
destination of an adsbdb route. With `ADSBdb` on, keep
`WeatherAnnotator.Source` in any `SelectedFields`, or no weather is shown there.
There is no login, so keep it on loopback. `LogFormat: json` writes one JSON
object per log line.

`HTTPServer.Tracks: true` also keeps every position, from a message or an ADS-B
annotator, in the database. `/api/tracks` lists the aircraft, and
`/api/tracks/N00001` (tail code or ICAO address) gives one as GeoJSON, which most
map programs open. A gap of over an hour starts a new line, a line is cut at
the antimeridian, and a position the aircraft could not have reached at 700
knots is left out. The list covers the newest 50000 positions and a track the
newest 10000. An annotator's position is not kept for a message over 5 minutes
old, and what a ground station's message says is not kept. Positions are deleted
when messages are. Without a database they are kept for a day, or until the
program stops. Many are reported by the aircraft itself and are not checked
beyond that.

## If the queue fills up

The defaults suit one station. If the log says the queue is full, or the counts
logged every 10 minutes show a growing number `in the queue`:

- Put the cheap filters (`HasText`, `Labels`, `DuplicateWindowSeconds`) before
  any annotator, so fewer messages cause a lookup.
- Raise `ACARSHub.MaxConcurrentRequests` (1 when unset) to work on several
  messages at once. They can then finish out of order.
- `MessageQueueSize` (1000 when unset) is how many wait in memory. Past that,
  messages are dropped, unless the database is on: then they are saved and done
  later.

Receivers with rate limits, such as Discord, set their own pace.
