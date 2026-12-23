# Configuration

The program reads one YAML file. [config_example.yaml](../examples/config_example.yaml) is
a place to start, [config_all_options.yaml](../examples/config_all_options.yaml) shows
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
| `-replay FILE` | Run saved JSON lines (`-` is standard input) through the config and print totals. Nothing is sent or looked up, so annotators are skipped. With `-dry-run`, the [LLM](llm.md) is asked and its answers printed |
| `-i` | Read messages from standard input only |
| `-takedown REF` | Delete a post from Discord, Mastodon, Telegram, Matrix or Bluesky, by the reference the log gave when it was made |
| `-log FILE` | Write the log to this file instead of standard error |
| `-healthcheck` | Ask the running program's `/healthz`; exits 1 if unhealthy |
| `-s` | Regenerate `schema.json` and the other generated files, from the source folder. With `-check`, only compare them |
| `-version` | Print the version |

On Linux and macOS a `SIGHUP` makes the program read the config file again and
restart on it, as the web interface's Reload does; it no longer ends the
program. Messages that are waiting out a send delay are dropped by that restart,
since nobody is there to be asked.

## Secrets

`${NAME}` anywhere in the file is replaced from the environment before the file
is read. Quote it (`"${NAME}"`), because YAML types an unquoted value: `1` would
arrive as a number.

A secret setting, such as a receiver's `APIKey`, `AccessToken`, `BotToken`,
`Password`, Discord `URL` or header `Value`, can also be `file:PATH`, which reads
the value from that file. A relative path starts at the config file's folder. A
network share or device path, such as `\\server\share`, is refused.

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
  labels `_d`, `Q0` and `SQ` are dropped.
  `DropBlankText: true` also drops ACARS messages with no text. For a feed that sends no block status,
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
runs inside the program (no Node needed). Our own decoders read formats it
leaves, among them on labels 10, 11, 14, 16 to 20, 1A, 1B, 1D, 1L, 1P, 23, 26,
27, 2A, 2D, 2H, 30, 32 to 37, 39, 3B, 3C, 3E to 3K, 3M, 3N, 3S, 3U to 3W, 41
to 45, 4G, 4P, 4R, 4Z, 4s, 5D, 5U, 5Z, 82, 84, 86, 89, 99, A1, H1, H2, Q2, Q3,
Q7, QA, QG and QT. On any label they read the headers that many airlines open a message with,
which give the flight, its airports and a time, and weather reports. They leave
out what they cannot be sure of, such as numbers whose meaning is not known. A
translation can hold only part of a message, and is not a check that the
message is right.
[Measuring the decode time](decode-benchmark.md) says how to time it on a
Raspberry Pi.

CPDLC and ADS-C come out in words, with `ACARSProcessor.Kind` set to `CPDLC` or
`ADS-C`. Where a message gives a position, it is in `DecodedLatitude`,
`DecodedLongitude`, `DecodedAltitudeFeet` (not always given) and
`DecodedPositionSource`. These are what the message says, not a measurement.

What else a message says is put in these fields, all in `ACARSProcessor.`:

| Field | What it holds |
| --- | --- |
| `ReportType` | What kind of message it is, such as `Position Report` |
| `DepartureAirport`, `DestinationAirport`, `AlternateAirport` | Airport codes, of three or four letters as the message gives them |
| `ETA`, `GateOutTime`, `WheelsOffTime`, `WheelsOnTime`, `GateInTime` | Times, as `HHMM` in UTC |
| `DepartureRunway`, `ArrivalRunway` | Runways, such as `27L` |
| `OutsideAirTemperatureC` | Degrees Celsius |
| `WindDirectionDegrees`, `WindSpeedKnots` | Where the wind blows from, and its speed |

A message has `ReportType`, `AlternateAirport`, the runways, the temperature and
the wind only when it says them, so in a template write
`{{ with index . "ACARSProcessor.ArrivalRunway" }}Runway {{ . }}{{ end }}`. The airports and times only fill what the receiving decoder left empty.

## Filters

A message must pass every option set in a `Filter.Builtin` step.

| About | Options |
| --- | --- |
| Words | `WordAlerts`, described below |
| Text | `HasText`, `MinTextLength`, `MaxTextLength`, `DictionaryPhraseLengthMinimum`, `FreetextTermPresent`, `RequireTerms`, `RequireAllTerms`, `RequireRegexMatches`, `RequireAllRegexMatches` |
| The message | `Kinds`, `Labels`, `ExcludeLabels`, `TailCode`, `TailCodes`, `ExcludeTailCodes`, `FlightNumber`, `FlightNumbers`, `ExcludeFlightNumbers`, `FlightPrefixes`, `ExcludeFlightPrefixes`, `StationID`, `StationIDs`, `ExcludeStationIDs`, `Frequency`, `ASSStatus`, `More`, `FromGroundStation`, `FromAircraft`, `AboveSignaldB`, `BelowSignaldB` |
| The aircraft (after an ADS-B annotator) | `AboveDistanceNm`, `BelowDistanceNm`, `AboveDistanceMi`, `BelowDistanceMi`, `Emergency`, `Squawks`, `EmergencyStatus`, `Military`, `Interesting` (the last two with `DatabaseFlags: true` on `Tar1090` or `ADSBProviders`) |
| Reception | `MaximumDecodeErrors`, `MaximumGarbledShare` |
| Repeats and age | `PreviousMessageSimilarity`, `DuplicateWindowSeconds`, `MaxAgeSeconds` |
| Watchlist (after the annotator) | `WatchlistHit`, `WatchlistCategories` |
| Any field | `Fields` |

`Fields` is a list of conditions that all have to hold. A field the message does
not have meets none. `eq` and `in` compare numbers where the field holds a number
(136.950 is 136.95) and text exactly otherwise (`0700` is not `700`). To ignore what ground stations send about link tests:
`Fields: [{Field: ACARSProcessor.From, Op: eq, Value: Aircraft}]`

`Filter.LLM` asks a language model instead. It runs after `Builtin` and
`Geofence` and before `Cooldown`: see [llm.md](llm.md).

`Invert: true` turns each option in the step around.

An option can be impossible to check, because of an error or because the message
lacks the data, such as a distance. **The message then passes.** Set
`FilterOnFailure: true` to filter it instead. `Invert` changes neither answer.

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

`Filter.Cooldown` lets only `Messages` (default 1) of one aircraft through in
`Seconds`. `By: flight` or `By: station` counts those instead. It runs after the
`Builtin`, `Geofence` and `LLM` filters of the step, so only what they keep is
counted, and an emergency (known after an ADS-B annotator)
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
- `Unless`, beside `Builtin`, takes the same options. A message `Builtin` would
  drop is kept when it passes all of them, such as `Unless: {Emergency: true}`.
  `Cooldown` still applies to it (it never holds back an emergency).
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
aircraft is filtered. A geofence also works after a redacting step: it goes by
the position and aircraft of the message as received, so what it lets through
can itself tell roughly where the aircraft is. An ADS-B annotator in a step
after the redacting one has no aircraft to look up, so a geofence that would
count on it is refused at start: put the annotator in the redacting step or
before it.

## Annotators

Each goes under `Annotate`. The ones that ask an outside service send it the tail
code, ICAO address or callsign. [THIRD_PARTY_DATA.md](THIRD_PARTY_DATA.md)
has their terms and credit.

| Annotator | What it adds |
| --- | --- |
| `Tar1090` | Position and distance from your own tar1090. `PublicURL` also adds a link readers can open |
| `ADSB` | Position and distance from ADS-B Exchange (needs an API key) |
| `ADSBProviders` | The same from your tar1090, adsb.lol, airplanes.live and adsb.fi, tried in the order you list them |
| `Airline` | The airline's name and the flight number as `DL42` and `DAL42`, from a built-in list |
| `Label` | With `Enabled: true`, `LabelDescription`: what the message's label is for. `Descriptions` adds or replaces texts. In `Labels`, `ExcludeLabels` and `SkipLabels`, `group:link`, `group:oooi`, `group:atc`, `group:position`, `group:weather` and `group:freetext` stand for sets of labels |
| `Watchlist` | Marks aircraft listed in a CSV in the format of [plane-alert-db](https://github.com/sdr-enthusiasts/plane-alert-db), from `Path`, or downloaded from `URL`, kept in `CacheFile` (with a mark of the URL in its name) and looked for again every `RefreshHours` (168). Matches the ICAO address, then the tail code, and adds `WatchlistAnnotator.Hit` and for a hit `Operator`, `Type`, `CMPG`, `Category`, `Tag1` to `Tag3`, `Link` and `Credit`. Nothing about your messages is sent. The list is under ODbL: credit it where you publish from it |
| `ADSBdb` | The aircraft and the flight's route from adsbdb.com, which does not allow its route data to be published or stored. Receivers marked `Public` are not sent it; keeping it from private receivers, databases and services that store messages is up to you |
| `Airframes` | Type and airline, the route of a message that has a flight number, and the ground instruction a CPDLC reply answers, from Airframes, with your API key |
| `AircraftDB` | Registration, type and database flags from the tar1090-db database, downloaded weekly |
| `FAA` | Make, model and year of US aircraft from the FAA registry, downloaded daily. The owner's name and state only with `IncludeOwner` |
| `Airports` | Names the airports the message text mentions, from a built-in table |
| `Weather` | METAR, and optionally TAF, at the destination |
| `GroundStation` | Names the ground station a VDL2 message was sent to, from a file of yours |
| `LLM` | A language model's summary, explanation, translation, extraction or score. See [llm.md](llm.md) |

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
or destination (nor its CPDLC instruction, below), and the weather is not taken from a route while any receiver is
`Public`. The `ADSBdb` route fields are not sent to one either.

To a CPDLC reply from an aircraft, `Airframes` adds `Instruction`: the ground's
message that the reply answers, matched by aircraft and message number in the 5
minutes before. It may hold a route clearance, so no `Public` receiver gets it.
It is often absent, as ground messages are heard less often than replies (about 1
reply in 6 found its instruction in one live hour), and one split over several
blocks is not matched. Replies that only say `WILCO` or `ROGER` are dropped by
default, so they get one only with
`ACARSProcessorSettings.ACARSHub.Intake.KeepCPDLCAcknowledgments` on.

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

[default_fields.md](default_fields.md) lists every field sources and
annotators produce. `SelectedFields`, on a source, an annotator or a `Filter`
step, limits which fields later steps get.

## Redaction

A step with `Redact: {Enabled: true}` removes what names the aircraft from the
messages this and later steps send. Only the label, direction, kind, time,
frequency, label description and the masked text are kept: the tail code, flight
number, ICAO address, links, decoder output and everything an annotator added
are gone, what an LLM annotator wrote included, and so are photos and maps. A
model asked in a later step sees only the masked text. With `Identifiers: hash` and a `Salt` of 16 characters or more (or
`file:PATH`), an aircraft keeps one made-up value instead, so its messages can be
told apart. Put private receivers in earlier steps. The database and `Forward`
receivers still have the message as received.

In the text, the message's own tail code, flight number and address are hidden,
and so are other registrations and flight numbers, positions, mail and web
addresses, telephone numbers and long numbers, seats, booking and staff numbers,
and names after words such as `CAPT` or `PAX` or written `SURNAME/FIRSTNAME`. A
text with medical words is hidden whole. The own flight number is found with the
IATA or ICAO airline code, however the code and number are split (`UA/42`,
`UA - 42`, over two lines), and as the bare number (`42`), with or without the
letters it ends in, so a flight with a short number such as 7 hides every 7 that
stands alone. `Patterns` adds your own regular
expressions, and `Text: remove` drops the text altogether.

**Masking is a best effort.** It does not find a name written on its own, and
the time and what is left of a message may still identify a flight. Read what a
`-dry-run` or your own copy of the output shows before posting anything.

A `Public` receiver is accepted without `AllowUnredactedPublic` when `Redact` is
on in its step or an earlier one and no step in between annotates. `Forward`
(it sends the decoder's own line) and the `Digest` (it lists tail codes) cannot
be redacted and still need `AllowUnredactedPublic`.

In a step after the one that redacts, the tail code, flight number and station
are gone, so filters that list them and a `Cooldown` are refused at start: put
them in that step or before it. Once redacted, a message is not used to look up
photos, and a hash is not sent to a lookup service, even after a later step
annotates. With `Identifiers: hash`, a `Cooldown` by tail or
flight still works. A public `Forward` with `AllowUnredactedPublic: true` sends
the decoder's line as received, redaction or not. `-dry-run` logs the redacted
text.

`HTTPServer.Tracks` keeps nothing while any step redacts, with `hash` too, and
says so at start: `/api/tracks` would name the aircraft and
where it was to anyone who logs in. That goes for every message, so that a copy a filter stops before
it is redacted is not kept either. Positions kept before redaction was turned on
stay until they are deleted with messages.

## Receivers

Each goes under `Send`: `Discord`, `Mastodon`, `Bluesky`, `Telegram`, `Matrix`,
`Apprise` (an Apprise API server you run), `MQTT` (with Home Assistant
discovery), `Webhook`, `NewRelic`, `JSONLines` (appends to a file) and `Forward`
(passes the decoder's own line on over TCP or UDP). For ntfy, Pushover, Loki,
InfluxDB and OpenSearch, see the [webhook recipes](webhook-recipes.md).

- `Delay`, such as `5m`, holds each message before it is sent. Held messages are
  lost if the program stops.
- `Public: true` marks a receiver anyone can read. The program then does not
  start without `AllowUnredactedPublic: true` or [redaction](#redaction),
  because messages are otherwise sent as received. It is never sent the
  `ADSBdbAnnotator.Route` fields, and no setting changes that. `Public` and `AllowUnredactedPublic`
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
- Aircraft owner and operator names that lookups return are sent to public
  receivers, unless `ACARSProcessorSettings.HideOwnerNamesFromPublic` is on.
  Their fields then say `[redacted]`, and so does the name where the message text
  spells it the same way. Other spellings are not found, and `Forward` passes on
  the decoder's own line.
- `HighlightEmergency` (`Discord`) colors the embed red for an emergency, and
  `EmergencyRoleID` pings that role. Both need an ADS-B annotator, and an
  emergency aircraft often sends no ACARS at all.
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

The web server listens on `127.0.0.1:15580` by default. Start the program with
`-listen` or `ACARS_PROCESSOR_LISTEN` to change the address, for example
`-listen 127.0.0.1:8080`. It serves `/healthz` (503 while a source has been
disconnected for over 2 minutes), `/metrics` for Prometheus, and the web
interface, whose messages at `/api/messages` and `/api/events` leave out a route
or CPDLC instruction looked up at Airframes, a route looked up at adsbdb, and the
weather at the destination of an adsbdb route. With `ADSBdb` on, keep
`WeatherAnnotator.Source` in any `SelectedFields`, or no weather is shown there.
Only `/healthz` answers without a login (and only the status, not the detail);
`/metrics` takes a login or the metrics token. `LogFormat: json` writes one JSON
object per log line.

Every route needs a login except `/healthz`, the pages and the login itself. The
first time you open the web interface it asks for the setup code that the
program logs at start and saves in `setup-code.txt` beside the config file, and
for a password. Being on the same machine is not a login. A request whose
`Host` is not an address, `localhost`, the machine's own name or a name you added
in Settings, Login and access gets a 421 answer.

`/metrics` needs a login session or the metrics token, which you make in
Settings, Login and access and send as `Authorization: Bearer <token>`. A scrape
without either gets 401, from the same machine too. A Prometheus job:

```yaml
scrape_configs:
  - job_name: acars-processor
    authorization: {credentials: "<the metrics token>"}
    static_configs: [{targets: ["127.0.0.1:15580"]}]
```

`/healthz` answers 200 or 503 to anyone, and gives the lines that say which
source is down and why a run failed only to a session.

A reverse proxy on the same machine must add an `X-Forwarded-For` header and be
listed as a trusted proxy in Settings, Login and access. Without that, the
program cannot tell its visitors apart, and every one of them counts as a
program on this machine and shares one limit on wrong passwords.

`HTTPServer.Tracks: true` also keeps every position, from a message or an ADS-B
annotator, in the database, unless a step [redacts](#redaction). `/api/tracks` lists the aircraft, and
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
