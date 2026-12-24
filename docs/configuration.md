# Configuration

The easiest way to configure the program is its [web interface](#the-interface):
open it in a browser, build the pipeline there and apply it. The settings live
in one YAML file, which you can also write by hand, and the interface edits it
without disturbing what you wrote. [config_example.yaml](../examples/config_example.yaml) is
a place to start, [config_all_options.yaml](../examples/config_all_options.yaml) shows
every option with a comment, and [schema.json](../schema.json) lets your editor
check the file as you type. [What 3.x keeps](#what-3x-keeps) says what your config,
scripts and dashboards can count on.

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

## The interface

The program serves a web interface on `127.0.0.1:15580`. The first time you open
it, it asks for the setup code and a password: see [Login and
access](#login-and-access). With no config file the program starts on an empty
config, so a new install can be set up entirely there. Times in the interface
are written in the time zone you set, with UTC in brackets, such as `14:05
EST (19:05 UTC)`.

There are four pages:

- **Pipeline** shows the sources and the steps in order, with what each step did
  to the messages since the program started. Open a step to edit it; add, move
  and delete steps. A step can also be edited as YAML. A condition that needs
  something from a step above it, such as a position for a distance check, says
  so until a step above adds it.
- **Messages** lists recent messages with a search and an outcome filter. Open
  one to see its text, its fields and a trace of what every step did to it:
  which option filtered it, which annotator added what, and for each send every
  try with its reply status. The program keeps the last 200 messages, and the
  last 100 that failed, were held or were waiting, in memory. Nothing in this
  list is saved to disk, and it is empty after a restart.
- **Replay** runs the draft and the running config on lines the program has
  recorded, and shows which messages the draft would pass or filter that the
  running config does not. See [Recording and replay](#recording-and-replay).
- **Settings** has the theme of this browser, the program's settings that are
  not steps (the time zone is one; it is saved in the draft like a step), the
  settings that can only be changed at start, and [Login and
  access](#login-and-access). Each group has an address: `/settings#set-sources`
  opens the page at Sources, also after the log-in. The others are `set-intake`,
  `set-time`, `set-digest`, `set-database`, `set-recording`, `set-safety`,
  `set-log`, `set-llm` and `set-general`.

![The Pipeline page: the sources with their state and counts, then the steps in order with what each did, and the form of the open step beside them.](img/gui/pipeline.png)

![The Messages page: a list of recent messages beside the open one, with its text, where it came from and the trace of what each step did to it.](img/gui/messages.png)

![The Replay page: the totals by step for the draft and the running config, and the messages that would newly be sent or no longer be sent.](img/gui/replay.png)

![The Settings page: the list of groups, the theme of this device, and the Sources group with the live state beside each source.](img/gui/settings.png)

### Sources and their state

The Pipeline page and Settings show each source with its state. **Listening** and
**Connected** come with the number of messages received. **Connecting** is shown
while the first attempt to connect is under way. **Not connected** is shown
after an attempt has ended and no connection is up, and the top bar says so in
red. **Off** is a source that is not set: it needs an address to connect to, or a
port to listen on. An empty **Address** turns off a source that connects to a
sender; for one that listens it means every local address. The
top bar says it in one line, such as "ACARS, VDL2 connecting", and follows a
source that connects or drops at once. For
[health](#health-metrics-and-logs), a source that is connecting counts as
disconnected.

On a first start no source is set. The Pipeline page says "No source is set, so
no messages arrive." with a link, **Set a source**, to Settings. Once the draft
sets one it says that **Apply draft** starts it. The boxes of a source that is
not set are empty: `acars_router` and `15550` in the schema are examples, not
values the program applies.

![The Pipeline page on a first start: no source is set, with the link to Settings, and no steps yet.](img/gui/first-start.png)

### Drafts, Apply and Restore

Your edits are not live. Each one goes into a **draft**, kept beside the config
file and named after it: `config.draft.yaml` for `config.yaml`, or
`prod.draft.yaml` for `-c prod.yaml`. The previous config (see Apply) is named
the same way, `config.previous.yaml` or `prod.previous.yaml`; these docs use
the first names. The draft bar counts the edits. An edit that cannot be made,
such as a setting that does not exist, is refused and changes nothing. After each
edit the draft gets the same check as `-check`. A draft that fails it is kept, so
that you can go on with it: the page says what is wrong, and Apply refuses it
until that is mended. **Review changes** lists what
differs from the running config. A secret that changed shows only that it did.
The draft survives a restart. **Discard draft** deletes it.

![The Pipeline page with a draft: the draft bar counts the edits and offers Review changes and Apply draft.](img/gui/pipeline-draft.png)

![Review changes: each setting that differs between the draft and the running config.](img/gui/review.png)

An edit changes only the lines it must. Comments, blank lines, the indent, `${NAME}`
and `file:` values stay as you wrote them. A step opened as YAML is shown with
its aliases written out and its secrets hidden as `!kept`; saving it writes that
step in that form and leaves anchors elsewhere alone. When you make a list there
longer or shorter, or put it in another order, an item keeps its secrets if exactly
one item showed the same values before. Otherwise you are asked for them again.

A setting or a step owns the comments directly above it that start at the same
column, with no empty line between, and every comment below it that is indented
further than its first line. They go with it when you take it out or move it, and
the YAML of a step shows these only. Every other comment stays where it is. So put
an empty line after a step that you switched off by commenting it out, or it goes
when the step below it is deleted. A step that you put back gets its lines from
the running config, with their comments, as they are there.

**Apply draft** takes four stages: it checks the draft, saves `config.yaml` as
`config.previous.yaml`, replaces `config.yaml` and deletes the draft, then
restarts the pipeline. The program keeps answering while it restarts. Because it
is a restart, the counters and the duplicate and cooldown memory start again, and
lines that arrive by UDP during the few seconds it takes are lost. Delayed sends
are held in memory, and so are the messages that wait for their turn when the
database is off. Apply refuses while any are waiting, and offers **Apply
anyway**, which drops them and says how many.

If the file on disk changed since the program read it, Apply stops and shows the
difference, so a hand edit is not overwritten by mistake. You can **load the file
on disk**, which keeps your draft for review, or apply anyway.

If the new config fails the check, nothing is written. If it passes but the
pipeline cannot start, it stays in place, the page says the program did not
start, and nothing starts the old config by itself. **Restore previous** swaps
`config.previous.yaml` and `config.yaml` and restarts, so a restore can itself
be undone. If you apply another draft over a config that did not start,
`config.previous.yaml` is left as it is, so it still holds the one that ran.
The program remembers this until it restarts: after a restart the next Apply
replaces `config.previous.yaml`, so use **Restore previous** before you restart.
Like Apply, it refuses while messages wait, and offers **Restore anyway**.

**Load the file on disk** reads `config.yaml` again and restarts the pipeline
with it, without writing a file. Use it after editing the file by hand. The
draft bar offers it when the file changed since the program read it, and after a
start that failed. If the file is gone, nothing changes and what runs goes on.
Like Apply, it refuses while messages wait, and **Reload anyway** drops them and
says how many. On Linux and macOS, `SIGHUP` does the same, but
there is nobody to ask: it drops the waiting sends and logs how many. Windows
has no `SIGHUP`, so there the button is the way.

The interface cannot edit when the config is read from standard input (`-i`),
when `config.yaml` is a symbolic link or a mount of its own, or when the
config's folder cannot be written. The page says which, and loading the file on
disk still works, since it writes nothing. If your config folder is a read-only mount, keep the
config where the program may write beside it, or edit the file by hand.

### Secrets and files

The interface never shows a secret it holds. A secret setting shows **Set**, or
the `${NAME}` or `file:` text that stands for it, and a password inside an
address is hidden. For a setting that is an address, such as a webhook URL, it
also says where the secret points: "Stored: https://host/…", the scheme and host
and nothing else of it. When a change would make a secret go to a different address,
such as a new webhook URL or host, the interface asks for the secret again
instead of sending the old one there, and does not save the change until you
have.

A setting that names a file cannot name one of the program's
own files: the config file, its draft and its previous copy, `auth.json`,
`setup-code.txt`, the `recording` folder and everything in it, the sign-in token
file (`signin.json`) and its lock, and the temporary files the program writes
beside these while it saves them and the probe files (`.bap-probe-...`) it uses to
test that a folder can be written. This holds whether the program reads the file
or writes it, so a setting cannot be aimed at the login. A config that does it is an error when you check it with
`-check` or when the program loads it, and the interface refuses the edit. A
watchlist's `CacheFile` and `URL` together make the name of the list it
downloads, and that name is held to the same rule.

A setting that would make the program write to a file that exists already (a
[JSON Lines](#receivers) file, the database file, a watchlist's downloaded list)
is refused when you edit the draft, unless the running config already writes to
that file the same way, or the edit comes with the password.

The same goes for a value read from an environment variable or a file (`${NAME}`
or `file:`) and for the path of a key file: the interface saves them only with
your password. When you change one, a dialog asks "Enter your password", and
**Save** sends the change again with it. **Cancel** leaves that change unsaved
and shows the program's sentence under the setting. A wrong password is asked
for again. A file you have confirmed this way stays confirmed in its draft.

Each change is made against the config that is running. If another tab applied a
new config before you made yours, the change is not saved, and the page says
which setting it was and in which step, so it never lands in another step that
took its number.

### Recording and replay

`Recording.KeepMegabytes` ("Recording size (MB)" in the interface) is how much of
the raw lines received the program may keep on disk, in megabytes. It is `0`,
which is off, unless you raise it; the most is `2000`. Recording is off by
default because it keeps the **unredacted** text of every message: see
[legal.md](legal.md) before turning it on. Redaction does not apply to it.

The lines are kept in the `recording` folder beside the config file, in pairs of
files that close at 8 MiB (or a quarter of the cap, when that is smaller). A small
file beside a closed pair holds its number of lines, so that a start need not read
the whole recording. When the cap is reached the oldest pair is deleted. One that cannot be deleted is left,
and the next one goes instead. The folder is private to the program's account
(mode `0700`, or an access list on Windows). Recording stops, and the page says
why, when the folder or the disk cannot be written, when less than 1 GiB is free,
or when files that cannot be deleted keep it above the cap. It tries again every
10 seconds. A dry run and standard input are not recorded.

A replay runs the lines of the recording through the running config and the
draft and compares the two. Each runs in a sandboxed child process of the
program: it reads no secret file, writes no log, calls no receiver, annotator or
model, and refuses the connections the program itself makes. Annotators do not
run. Where an annotator's options have not changed since a line was recorded, the
replay uses what the annotator added then; where they have, the annotator is
skipped, so a filter that depends on it, such as a distance check, is shown as
not checked. So is `MaxAgeSeconds`: the recording does not hold when a line was
received, so how old a message was then is not known. The replay lets such a
message pass as if it was new enough, whatever `FilterOnFailure` says, and in
`Unless` it keeps it.

While the draft differs from the running config, the Messages page shows what the
draft would do to the recent messages. This preview is made after each change of
the draft and covers the messages received until then. The page says when that was.
Its check of `MaxAgeSeconds` goes by when a message was received, and leaves out the
time the message then waited for the steps before the filter.

### Set at start

The pages do not offer these, because they decide how the program
starts. Settings shows them as read only, with where each came from: `-listen`
(`ACARS_PROCESSOR_LISTEN`), `-c`, `-log`, `-profile-port`, `-dry-run` and `-i`.
Restart the program to change them.

The old settings `HTTPServer.Address` and `ProfilingPort` in the config file are
not protected in this way. Anybody who is signed in can write them, and they count
from the next start of the program when neither the flag nor the variable is given.
Start with `-listen` and `-profile-port 0` to rule that out.

### Login and access

At each start while no password is set, the program makes a setup code and writes
it to its log and to `setup-code.txt` beside the config file. Setting a password
deletes the file. In Docker, read it with `docker logs`.
Open the interface, enter the code and choose a password of 12 to 256
characters. The password is kept as a salted hash in `auth.json` beside the
config. It is not stored anywhere else.

Settings, **Login and access**, changes the password, signs out and has
three more lists, which are kept in `auth.json` and not in the draft:

- **Allowed host names.** The server answers only requests for its own addresses,
  `localhost`, the machine's name and these. Set the interface up through the
  name you will use, and that name is added.
- **Trusted proxies.** The addresses of a reverse proxy or tunnel whose
  `X-Forwarded-For` and `X-Forwarded-Proto` headers are believed.
- **Metrics token.** For `/metrics`, sent as `Authorization: Bearer <token>`.

If you lose the password, stop the program and run `-reset-password`. The next
start logs a new setup code. See [SECURITY.md](SECURITY.md) for what a session
can do, and [install.md](install.md#behind-a-reverse-proxy-or-a-tunnel) for
running behind a tunnel.

## The file and the command line

The config file is the one `-c` names, or else `$ACARS_PROCESSOR_CONFIG`, or else
`config.yaml` in the working folder, or else beside the program. If `-c` names a
file that is not there, the program stops. Without `-c`, no file means an empty
config, for a first start in the interface.

In Docker, put the program's path before a flag:
`docker compose run --rm --no-deps better-acars-processor /better-acars-processor -check`.
See [Running it once with a flag](install.md#running-it-once-with-a-flag).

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
| `-listen ADDRESS` | Where the web server listens, `HOST:PORT`, or `off`. Without it, `$ACARS_PROCESSOR_LISTEN`, or else `127.0.0.1:15580`. Set at start |
| `-profile-port PORT` | Debugging only: serve the Go profiler on this port, on `127.0.0.1`. Also `$ACARS_PROCESSOR_PROFILE_PORT`. `0` is off, also when the variable or the file sets a port. A port that cannot be bound stops the start |
| `-reset-password` | Remove the interface's password from `auth.json`, then exit. The program must be stopped. The next start logs a setup code |
| `-llm-signin NAME`, `-llm-signout NAME`, `-llm-test` | Sign in to a model service, sign out, or ask each configured model one question, then exit. See [ai-signin.md](ai-signin.md) |
| `-s` | Regenerate `schema.json` and the other generated files, from the source folder. With `-check`, only compare them |
| `-version` | Print the version |

On Linux and macOS a `SIGHUP` makes the program read the config file again and
restart on it, as **Load the file on disk** does; it no longer ends the
program. Messages that are waiting out a send delay are dropped by that restart,
and with the database off those that wait for their turn, since nobody is there
to be asked. A `SIGHUP` that comes during a job of the interface or a replay is
not kept for later: the log says `not reloaded: busy`, and it has to be sent
again.

## Secrets

`${NAME}` anywhere in the file is replaced from the environment before the file
is read. Quote it (`"${NAME}"`): without quotes, a value that holds `: ` or ` #`
is not read as one text. Inside `[ ]` and `{ }` the quotes are needed for the
interface too: the program runs a file with `Labels: [${LABELS}]`, but the
interface cannot show or edit it, and says so.

A `$` on its own is text, but two in a row are read as one: write the password
`a$$b` as `a$$$$b` in the file, and `$${` for a `${` that is text. The boxes of
the interface take a value as it is and do this for you. A step edited as YAML is
the file's own text.

A secret setting, such as a receiver's `APIKey`, `AccessToken`, `BotToken`,
`Password`, Discord `URL` or header `Value`, can also be `file:PATH`, which reads
the value from that file. A relative path starts at the config file's folder. A
network share or device path, such as `\\server\share`, is refused.

## Sources

Messages are the JSON the decoders write, under
`ACARSProcessorSettings.ACARSHub`, in `ACARS` and `VDLM2`.

- Set `Host`, for example to your
  [acars_router](https://github.com/sdr-enthusiasts/acars_router). Without it the
  program does not connect, and the interface shows the source as off. With
  `Host` set, `Port` is 15550 for ACARS and 15555 for VDLM2 unless you set it.
- `Transport: tcp-listen` or `udp-listen` waits on `Port`, which must be set, for
  a decoder or router to send instead, one message to a line. `Host` is then the
  address to listen on, and unset means every address. Nothing checks who sends, so
  do not open the port to a network you do not trust. In Docker, publish the port
  (`5550:5550/udp` for UDP). acars_router sends to the `host:port` in its variables
  `AR_SEND_UDP_ACARS`, `AR_SEND_TCP_ACARS`, `AR_SEND_UDP_VDLM2` and
  `AR_SEND_TCP_VDLM2`. ZMQ is not supported.
  With UDP a sender does not wait: what arrives faster
  than it can be saved is dropped and counted. If the log says that the system
  holds less than was asked for, set `net.core.rmem_max` on the host.
- `Additional` lists more connections that carry the same JSON as `ACARS`, such as
  a second router, each with its own `Tag`, `Host` and `Port`. The tag is in
  `ACARSProcessor.SourceTag` of their messages. The JSON of Inmarsat and Iridium
  decoders has another form, which the program does not read.
- `Intake` says which messages are kept. By default partial and repeated blocks,
  frames without ACARS text, CPDLC replies that only say `WILCO` or `ROGER` and
  labels `_d`, `Q0` and `SQ` are dropped.
  `DropBlankText: true` also drops ACARS messages with no text. For a feed that sends no block status,
  `WaitForLongestSeconds` keeps only the longest copy of a block. At most 1,000
  blocks wait; past that the oldest goes on early.
- `Intake.KeepPartialBlocks: true` also keeps blocks that are only part of a
  longer message, with `ACARSProcessor.Partial` set. **Partial messages can
  affect filter results:** a filter sees only that part of the text, so it can
  miss a word, or pass a fragment that the whole message would not. The program
  warns at startup while it is on.

**What a router leaves out.** acars_router reads each line and writes it again with
only the fields it knows. With its image of December 2026 these do not arrive:

- From VDLM2: the X.25 data and the state of a joined block (`reassembly`). So
  `KeepCPDLC` and `KeepX25` have nothing to keep, and repeated blocks are not
  marked: they come in as ordinary messages, whatever `KeepDuplicateBlocks` says.
- From ACARS: the sublabel, the MFI, the noise level, the airports and arrival time,
  libacars' own output, and the mark that more blocks follow.

CPDLC and ADS-C in the text of a message are not affected, as the program reads the
text itself. For the rest, let the decoder send to this program directly, to a
`udp-listen` or `tcp-listen` source.

## Decoding

Each message is marked in `ACARSProcessor.Translation` as `plain language`,
`translated` or `untranslated`, and a translation is put in `TranslatedText`.
The [Airframes
decoder](https://github.com/airframesio/acars-decoder-typescript) runs inside
the program (no Node needed). Our own decoders read formats it leaves, among
them on labels 10, 11, 14, 16 to 20, 1A, 1B, 1D, 1L, 1P, 23, 26, 27, 2A, 2D,
2H, 30, 32 to 37, 39, 3B, 3C, 3E to 3K, 3M, 3N, 3S, 3U to 3W, 41 to 45, 4G, 4P,
4R, 4Z, 4s, 5D, 5U, 5Z, 82, 86, 99, A1, H1, H2, Q2, Q3, Q7, QA, QG and QT. On
any label they read the headers that many airlines open a message with, which
give the flight, its airports and a time, and weather reports. They leave out
what they cannot be sure of, such as numbers whose meaning is not known. A
translation can hold only part of a message, and is not a check that the
message is right.
[Measuring the decode time](decode-benchmark.md) says how to time it on a
Raspberry Pi.

CPDLC and ADS-C come out in words, with `ACARSProcessor.Kind` set to `CPDLC` or
`ADS-C`. Where a message gives a position, it is in `DecodedLatitude`,
`DecodedLongitude`, `DecodedAltitudeFeet` (not always given) and
`DecodedPositionSource`. These are what the message says, not a measurement.
Some reports are sent long after they were written. When a message gives a time
that is more than 5 minutes before it was received, it has none of these fields:
its position is only in `TranslatedText`, with that time, and `Geofence`, the
tracks and the map do not use it. Only the time of day is compared, because the
dates in these messages are not reliable, so a report more than 12 hours old can
still pass for a new one.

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
(136.950 is 136.95), take `yes`, `on` or `true` for a field that is true and `no`,
`off` or `false` for one that is false, and compare text exactly otherwise
(`0700` is not `700`). To ignore what ground stations send about link tests:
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
is true for an unknown distance. A field that is not there is different:
`fields["Tar1090Annotator.AltimeterBarometerFeet"] < 5000` cannot be checked then, and
follows `FilterOnFailure`, as does an expression that fails on a message. One
that does not compile stops the program at the start.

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
position fields. A polygon's edges go the short way round the world. One that goes
round a pole is refused: use a circle there.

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
beside the config file. With the Compose example that is `/config/reference-data` in
the container and `./config/reference-data` on the host. With no config folder
mounted it is `/data/reference-data`. The folder must be writable. It needs about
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
  lost if the program stops, and at most 5000 wait for each receiver. A send that
  fails is tried three times in all, each after the delay.
- Texts are cut to what the service takes: 300 characters for `Bluesky`, 500 for
  `Mastodon` (`MaxCharacters`), 4096 for `Telegram`, which then has no markup, and
  8000 for `Matrix` and `Apprise`. Text from the radio mentions nobody there.
- After a post, the log gives a reference to take it down with `-takedown`:
  `<step>/<receiver>/<post ID>`, or `digest/<receiver>/<post ID>`. The step is counted
  in the config as it is then, so take a post down before you reorder the steps.
  Telegram allows it for 48 hours. A Matrix ID starts with `$`, so quote it:
  `-takedown '1/Matrix/$abc'`.
- `Forward` sends the whole line of the decoder, whatever `SelectedFields` says. With
  one in the config, each saved message keeps its line too. A message saved without
  it, such as one from before, is not forwarded and counts as a failed send.
- When a message is sent, planespotters.net is asked for a photo of its
  aircraft, for `ACARSProcessor.ThumbnailLink` and `ImageLink`. It gets the ICAO
  address, and its tail code if the message has no address, or there is no photo
  for that address. If your template shows the photo, show `ACARSProcessor.ImageCredit`, which names the photographer,
  beside it; a Discord embed does. With `ACARSProcessorSettings.PhotoLookup:
  false` nothing is asked, and those fields are empty.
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
  spells it the same way. The tags and the link of a watchlist are left out, as
  they often name the owner in other words. Other spellings are not found, and
  `Forward` passes on the decoder's own line.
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
`ts` writes a Discord time and takes the value last, after an optional style:
`{{ index . "ACARSProcessor.UnixTimestamp" | ts "F" }}`.
Discord reads a message as Markdown, so use `code` for text from the radio, which
could otherwise hold a link that hides its address. In a JSON payload, write each value with `json`:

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
`-listen 127.0.0.1:8080`, or `-listen off` to have no server. The old
`HTTPServer.Address` in the file still works when neither is set, and the check
warns. In the container image the variable is `:15580`, and it wins over the
file. The server serves the [interface](#the-interface), `/healthz`, `/metrics`
for Prometheus, and `/api/*`, which the interface uses. `LogFormat: json` writes
one JSON object per log line. With `ColorOutput` unset, only a log in a terminal is
coloured, and not when the variable `NO_COLOR` is set.

What needs a login (see [Login and access](#login-and-access)):

| Route | Answer |
| --- | --- |
| The pages and their assets, `/api/session`, the login and setup routes | Anyone with an allowed `Host` |
| `/healthz` | Anyone with an allowed `Host`: 200, or 503 while a source has been disconnected or unable to listen, or the database has taken no message, for over 2 minutes, or the run failed. What is down and why a run failed need a session |
| `/metrics` | A session, or the metrics token as `Authorization: Bearer <token>`. Without either, 401, from the same machine too |
| Everything else, `/api/messages`, `/api/events` and the rest of `/api/*` | A session |
| `/api/tracks` | A session, and `HTTPServer.Tracks: true`; without the setting, 404 |

Being on the same machine is not a login. A request whose `Host` is not an
address, `localhost`, the machine's own name or a name you added under Login and
access gets a 421 answer. The messages the interface shows leave out a route or
CPDLC instruction looked up at Airframes, a route looked up at adsbdb, and the
weather at the destination of an adsbdb route. With `ADSBdb` on, keep
`WeatherAnnotator.Source` in any `SelectedFields`, or no weather is shown there.

Make the metrics token in Settings, Login and access. A Prometheus job:

```yaml
scrape_configs:
  - job_name: acars-processor
    authorization: {credentials: "<the metrics token>"}
    static_configs: [{targets: ["127.0.0.1:15580"]}]
```

[What 3.x keeps](#what-3x-keeps) lists the metrics.

A reverse proxy must add an `X-Forwarded-For` header and be listed as a trusted
proxy in Settings, Login and access, by the address the program sees it come
from. Without that, the program cannot tell its visitors apart, and all of them
share one limit on wrong passwords. When the program runs in Docker that address
is not `127.0.0.1`: see [install.md](install.md#a-proxy-and-docker).

`HTTPServer.Tracks: true` also keeps every position, from a message or an ADS-B
annotator, in the database, unless a step [redacts](#redaction). `/api/tracks` lists the aircraft, and
`/api/tracks/N00001` (tail code or ICAO address) gives one as GeoJSON, which most
map programs open. A gap of over an hour starts a new line, a line is cut at
the antimeridian, and a position the aircraft could not have reached at 700
knots is left out. The list covers the newest 50000 positions and a track the
newest 10000. An annotator's position is not kept for a message over 5 minutes
old, and what a ground station's message says is not kept. Positions are deleted
when messages are. Without a database they are kept for a day, or until memory
for them is short or the program stops. Many are reported by the aircraft itself and are not checked
beyond that.

## What 3.x keeps

These stay as they are in every 3.x release, so what you build on them goes on
working. New ones can be added.

- The settings of the config file: their names and what they mean. A default can
  change, with a line in the [changelog](CHANGELOG.md).
- The [message fields](default_fields.md), in templates, conditions and the JSON
  that receivers send. `ACARSMessage.Model.*`, `VDLM2Message.Model.*` and the
  `Processed` of both belong to the database, and can change.
- The values of `ACARSProcessor.From` (`Aircraft`, `Ground station`) and of
  `ACARSProcessor.Kind` (`ACARS`, `CPDLC`, `ADS-C`, `XID`, `X25`).
- The template functions `json`, `trunc`, `default`, `code`, `ts`, `formatTime`
  and `footer`.
- The names an `Expression` reads: `Text`, `Label`, `TailCode`, `FlightNumber`,
  `ICAO`, `StationID`, `From`, `Kind`, `DistanceNm`, `DistanceMi`,
  `SignalLeveldB`, `FrequencyMHz`, `Emergency` and `fields["any field"]`.
- The MQTT topics `<TopicPrefix>/message` and `<TopicPrefix>/status`.
- The [flags](#the-file-and-the-command-line) and their environment variables.
- `/healthz` and `/metrics`.
- What `/api/tracks` answers to somebody who is signed in. How a script signs in
  can change.
- The exit codes and the metrics below.

A setting or field that is renamed keeps its old name too, with a warning. Old
names and keys go in 4.0.

A setting for an outside service, such as an ADS-B site, Airframes or an AI
sign-in, works for as long as that service does. A security fix may have to break
one of these promises.

These can change in any release: the rest of `/api/*`, which is for the
interface; the files the program keeps for itself, such as the database,
`auth.json` and recordings; the wording of the log and of `-check`; and the Go
packages.

| Exit code | Meaning |
| --- | --- |
| 0 | It ended as it should |
| 1 | It failed, such as over an address or port that is in use, or `-healthcheck` found the program unhealthy |
| 2 | Unknown or missing arguments |
| 78 | The config cannot be used, the `-listen` address or the profiler's port is not a valid one, or `-c` names no file. With the web server on, a config with a mistake in it, or a folder that `-c` names, does not stop a start: the page shows why |
| 100 | `-s` changed a generated file, or with `-check` found one out of date |

The metrics count from the start of the current run, so Apply starts them over.
The label `step` is the step's place in the running config, `s1` for the first.

| Metric | Type | Labels | What it is |
| --- | --- | --- | --- |
| `acars_processor_run_started_seconds` | gauge | | When the run began, in Unix time |
| `acars_processor_source_connected` | gauge | `source` | 1 while connected, else 0. A source that listens is not here |
| `acars_processor_received_total` | counter | `source` | Messages received |
| `acars_processor_skipped_lines_total` | counter | | Lines that could not be read |
| `acars_processor_dropped_total` | counter | `reason` | Messages dropped before the first step. The reasons are words, and can change |
| `acars_processor_queue_depth` | gauge | | Messages waiting in memory |
| `acars_processor_queue_dropped_total` | counter | | Messages dropped because the queue was full |
| `acars_processor_database_failures_total` | counter | | Messages that could not be saved or marked as done |
| `acars_processor_finished_total` | counter | | Messages that went through all the steps |
| `acars_processor_filtered_total` | counter | `step`, `module` | Messages filtered, by the filter that did it |
| `acars_processor_sent_total` | counter | `module` | Messages sent, by receiver |
| `acars_processor_send_failures_total` | counter | `module` | Sends that failed, by receiver |
| `acars_processor_killed_total` | counter | | Sends stopped by the kill switch |
| `acars_processor_panics_total` | counter | | Messages given up on because of a fault in the program |
| `acars_processor_step_reached_total` | counter | `step` | Messages that got to the step |
| `acars_processor_step_filtered_total` | counter | `step` | Messages the step filtered |
| `acars_processor_step_added_total` | counter | `step` | Messages the step added something to |
| `acars_processor_step_sent_total` | counter | `step` | Messages the step sent |
| `acars_processor_step_failed_total` | counter | `step` | Messages the step could not send |
| `acars_processor_step_held_total` | counter | `step` | Messages the step could not send, kept for the next start |
| `acars_processor_send_tries_total` | counter | `step` | Tries to send, repeats included |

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
