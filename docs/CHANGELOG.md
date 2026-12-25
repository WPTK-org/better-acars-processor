# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions are described in
[UPGRADING.md](UPGRADING.md).

## [Unreleased]

### Changed

- The Compose example pulls the released image instead of building one.
  `BAP_VERSION` in `.env` picks the version.

## [3.0.0] - 2026-12-25

The first release of this fork, from upstream's v2.0.3. Read
[UPGRADING.md](UPGRADING.md) before moving to it.

### Changed

- The container runs as user 10001 and works in `/data`, so `config.yaml` and
  the database move there. See [UPGRADING.md](UPGRADING.md).
- Release binaries are built by GoReleaser and are reproducible.
- The program, container image and Go module are renamed to
  `better-acars-processor`, `ghcr.io/wptk-org/better-acars-processor` and
  `github.com/WPTK-org/better-acars-processor/v3`.
- The User-Agent sent to webhooks and lookups names this fork, its version and
  its address, and the Discord message footer names it too.
- `schema.json` is indented, has an `$id` pointing at this repository, and the
  example config points editors at it.
- `go.mod` requires Go 1.27.5.
- `go-sql-driver/mysql` 1.11.0.
- The SQLite driver is `ncruces/go-sqlite3`, which needs no CGO. It uses one
  connection, and a database file runs in WAL mode with a busy timeout and
  `synchronous=NORMAL`.
- Release binaries and the container image are built with CGO off.
- A source `Host` without a `Port` uses 15550 (ACARS) or 15555 (VDLM2),
  acars_router's ports, and the example config connects there.
- Partial and duplicate blocks, frames without ACARS text and labels `_d`, `Q0`
  and `SQ` are dropped when received.
- `From` comes from the frame or block ID, and `Acknowledge` is text.
- Photos are not looked up while receiving. `ThumbnailLink` and `ImageLink`
  are filled when a message is sent, after the filters.
- Outside calls have a timeout, a checked status and stop on shutdown.
  Receivers, annotators and photo lookups are fixed as listed in
  [UPGRADING.md](UPGRADING.md).
- A config that cannot be used stops the program (code 78); unknown keys and
  unset `${VAR}`s are warned about, and unset settings get their defaults when
  the config loads.
- Some fields are renamed (`SignalLeveldB`, several `Tar1090Annotator` ones) and
  carry both names until 4.0.
- Message text is cleaned when it is received.
- The profiler listens on `127.0.0.1` only, and colour is off unless the log
  goes to a terminal.
- A container can take 10 minutes to start before failed health checks count.
- Lint covers the whole repository.
- A setting that names a file can no longer name one of the program's own files.
  A config that does is an error when it is checked or loaded. See
  [UPGRADING.md](UPGRADING.md).
- The fields `RSSISignalPowerdBm` and `NacAltitudeMCP` of the ADS-B annotators
  are now called `RSSISignalPowerdB` and `NavAltitudeMCP`, and
  `ACARSMessage.SignaldBm` is `ACARSMessage.SignaldB`: neither level is in dBm. The
  old names still work. See [UPGRADING.md](UPGRADING.md).
- Old names of settings and fields work until 4.0, and unknown keys stay a
  warning in every 3.x. The check names old field names that a config uses, also in
  templates, conditions and an `Expression`, and what still looks for `From` to be
  `Tower`.
- A `Frequency` of 1,000,000 or more is read as Hz, the only form 2.0.3 could
  match, with a warning. Release candidates filtered every message with it.
- The log says `no value to check` for a message that is filtered because an
  option could not be checked, such as a distance that is not known.
- `schema.json` states the limit of `PreviousMessageSimilarity.Similarity`:
  above 0, at most 1.
- `-c` with a file that is not there stops the program, with a line that gives the
  path. It started on an empty config, received nothing and looked healthy.
- `filtered_total` in `/metrics` labels a step `s1`, as the other metrics do, and
  not `1`. [What 3.x keeps](configuration.md#what-3x-keeps) lists every metric
  and exit code, and says what stays the same in all of 3.x.
- `schema.json` has the limits the program has, and no longer calls a setting
  required that is not, such as `Port`, `ACARSHub`, a webhook's `Method` or a
  Mastodon `ClientID`. An editor marked configs as wrong that the program takes.
  Mastodon's `Server` has an example there and no default.
- `MessageQueueSize` is at most 1,000,000 and `ACARSHub.MaxConcurrentRequests` at
  most 1,000. A larger number is an error now, in the check and in `schema.json`.
- `schema.json` gives `Host` and `Port` of the ACARS and VDLM2 connections as
  `examples`, not as `default`. No config changes its meaning: a source that is
  not set was never turned on by them. See [UPGRADING.md](UPGRADING.md).
- A message sent by a ground station now has `From` set to `Ground station`
  where it said `Tower`, in templates, logs, receivers, `-replay` and the
  database. The `FromTower` filter option is now called `FromGroundStation`; the
  old name still works and the check warns. See [UPGRADING.md](UPGRADING.md).
- CPDLC replies that only say `WILCO` or `ROGER` are dropped unless
  `Intake.KeepCPDLCAcknowledgments` is on. See [UPGRADING.md](UPGRADING.md).
- A `Public` or `AllowUnredactedPublic` key anywhere but in a receiver's
  settings, or in a top-level `x-` anchor merged into them, stops the program. It
  used to be ignored with a warning, which left a public feed treated as
  private. A config with too many aliases to check stops it too, as does
  `Public` with no value. `AllowUnredactedPublic` without `Public` is warned
  about.
- A key set twice in one mapping, including a second `<<`, stops the program,
  as does a second YAML document or a `!!binary` key.
- With `ACARSHub.Intake.KeepPartialBlocks` on, the program warns at startup that
  partial messages can affect filter results.
- Project documents moved to `docs/`, and `config_example.yaml` and
  `config_all_options.yaml` to `examples/`. `schema.json` has not moved.
- The web server is on by default, at `127.0.0.1:15580`. `HTTPServer.Address`
  and `ProfilingPort` in the file are deprecated: they still work when no flag
  or variable is set, and the check warns.
- With the server on, a config that fails its check no longer stops the program
  (exit 78). It keeps running with no pipeline, `/healthz` answers 503, and the
  interface says what is wrong. With `-listen off` it still exits 78.
- Every route that shows messages, tracks or state needs a login. The server
  answers only to allowed host names (421 otherwise), refuses cross-site
  requests and sends security headers. `/metrics` needs a login or a metrics
  token (`Authorization: Bearer`), from any address, and `/healthz` shows which
  source is down or why a run failed only to a login. See
  [UPGRADING.md](UPGRADING.md).
- `/events` is gone: `/api/events` sends typed events. `/api/messages` answers an
  object with each message's trace, not an array.
- The container image listens on port 15580. The compose example publishes it on
  `127.0.0.1` and keeps the config in `./config`, which the program must be able
  to write.
- `BlockPrivateAddresses` and `AllowedPrivateAddresses` now apply to the
  `Forward` and `MQTT` receivers too.
- The reason a message was filtered names only the option that filtered it, and
  shows "inverted" in words.
- A message with no signal level in the decoder's JSON no longer carries
  `ACARSProcessor.SignalLeveldB`. A level of exactly 0 dB is a value.

### Added

- `-check`, `file:` secrets, template functions such as `json`, the
  `Timezone` setting, `ReceivedAtISO8601` and `UnixTimestampMs` fields, and a
  warning for field names no message has.
- `Public` and `AllowUnredactedPublic` on receivers.
- `Transport: tcp-listen` and `udp-listen`, and `ACARSHub.Additional`
  connections.
- Annotators `ADSBProviders`, `ADSBdb` and `Airline`, map links, the tar1090
  `PublicURL` setting and lookup caches. Receivers marked `Public` are not sent
  the `ADSBdbAnnotator.Route` fields, as adsbdb does not allow its routes to be
  published.
- An example Docker Compose setup, webhook recipes and a sizing guide.
- Receivers `Apprise`, `Bluesky`, `Forward`, `JSONLines`, `Matrix`, `MQTT` (with
  Home Assistant discovery) and `Telegram`.
- `Delay` on receivers, `MapURL` on Discord and Mastodon, and a daily or weekly
  `Digest`.
- `-takedown` for public posts and `PublicKillSwitchFile`.
- Images for `linux/arm64` and `linux/arm/v7`, and binaries for armv7, Intel
  Macs and ARM Windows. Releases carry build attestations.
- A native Windows service mode and a `-log` option.
- `-healthcheck`, used by the container image's `HEALTHCHECK`.
- `BlockPrivateAddresses` and `AllowedPrivateAddresses`, and a warning for a
  Discord URL that is not a webhook.
- `-replay FILE` runs saved messages through the config and prints totals;
  `-dry-run` receives as usual and sends nothing.
- `HTTPServer.Address` serves `/healthz`, `/metrics`, `/api/messages` and
  `/events`. A summary of the counts is logged every 10 minutes.
- `LogFormat: json`, `NO_COLOR`, `ACARS_PROCESSOR_CONFIG` and a startup summary
  line.
- Failed sends are retried, honouring `Retry-After`.
- Tightened which redirects are followed.
- `ACARSHub.Intake` settings for which messages are kept.
- Message fields for direction, ICAO address, kind, partial blocks, block ID,
  message number, sublabel, MFI, OOOI times, airports, noise level, ARINC 622,
  libacars, XID and X.25.
- A backup of the SQLite database before its schema changes.
- `Database.RetentionDays`: processed messages older than this are deleted at
  start and then hourly, and SQLite gives the space back.
- Filter options `DuplicateWindowSeconds` (exact duplicates, in memory) and
  `MaxAgeSeconds`.
- `-version` flag. The version, commit and build date are set at build time and
  logged at startup.
- CI workflow with one required check named `ci`: build, vet, `go test -race`,
  lint, generated-file check, example compose file check, dependency licence check, workflow
  lint and a container image build.
- Nightly workflow with `govulncheck` and a check for new upstream commits.
- Release workflow for `v*` tags: builds for Linux (amd64, arm64, armv7),
  Windows (amd64, arm64) and macOS (amd64, arm64), SHA-256 checksums, a draft
  GitHub release
  and a container image. `latest` moves only for the highest stable version,
  never for a prerelease or an older release. Malformed tags, and tags on commits that are not on main, are rejected.
- Dependabot for Go modules, Docker and GitHub Actions.
- GitHub Actions lockfile (`.github/workflows/actions.lock`) pinning every
  action, direct and transitive, to a commit. Pull requests check that it covers
  every workflow, and the nightly workflow verifies it against GitHub.
- `SECURITY.md`, `UPGRADING.md`, issue forms and a pull request template.
- `THIRD_PARTY_DATA.md` and `docs/windows.md`.
- A short README with a notice of modification, and `docs/` pages for
  installing, configuration, and privacy and legal notes.
- `HideOwnerNamesFromPublic`: hides aircraft owner and operator names that
  lookups return from `Public` receivers. Off by default.
- Annotators: `Airframes`, `AircraftDB`, `FAA`, `Airports`, `Weather` and
  `GroundStation`.
- `Airframes` gives a CPDLC reply the ground instruction it answers
  (`AirframesAnnotator.Instruction`), when Airframes heard it. It is never sent
  to a `Public` receiver.
- `ReferenceDataDirectory`, where downloaded reference data is kept.
- The licence texts of the Go modules and the fonts in the program come with each
  release, as `THIRD_PARTY_LICENSES.txt`. They are in the image too, under
  `/usr/share/licenses/better-acars-processor/` with the program's own `LICENSE`.
- `ACARSProcessor.ImageCredit` names the photographer of the photo a message
  gets, and a Discord embed that shows the photo says so below it. If your
  template shows the photo, show this field with it.
- `PhotoLookup`: set it to `false` and planespotters.net is no longer asked for
  photos. It was always asked, with the ICAO address or tail code of each message
  sent, and still is when the setting is not there.
- An opt-in LLM filter and annotator for any OpenAI-compatible API, with daily
  limits, and `LLMProcessedNumberAbove` and `LLMProcessedNumberBelow` again. See
  [docs/llm.md](llm.md).
- The language model is told what a message's label is for and what the decoders
  read in it, and its extracted values are checked against the decoders too.
- LLM `Provider` for OpenAI, Azure, Vertex AI, Gemini, Bedrock, Anthropic,
  OpenRouter, xAI, Meta and DeepSeek, with each one's address and parameters;
  `APIKeyFile`, a key or token read for every request; and `Auth`.
- [Sign-in in a browser](ai-signin.md) with `-llm-signin`: OpenRouter, and Sign
  in with ChatGPT to use your own ChatGPT plan, and Google sign-in for Gemini
  through its native API (`Auth: signin`). `-llm-signout` ends a sign-in, and
  `-llm-test` checks every configured model.
- The web interface's server can test a model of the saved config and sign in
  to and out of OpenRouter, ChatGPT and Gemini. See
  [docs/llm.md](llm.md#testing-from-the-web-page) and
  [docs/ai-providers.md](ai-providers.md).
- A busy or unreachable model service is tried again within `Timeout`.
- Azure OpenAI and Microsoft Foundry: the `Azure` settings and Microsoft Entra
  ID sign-in (client secret, certificate, managed identity, workload identity
  and the default chain), government and China clouds, and clearer errors. See
  [docs/ai-azure.md](ai-azure.md). An Entra ID token is not sent to API
  Management, which takes an API key. A model's `...File` settings
  refuse network share and device paths.
- Claude models on Microsoft Foundry (`Provider: azure`) and on Google Vertex
  AI (`Provider: vertex`), with Anthropic's Messages API and the Azure and
  Google sign-ins. See [Azure](ai-azure.md#claude-models) and
  [Vertex AI](ai-google.md#claude-models).
- Amazon Bedrock: Bedrock API keys or AWS credentials (SigV4, with profiles,
  SSO, roles and instance roles), an `AWS` settings block, the address from the
  Region, and the Converse API for Claude, Nova, Llama and others. `API` chooses
  between it and chat completions. See [docs/ai-aws.md](ai-aws.md).
- LLM `Provider: openclaw`, for an OpenClaw gateway. It is not recommended:
  loading a config that uses it logs why, and how to ask the model server
  behind it instead. See [docs/ai-openclaw.md](ai-openclaw.md).
- Google Cloud for the LLM modules: `Provider: vertex` and `gemini` sign in with
  application default credentials, a service account key or workload identity
  federation (`Auth: adc` and a `Google` block), with Vertex AI's address built
  from the project and location. See [docs/ai-google.md](ai-google.md).
- LLM `Provider: anthropic` speaks Anthropic's Messages API, and `API` chooses
  it or chat completions elsewhere. Sign in without a lasting key with `Auth:
  anthropicfederation`, `antcli` (the `ant` CLI's sign-in) or
  `openaifederation`. See [docs/ai-anthropic-openai.md](ai-anthropic-openai.md).
- Every message is marked plain language, translated or untranslated
  (`Translation`), with the translation in `TranslatedText`, from the Airframes
  decoder run inside the program.
- Our own decoders for many airline formats that the Airframes decoder does
  not read: airports, positions, gate, runway and arrival times, runways, wind,
  temperature, weather observations and crews' own words. See [Decoding](configuration.md#decoding).
- CPDLC and ADS-C are read into words, and `Kind` says which.
- Positions from message text and ADS-C in the `Decoded...` fields, used by
  `MapURL` too.
- What else a message says, as fields: `ReportType`, `ETA`, `AlternateAirport`,
  `DepartureRunway`, `ArrivalRunway`, `OutsideAirTemperatureC`,
  `WindDirectionDegrees` and `WindSpeedKnots`. See
  [Decoding](configuration.md#decoding).
- `LabelDescription` for many more labels, and the label groups `group:position`
  and `group:weather`. `group:atc` has every air traffic control label.
- The `Kinds` filter.
- The `Geofence` filter: named circles and polygons, inside, outside, enter and
  exit.
- `Intake.WaitForLongestSeconds` for feeds that send no block status.
- `HTTPServer.Tracks`: each aircraft's positions, kept and served as GeoJSON.
- A `Redact` step, which removes or hashes the tail code, flight number and ICAO
  address, leaves out links and annotator fields, and masks or removes the
  message text. A `Public` receiver behind it does not need
  `AllowUnredactedPublic`. Masking is a best effort: check what it leaves. See
  [Redaction](configuration.md#redaction).
- Redaction hides the message's own flight number however its airline and number
  are split, and also where the number stands alone or without its letters.
- Redaction masks positions given with two decimals too.
- Redaction also hides the identifiers that lookups return for the message,
  whether or not they are selected.
- `HTTPServer.Tracks` keeps nothing while any step redacts, and the program says
  so at startup.
- A `Geofence` whose only ADS-B annotator comes after a redacting step is
  refused at startup, as it could get no position from it.
- Filter options `TailCodes`, `FlightNumbers`, `FlightPrefixes`, `StationIDs`,
  their `Exclude...` forms, and `ExcludeLabels`.
- The `Cooldown` filter: a limit per aircraft, flight or station that never
  holds back an emergency.
- Filter options `Fields` (conditions on any message field), `Expression`,
  `MaximumDecodeErrors`, `MaximumGarbledShare`, `MinTextLength`,
  `MaxTextLength`, `Squawks` and `EmergencyStatus`.
- `WordAlerts`: whole words, keyword packs and regexes.
- `Unless`, `SkipRemainingFilters` and `InvertResult`.
- Discord `HighlightEmergency` and `EmergencyRoleID`.
- `Intake.DropBlankText`.
- `DatabaseFlags` on the `Tar1090` and `ADSBProviders` annotators, and the
  `Military` and `Interesting` filters.
- The `Label` annotator (`LabelDescription`), and `group:NAME` in label lists.
- The `Watchlist` annotator, for lists such as plane-alert-db, and the
  `WatchlistHit` and `WatchlistCategories` filters.
- A web interface, at `127.0.0.1:15580` by default, with the pages Pipeline,
  Replay, Messages and Settings, in light and dark themes. It is the way to
  configure the program; the YAML file still works. See
  [The interface](configuration.md#the-interface).
- A password for the interface. Each start before one is set makes a setup code,
  logs it and saves it in `setup-code.txt` beside the config file; enter it in the
  interface to choose the password. `-reset-password` removes the password.
- Allowed host names, trusted proxies and a metrics token, kept with the
  password in `auth.json` and changed under Settings, Login and access.
- `-listen` and `ACARS_PROCESSOR_LISTEN` set where the server listens, and `off`
  turns it off. The program starts with no config file, on an empty config.
- `-profile-port` and `ACARS_PROCESSOR_PROFILE_PORT` start the profiler on
  `127.0.0.1`. On a port that cannot be bound, the start stops with an error
  that names it.
- A draft of the config, kept beside it as `config.draft.yaml`. It is checked after
  each edit, and one that fails the check is kept but cannot be applied. The
  interface shows what changed from the running
  config. An edit changes only the lines it must: blank lines, `${NAME}` and
  `file:` values stay, and so do comments, such as a commented-out step beside
  one that is deleted. A step that is put back has the very lines of the running
  config again.
- A draft bar with Review changes, Apply draft, Restore previous and Load the
  file on disk. They restart the pipeline in place and keep the program answering. The old config is
  kept as `config.previous.yaml`. While delayed sends wait they ask before
  dropping them, and the bar says in words when a draft cannot be applied. On
  Linux and macOS, `SIGHUP` reloads the config file and drops waiting sends.
- Pipeline page: the steps with their counts, each edited in a form or as YAML.
  Add a step or a condition from a list, move a step up or down, revert or delete
  it. A condition that needs something from a step above it (a position, ADS-B
  data, database flags, a watchlist, a language model's number) says so until a
  step above adds it.
- A secret has to be entered again when the address it is sent to changes.
- Settings page: This device (theme), every program setting, the settings that
  are set at start, and Login and access. The time zone is chosen from a list with
  offsets and is saved with the draft.
- The form of a language model step asks for the provider first, then the
  address, the model and how to sign in, and shows only the settings of that
  provider and sign-in. It has a Test connection button for the saved config, and
  a step that signs in with ChatGPT, Gemini or OpenRouter can sign in and out
  there; the models a ChatGPT plan offers become choices for the model.
- Messages page: search, an outcome filter, each message's text, and a trace of
  what every step did to it, with every send try and its reply status. While
  there is a draft, a Draft column says what the draft would do to each message.
- The trace is also kept by the program: the time each step took, which option
  filtered a message, and for sends every try. `/metrics` gains `step_*_total`
  series per step, `send_tries_total`, `killed_total` and `run_started_seconds`.
- `Recording.KeepMegabytes` keeps the raw lines received, in a `recording` folder
  beside the config file, for replay. Off by default; up to 2000.
- Sources report `listening` and the time of their last message.
- The config file's secrets are hidden wherever the interface shows the config.
  `schema.json` marks secret (`x-secret`) and path (`x-path`) settings, the
  modules of a step (`x-modules`) and old names (`x-deprecated`).
- A warning on Windows when the config folder can be read by other users.
- Replay and preview in the interface: the recording is run through the running
  config and through the draft, in sandboxed child processes that send nothing,
  and the draft can be tried on recent messages before Apply.
- Replay page: the totals by step, the messages that would newly be sent or no
  longer be sent, and both traces of each message. Recording can be turned on from
  the page.
- On a first start the Pipeline page says that no source is set and links to the
  Sources group of Settings. A source that is not set shows empty boxes and says
  it is off.
- A link to one group of Settings, such as `/settings#set-sources`, opens the page
  at that group, also after the log-in.
- A source shows "Connecting" while its first attempt to connect is under way,
  not "not connected" in red, and the top bar and the Sources lines follow a
  source that connects or drops at once. The `state` of a source in
  `/api/status` can now be `connecting`.
- A failed send in a message's trace and a failed model test say the cause in
  plain words (cannot reach the address, refused, unknown model, no answer in
  time, not signed in, address not sent to), with the program's own line under
  it. A receiver is named by its title there.
- A stored address shows where it points ("Stored: https://host/…") and
  nothing else of it. This holds for settings that are an address, such as a
  webhook URL.
- The Replay page names steps as the Pipeline page does, and the Messages list
  no longer cuts its text column at tablet widths.
- A value read from an environment variable or a file, a key-file path, and a
  path that makes the program write to a file that exists already can be saved
  from the interface: it asks for your password in a dialog. A file you have
  confirmed that way stays confirmed in its draft.
- A change typed before another tab applied a different config is not saved into
  the new config. The page says which setting was not saved.
- The session cookie is named for the port, `bap_session_<port>` (and
  `__Host-bap_session_<port>` over HTTPS), so two programs on one machine,
  opened on two ports in one browser, do not sign each other out. See
  [UPGRADING.md](UPGRADING.md).
- `ACARSProcessor.NoiseLevel` is also there for ACARS messages that come straight
  from acarsdec. acars_router leaves it out.

### Fixed

- Stopping the program cut off work in progress and left the database open.
- A message was marked processed when its receivers were down, so it was
  never delivered.
- The database grew without limit, in memory and on disk.
- A failure to write the processed mark to the database was not logged, empty
  and false values were not written back, and the time processing started was
  never recorded.
- Saved VDLM2 messages lost the source address and type: source and
  destination shared columns.
- One failed connection ended the VDLM2 feed, reconnecting leaked sockets, and
  one bad line dropped the connection or ended the program.
- Reading stdin looped forever at the end of the input.
- Startup hung on a backlog of unprocessed messages.
- A panic while processing one message ended the program.
- Database setup: the wrong folder was created, MariaDB connected when disabled
  and mangled some passwords, and unknown types used SQLite.
- A regex listed twice, or used in two steps, left later ones uncompiled and the
  program exited on the first matching message. A bad regex is now a plain error
  at load.
- `FilterOnFailure` was ignored when data was missing, and `Invert` turned
  missing data into a drop.
- `More` and `ASSStatus` filtered every message, and `HasText: false` acted like
  `true`.
- `AboveSignaldBm`, `BelowSignaldBm` and `Emergency` never ran. The signal
  options are renamed to `AboveSignaldB` and `BelowSignaldB`.
- `Frequency` did not match ACARS messages given in MHz.
- The dictionary phrase count carried on across words that are not in the
  dictionary. Looking words up is also much faster. Words separated only by a
  line break or tab were read as one.
- `PreviousMessageSimilarity` compared with the oldest stored messages, stopped
  at a shorter match under `DontFilterIfLonger`, and ignored database errors.
- `FromAircraft` behaved like `FromTower`.
- A binary built without CGO could not open its database, so it did not start.
- The release workflow could not build: it pinned Go 1.23.6 and its matrix
  excluded every Windows build.
- The image workflow published `latest` on every push to main and put the tag
  name into a shell script.
- Generating `schema.json`, `config_all_options.yaml` and `default_fields.md`
  needed two runs and called planespotters.net.
- ACARS and VDLM2 sources could not connect to IPv6 addresses, written with or
  without brackets.
- A panic or crash on Discord color and timestamp fields, or on a failed ADS-B
  Exchange request.
- Discord rejected long messages, and message text could ping people or break a
  code block.
- One failing receiver stopped the others, and a reply outside 2xx counted as
  success.
- VDLM2 messages used the ACARS `SelectedFields`, and tar1090 `SelectedFields`
  did nothing.
- Distances were measured from 0,0 when no reference position was set, and
  `AircraftAltitudeFeet` from ADS-B Exchange was not the altitude.
- Webhooks were not sent as `application/json`, and the example templates sent
  `<no value>`.
- A Mastodon receiver without `PostGoTemplate` posted an empty status, and a
  webhook without `PayloadGoTemplate` sent an empty body. Both now send the tail
  code and the text; a webhook using `GET` or `HEAD` still sends no body.
- A plain (`Embed: false`) Discord message over 2,000 characters lost its later
  fields. It is still one post, cut as before, with the whole text attached as
  `message.txt`.
- `LICENSE` had small slips in it, a lower case "you" where a sentence starts. It
  is the standard text of the GNU General Public License again. The terms are the
  same.
- Mastodon: anything starting `http://` was counted as 23 characters, so a long
  string that is not a link could make a post too long to be taken. Only what
  Mastodon takes for a link counts as 23 now.
- Discord's `EmbedColorGradientSteps` was never used. The gradient now takes
  the listed colors; without any it is the built-in one.
- `/api/messages` and `/events` showed the `ADSBdbAnnotator.Route` fields. They
  are left out, as for a public receiver.
- A `<<` merge written after a key replaced it, which could make a public
  receiver private. A mapping's own keys now win wherever the merge is, and a
  quoted `"<<"` is not a merge.
- `/api/messages` and `/events` showed the weather for the destination of an
  adsbdb route.
- A config file with a bad `HTTPServer.Address` is refused and the page that says
  so is served on the default address.
- The trace shows the reply status of a successful send for every receiver that
  sends over HTTP.
- `-replay` printed "lines read: 0" when `WaitForLongestSeconds` was set, because
  it never flushed the longest-copy hold. It does now.
- Text in the config that is written without quotes is read as it is written.
  `Labels: [00]` was read as `0` and never matched, and `NO` as `false`. See
  [UPGRADING.md](UPGRADING.md).
- A value of the wrong kind is reported with its line, its step and what is
  wanted, such as `line 5: step 2: Filter.Builtin.Labels must be a list, such as
  [H1]`. A config that is not YAML is reported once, with the line of the fault.
- A config file with a NUL character in it was read up to there, with no error. One
  that a power cut had filled with them, or that was saved as big-endian UTF-16, ran
  as an empty config. Such a file is refused now, with the line and what to do, also
  one with NULs only after its whole text, which ran as it should before.
- A `${` that is not closed, or that no variable name follows, is reported with
  its line, also when it is in a comment. The check says that `EnableProfiling`
  is now `-profile-port`, and that `Type: mariadb` needs `ConnectionString`.
- A password without quotes that starts with `*` was written to the log and shown
  in the error of the config. The error names its line now, not the text.
- `DuplicateWindowSeconds` counted a message that another option of the same
  `Builtin` filter had dropped, so the good copy that followed, from another
  station or without decode errors, was dropped as a repeat. It now runs after
  the other options, and counts only what they keep or `Unless` rescues.
- `Builtin` stops at the first option that drops a message, so
  `PreviousMessageSimilarity` no longer reads the database for one that another
  option drops.
- `ExcludePhrases` took time with the square of a text's length: a line of 1 MB
  held a worker for most of a minute.
- An `Expression` that compares a field the message does not have logged a
  warning for every message. It counts as not checkable, as in other options,
  and `FilterOnFailure` still decides. A filter error in the log now names the
  filter and the option when the message goes on, too.
- A `Retry-After` of more than a day counts as a day. One wrong header, such as
  a point in time in place of a delay, stopped a language model or a lookup
  until the program was restarted.
- One receiver that was down held up all the others: every message waited up to
  30 seconds for it, or a minute for an MQTT broker. Now only the first message
  waits. Those after it get one try each until the receiver is back. After a try
  that took more than a second to fail, such as one that ran into its time limit,
  messages for that receiver fail at once for a minute, and then one tries it
  again. With the database enabled, a message that could not be sent goes out
  again at the next start or Apply, to the receivers that have not got it. One gets
  it again if its settings have changed, other than a password, if another has the
  same settings, or if it has a `Delay`. Without a database it is lost for that
  receiver, and messages held by `Delay` are in memory only.
- A message was given up at once when a service asked for a wait of more than 30
  seconds, and without a database it was lost. The program now waits up to a
  minute when it is asked to.
- An MQTT message with `QoS` 1 or 2 was lost when the broker went away before it
  had acknowledged it. It is tried again now, like any other failed send, so it
  may arrive twice.
- After Discord had answered 404 for a deleted webhook, later messages counted
  as sent, in the page and in `/metrics`, though nothing went out. They count as
  failed now. A message that `Forward` leaves out because this program forwarded
  it before shows as skipped, not as sent.
- New Relic silently drops an event that has a text of more than 4,096
  characters. Longer texts are now cut to that.
- With `HideOwnerNamesFromPublic` on, a watchlist's tags and link still went to
  `Public` receivers, though they often name the owner. They are left out now.
- ADS-B Exchange was asked again for every message while it was refusing or not
  answering. It is now left alone for a while, like the other services: for as
  long as it says, for a minute, or for 10 minutes when it refuses the key.
- Text from the radio can no longer make a link that hides its address in
  Discord's field list. A `MessageGoTemplate` is sent as you wrote it.
- While planespotters.net refused or did not answer, each new aircraft held its
  message for up to 5 seconds for a photo. The site is now left alone for a
  while after that, for all aircraft.
- A watchlist download that had lost more than a fifth of its aircraft, as one
  that was cut off, replaced the good list without a word. It is refused now,
  and the log says how to accept it.
- A file that could not be closed, such as one on a network share that is gone,
  held up a stop and every Apply for ever. It is left behind after 3 seconds, and
  the log says so. A browser sign-in that is being renewed gets up to 28 seconds, as
  one cut short would have to be made again.
- A language model that could not be reached, or whose certificate was refused,
  used up the daily token limit, so the model steps stayed off until midnight. A
  call that gets no connection is not counted any more.
- A model service or a proxy that took connections and never answered the TLS
  handshake kept each one open for good. It is given up after 10 seconds, like
  every other outside call.
- When you refuse `-llm-signin openrouter` in the browser, the page now says that
  the sign-in was refused and that the program still waits. It said that this was
  not the sign-in that was started.
- A failed model test now also says that the service does not know the model when
  Gemini, Vertex AI or xAI answers so. It showed only the status.
- `LLM.DailyRequestLimit: 0` and `LLM.DailyTokenLimit: 0` meant the default
  limits. They now mean none: no model is asked. The defaults were also raised
  since `v3.0.0-rc.3`: see [UPGRADING.md](UPGRADING.md).
- The first steps in the README and in the Compose example did not make the
  `config` folder. On Linux, Docker then made it for root, the program started on
  an empty config, and the interface refused the first password. Now they make it,
  and the example does not start on Linux while it is missing. The example needs
  Compose 2 or newer. [docs/install.md](install.md#the-compose-example) says what
  to do with a folder that Docker made.
- `docker compose up -d --build` in a clone stopped with "permission denied" once
  the program had written beside its config, and with `sudo` it copied the config
  and the recording into the build cache. The build now leaves out `examples` and
  the program's own files.
- Git did not ignore `config.draft.yaml`, `config.previous.yaml`, the `recording`
  folder, the log and `messages.jsonl` in a clone, so `git add -A` took them. It
  does now.
- Pipeline and Settings pages: a value that could not be saved no longer replaces
  a newer one, and after another tab's Apply a secret typed for a new address is
  no longer saved beside the old one.
- Apply draft waits until what you typed is saved, and stops while a value is
  refused, not valid or waits for its secret. The bar lists such values, and a
  move, a new or a deleted step that waits, as "Not saved yet" and leads to them.
  A value, a check box, a row or a step's YAML that is not saved stays as you left
  it when you leave the step and come back.
- Pipeline page: a step's YAML that could not be saved is kept when you go on in
  the form, with a way back to the saved text, and a value that could not be saved
  is kept when you save the step's YAML. If that YAML changed the same setting, the
  page names the value it gave up. Text you are typing as YAML stays when another
  tab changes the draft.
- Pipeline, Replay and Settings pages: a slow answer no longer puts an older draft
  over a newer one, and a refusal shown under another setting goes away when that
  setting is saved.
- Review changes is drawn again when the draft changes while it is open, so Apply
  and Revert act on what it shows. A Revert, a Restore or a Load the file on disk
  that fails says so, and loading the file keeps the draft within reach.
- A click on a step, a message or the bar is no longer lost when the page draws
  it again at that moment, and an edit of the draft leaves the message you read
  where it is.
- After an Apply that moves steps, the Messages and Replay pages no longer put
  new step names on what was counted or received before it.
- The Replay page says that nothing was stopped when Stop came after the end, also
  on a slow computer.
- With many tabs open, pages said that the program was not answering. A hidden
  tab gives up its connection now, and a page without live updates says so.
- The Settings page shows the program's warnings, such as one that other users of
  the machine can read the config folder. No page showed them.
- A choice with nothing chosen shows "Choose one", not its first choice. Check
  boxes know a value in any case and keep one they have no box for. Lists of
  terms, patterns and phrases keep the spaces at the ends of a line.
- Step titles say "Result inverted" for `InvertResult` and leave out a number
  condition at 0, which is off. Reasons and hints that said something else than
  the program does are corrected: `FromGroundStation`, `FromAircraft` and
  `FreetextTermPresent` set to `false`, `ASSStatus` (it was called "ATS status"),
  the signal levels, `SelectedFields`, the model filter's `Timeout`, the daily
  request limit and Matrix rooms with encryption.
- Pipeline page: a value that waits for a step added in the draft is no longer
  written to another step that got the same number, when the draft was discarded
  elsewhere or the program was started again. A change to a step that is gone is named.
- Pipeline and Settings pages: what you typed in a row of a list, or as a secret, and
  that had to wait (the program was busy, or did not answer) is no longer saved into
  another row or sent to another address when the list or the address was changed
  meanwhile: in another tab, by a saved YAML or by Revert. The page says what was not
  saved, with what you typed unless it is a secret.
- Pipeline and Settings pages: "Apply again" sends the changes in the order you made
  them, also while another change is being saved.
- Pipeline page: when you edit the draft file by hand, two changed steps that use the
  same modules no longer change places on the page.
- Pipeline and Settings pages: in a list such as the zones of a geofence, a value
  that is refused, not valid or not saved yet stays in its row when another row is
  added, moved or deleted. It was lost, or saved into another row.
- Pipeline page: when the program refuses to add, move or delete a step, its reason
  stays on the page also when other changes went out with it.
- Pipeline page: a step's YAML that was kept because it could not be saved has a
  "Save this text" button. The page no longer says that the step was changed since
  when only a save was refused twice.
- Pipeline page: a `Geofence` step without `Mode` shows its number of zones and "Inside
  a zone", as the program takes it. It said that the step had no zones yet.
- Pipeline and Settings pages: the notice that the draft does not pass the program's
  check goes once the draft was changed and passes. Apply draft says that there is
  nothing to apply when your last change made the draft the same as the running
  config, not that the draft was discarded elsewhere.
- Messages page: the empty page follows the sources and does not say "No source is on"
  before it knows. A message that comes while the list is read twice is not lost when
  the second read fails.
- Replay page: a result that could not be read at the end of a run is read again; the
  result before it no longer stays as if it were the new one.
- The seconds of a restart, and "did not come back", are counted with the clock of the
  computer the program runs on. A phone with a wrong clock showed them wrong.
- Pipeline and Settings pages: a step or a list item is not added or moved twice when
  the program's answer was lost and you press Apply again.
- The draft bar shows "Checking draft" at once for every Apply, not only for the first
  one, and shows the jobs of a program that was started again under an open page. An
  Apply of another tab after such a start no longer clears what you typed.
- Pipeline and Settings pages: a refusal always says why. It was lost when you saved a
  step as YAML, or added a digest receiver, for a file that exists, and pressed Cancel.
  The text of such a YAML is kept.
- The light and dark choice works in a browser that blocks storage.
- A page on a slow connection no longer shows an older state of the sources after a
  newer one for a few seconds.
- Settings page: `RetentionDays` can be set while the database is off (it also counts
  for messages kept in memory), and "Allow unredacted public posts" of a digest
  receiver is off while the receiver is not public, as in a step. The hints of
  `DropLabels`, `Tracks`, `MapURL`, the FAA registry and the password length say what
  the program does.
- In the high contrast mode of Windows, a control with two or three choices shows
  which one is chosen.
- Pipeline page: when you leave a box of the form with a press on "Step YAML: Not
  saved yet" in the draft bar, the YAML shows what you just typed in the form. Go back
  to the saved text took that change back.
- Pipeline and Settings pages: when another tab applied the draft, a value, a secret or
  a press on Move, Delete or Revert that was still on its way no longer goes to another
  step. A secret that you are typing stays in its box when another tab saves something
  else, or the page says that it was not saved.
- A received line could name its own database row, with an `id` in its JSON: it
  overwrote a saved message, or ended all saving. The program's own columns are no
  longer read from a line.
- On a full disk, messages that could not be saved kept the number of the next one
  that could: that one was sent several times, and the others were lost without
  being counted. Marking a message as done writes only its marks now.
- `allowAllFiles` in a MariaDB connection string is ignored. With it, the database
  server could ask for any file the program can read. The program never needs it.
- The label of a message that could not be decoded was logged as received, so a
  sender could put terminal commands into a coloured log.
- `strict` in a MariaDB connection string, an option the driver has dropped, ended
  the program with a stack trace. It is an error like any other now.
- A received line may have 64 KiB, where it was 1 MiB: with many long ones
  waiting, the program took gigabytes. A longer line is skipped and logged. See
  [UPGRADING.md](UPGRADING.md).
- A sender could get past the limit on a line's length with carriage returns, and
  fill the memory.
- With the database off, or `:memory:` as its path, the program ended with "out of
  memory" once enough messages had been received, after some days in a 32-bit
  program. The memory now has a limit, and what nothing reads is not kept. See
  [UPGRADING.md](UPGRADING.md).
- A MariaDB server that accepted a connection and said nothing held up the start,
  the sources and a stop for minutes. It has time limits now. See
  [UPGRADING.md](UPGRADING.md).
- With the web server on, a database that could not be opened at the start was
  never tried again, so after a power cut the program could stay up and receive
  nothing. It tries again after 5 seconds, then less often, up to once a minute.
  With `-listen off` it still ends with exit code 1.
- With MySQL 8 and its default settings no message was saved, because it refuses a
  date of all zeroes. A time that is not set is empty in the database now.
- A message that was sent while the database was away or its disk full could not be
  marked as sent, and was sent again at the next start. The mark is tried again
  every 5 seconds, at a stop, and after an Apply that keeps the database.
- The digest read the whole message table, and a start read it four times to look
  for a word that 3.0.0-rc.3 stored. With a large database, saving waited
  meanwhile. The digest reads its days only, and a start looks once.
- Each start of an upgrade that did not finish made another full copy of the
  database, until the disk was full. The first copy is kept, and copies that were
  cut off are deleted. See [UPGRADING.md](UPGRADING.md).
- A database that takes no message, such as one on a full disk, showed in the log
  only. `/healthz` answers 503 after 2 minutes of it, and the counts in the log and
  in `/metrics` (`database_failures_total`) have the messages it did not take.
- On Linux and macOS, `messages.db-wal`, which holds the newest messages, could be
  read by other users of the machine. It has the permissions of the database now.
- A fault of the program while it read a line, or during a delayed send, ended it.
  If the message had been saved, that happened again at every start. The message is
  skipped, and the log says where the fault was.
- Lines that could not be read, and senders that connect to a listening port, each
  wrote a line to the log, so a decoder with the wrong output or a stranger could
  fill the disk. The log has the first of each source at once, and then one a
  minute at most, with the count.
- With `Intake.WaitForLongestSeconds`, any number of blocks could wait in memory. At
  most 1,000 do; past that the oldest goes on early. The text of
  `MessageQueueSize` names the memory a waiting message really takes, about 10 KB.
- With `udp-listen`, messages were lost without a word while the database was busy.
  About 4,000 datagrams wait now, and any past that are counted as dropped, with a
  warning. The log also says when Linux holds less of a burst than was asked for,
  and which setting changes that.
- A `tcp-listen` or `udp-listen` source whose port another program had showed in
  the log and on the Status page only. `/healthz` answers 503 after 2 minutes of it.
- The counts since the start are logged once more at a stop, with what was dropped
  because a save had not ended by then.
- A login with the old password that was sent while the password was being
  changed kept its session after the change.
- A request whose body never came was held for ever. The web server now gives a
  request 10 seconds to arrive.
- Strangers who guessed passwords could keep the owner out for as long as they
  went on, and behind Docker or a proxy five wrong guesses were enough. A
  browser that has logged in before now has tries of its own. See
  [SECURITY.md](SECURITY.md).
- The guide gave `127.0.0.1` as the address of a reverse proxy or tunnel on the
  same machine, which is wrong when the program runs in Docker. The log now
  names a proxy that is not trusted. See
  [install.md](install.md#a-proxy-and-docker).
- Behind a proxy that rewrites the `Host` header, the setup and the login were
  refused with 403 and nothing said why. The page now says what to change in
  the proxy.
- `-reset-password` run by another account than the program's, such as an
  administrator for a service or root on Linux, left an `auth.json` the program
  could not read. The file now keeps its owner, mode or access list. On Windows
  that also holds for the `config.yaml` that Apply writes.
- One message with a far-off time, such as milliseconds where a decoder should
  give seconds, emptied the Messages page for a while and made a replay over it
  fail. Such a time now counts as unknown.
- A worker that did not stop in time went on with the old settings after an
  Apply said it was done: it could send to a receiver that was gone, or send a
  message a second time. It now ends with the step it is in, and the page says
  that some work did not stop.
- `/api/tracks` could answer with an error while a config was applied. It now
  says that nothing is running, as the other routes do. The reply to a
  connection test of a model is no longer logged with `LogPrompts`: the
  messages' requests and replies are.
- Restore wrote over the only copy of the config it was to bring back before
  that config was in place, so a full disk or a crash could lose it. Both files
  are now written in full before either is replaced. If `config.previous.yaml`
  cannot be put back after a failure, the page says so.
- With `config.yaml` gone while the program runs, Apply and Restore kept an
  empty file as the previous config, and a Reload or `SIGHUP` stopped the
  pipeline and said it was done. Apply and Restore now keep the config that
  runs, and a Reload is refused and the run goes on. The log now says why a
  Reload or `SIGHUP` was refused.
- Two Applies in a row that did not start left the last working config in no
  file. `config.previous.yaml` is now left alone when the config being replaced
  is one that Apply put there and that never ran. The program remembers this
  until it restarts, so use Restore previous before a restart.
- With the database off, an Apply, Restore or Reload dropped the messages that
  waited for their turn and did not say so. It now asks first, as for delayed
  sends, and says how many were dropped.
- Anyone who could reach the setup page could keep the owner from setting a
  password, by sending wrong setup codes. Wrong codes are no longer limited: a
  code has 80 random bits and is new at every start.
- The page says after a password change what it does not end: the metrics
  token, the trusted proxies, the allowed host names and the config.
- The Messages list kept and sent whole texts and fields, up to about 1 MB each
  from a feed that sends such lines. It keeps 8,192 characters of a text and
  256 of each other field. What is sent to receivers is not cut.
- The last position tar1090 knew of an aircraft, which can be 14 days old, was
  used as where it is now, for the distance, `Geofence`, the tracks and the map,
  and kept `ADSBProviders` from asking the next service. One older than 5 minutes
  is left out. See [UPGRADING.md](UPGRADING.md).
- A position that a message gives with a time more than 5 minutes before it was
  received was used as where the aircraft is now, before a fresh ADS-B position.
  Such a message no longer has the `Decoded...` position fields; the position
  stays in `TranslatedText`, with its time. See [UPGRADING.md](UPGRADING.md).
- Positions after `/DT` in H1 messages were 6 to 28 nautical miles off: their
  minutes were read as thousandths of a degree. The same digits after `POS`
  without a slash on label 80 are now read as minutes too.
- An altitude left blank in a message was shown as 0 feet. It is left out, as is
  every altitude of exactly 0 from the Airframes decoder. See
  [UPGRADING.md](UPGRADING.md).
- Position reports on label 16 (`AUTPOS`) gave a flight level that is none in
  their words, and no `WindDirectionDegrees` and `WindSpeedKnots`. They now give
  the wind.
- A position on label 80 in decimal degrees was read wrong when a degree under 10
  was padded with a space, or only two decimals were given.
- The last block of a message that the decoder could not join passed as a whole
  message when the feed gives no block status, as with VDLM2 through
  acars_router. It is now marked partial, and `DropOutOfSequence` drops it.
- The blocks of a long message from acarsdec without libacars passed as whole
  messages. Its mark that more blocks follow is now read, so they are partial.
- A block the decoder could not read was kept as an empty message. A message with
  neither a label nor a text is now dropped.
- The gate and wheel times of H1 flight summaries, which come with the day of the
  month, were not in the fields, and `TranslatedText` gave them as
  `YYYY-MM-12T10:35:00`. It now says "day 12, 10:35". An `ETA` with a day is
  filled in too.
- `MapURL` drew a position that a ground station's message gave as the aircraft's.
  The map now goes by the same position as `Geofence` and the tracks.
- `TranslatedText` still gave an outside air temperature that cannot be, and the
  fields had no limit for some altitudes. Both are now left out of both.
- A message that begins with its message number and flight was read without the
  corrections for wrong positions and altitudes. It gets them now.
- `TranslatedText` gave the date of an aircraft with a wrong clock, such as the
  year 2090. A date more than a year from when the message came is left out.
- A cooldown that ended just while a message was checked let it go on without
  asking the language model.
- A `Geofence` polygon that goes round a pole matched the opposite of what was
  meant. It is refused, as are times of more than 2,147,483,647 seconds, which
  made `MaxAgeSeconds` drop every message. See [UPGRADING.md](UPGRADING.md).
- With two IATA codes in `Codes` for one airline, `FlightNumberIATA` changed from
  message to message. The airline's own code is used, or else the first by letter.
- Discord showed `WatchlistAnnotator.Link` as a link with no text, which cannot be
  seen. A `Watchlist` whose list could not be loaded logged a warning for every
  message, and now logs one for each try.
- A ChatGPT reply that ran out of time in the middle of an event was reported as one
  that is not JSON.
- SQLite's `messages.db-wal` kept the largest size it ever had until the program
  stopped. It goes back to 64 MB. Work on a large database that can take minutes
  is now logged before it begins.
- On Windows, the first message after a quiet spell could be lost with MariaDB.
- A position dated far ahead, by a decoder with a wrong clock, led the tracks list
  for good. It gets the time it came.
- On Windows, a `config.yaml` that another program had open for a moment made Apply
  fail. The program tries again for half a second.
- An Apply or a draft that cannot be written says why, on the page and in the log.
  Files that a crash left of a write are deleted at the next start, but not one
  that may be the only copy of a config that a Restore was to bring back.
- The page did not say that `config.draft.yaml` was changed on disk when another
  request had read it first.
- Setting `TrustedProxies` ended the session of the person who applied it. An
  address could not be taken off the allowed host names from a page at that address.
- The warning that other users of the computer can read the config folder is in the
  log too.
- What goes wrong in the web server itself, such as a panic in a route, is in the
  program's log and in its form.
- A lookup that met an error but still added fields, such as `ADSBProviders` when
  the first service is down, was left out of the recording. A replay then lacked
  the aircraft's fields.
- A replay and the preview of a draft did not have the old names of the fields an
  annotator adds, such as `Tar1090Annotator.GsFIXME`. A condition on one filtered
  what the live run let through.
- A replay could not check `LLMProcessedNumberAbove` and `LLMProcessedNumberBelow`
  and said that the recording held nothing for them. It now checks them.
- `MaxAgeSeconds` stopped nothing in a replay or in the preview of a draft, and
  nothing said so. The preview now checks it by the time a line was received. A
  replay shows it as not checked, because the recording does not hold that time.
- With `Intake.WaitForLongestSeconds`, `-replay` held blocks by the clock of the
  computer that reads the file, and a replay in the interface stopped its clock at
  one line dated ahead. Copies of a block that were hours apart counted as one
  message. Both now go by the time that passed between the lines, and the preview
  of a draft by when each line was received.
- With the public kill switch on, the Messages page marked every message to a
  public receiver "Newly sent" while there was a draft. So it did a message that a
  `Forward` receiver had left out.
- The preview of a draft showed a message that the draft drops at intake as "Not
  previewed". It now shows that the message would no longer be sent. The Messages
  page says when the preview was made, because later messages are not in it.
- When the `recording` folder was deleted or moved while a recording was on, the
  lines went to a file without a name, up to 8 MiB of them, and the status counted
  them. The folder was then made again with mode `0750`. The program now starts a
  new recording within seconds, in a folder with mode `0700`, and counts only what
  is there. When an older recording is put back while the program runs, the new
  lines get numbers after its last one.
- One old file of the recording that could not be deleted, such as one a virus
  scanner had open, stopped all deleting and gave a warning for every line, while
  the recording grew past `Recording.KeepMegabytes`. The next oldest now goes
  instead, there is one warning, and when nothing can be deleted the recording
  pauses and the page says why.
- With a recording kept, every start read all of it before it connected to a
  source, up to 2,000 MB, which can take long on a slow disk. The number of lines of
  a closed file is now kept beside it, and a start reads the newest file only. The
  first start with this version still reads all of an older recording.
- When the disk was full while the fields of a message were recorded, the lines after
  it could replay with the wrong source and tag.
- A message that an Apply or a stop cut short in its last step was counted as
  finished, and its position could go into the database of the next run.
- A secret from a `file:PATH` that a Windows program wrote with a byte order mark,
  as PowerShell 5.1 does for `-Encoding utf8`, kept the mark, so the service refused
  the key. The mark is now left out.
- A top-level `x-` key, where the guide says to keep an anchor, was reported as "is
  not a setting and is ignored", and an editor that uses `schema.json` marked it as
  an error. Both now allow it.
- `-profile-port 0` did not turn the profiler off when
  `ACARS_PROCESSOR_PROFILE_PORT` or `ProfilingPort` set a port, and neither did a
  variable of `0` over the file. The first of the three that is set now decides,
  also when it is 0.
- The check of a config fills the template of a webhook to see whether it needs
  `json`. A template of a few bytes, such as a `range` over a large number or
  templates that call each other, could keep that from ending or fill the memory.
  A template that uses `template`, `block` or a `range` over anything but `.`, or
  that handles more than 1 MB of text, is now not checked, and gets no warning.
- A built-in filter whose settings cannot do what they say gets a warning: a
  distance, signal level or model number whose `Above` and `Below` exclude each
  other, so that every message with a value is dropped, and an empty entry in
  `Labels`, `RequireAllTerms`, `RequireTerms`, `RequireAllRegexMatches` or
  `RequireRegexMatches`.
- A stop could log "sending DISCONNECT" as failed for an MQTT broker that had read
  it and closed the connection at once.
- A label 44 message with a blank date or fuel said "Month of Year: 0", "Day of
  Month: 0" and "Fuel Remaining: 0", or "NaN". Those lines are left out. A fuel of 0
  that is written as one stays.

### Removed

- The `mattn/go-sqlite3` and `gorm.io/driver/sqlite` dependencies.
- The unused `github.com/avast/retry-go` dependency.
- The `build.yaml` workflow and the `wangyoucao577/go-release-action` action.
