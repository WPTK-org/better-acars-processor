# better-acars-processor

A daemon that processes steps you configure. Sources like ACARS or VDLM2 add
messages, while Annotators like ADS-B Exchange and tar1090 add fields to those
messages after calculating or making an external call. Filters stop the message
from being processed further and Receivers are external things better-acars-processor
sends messages to.

You can use any combination of a Filter, Receiver (labeled as Send in your
config), or Annotator in a step. Annotators will add fields, Filters will
prevent messages from reaching further steps and Receivers will take the
resulting message and Send it somewhere external to better-acars-processor. See
[Filters](#available-filters), [Annotators](#available-annotators), and
[Receivers](#available-receivers) for more information on what's available. You
can also use `SelectedFields` at the top level in any step to limit what
fields are provided to subsequent steps, and you may also have a separate Filter
step with only `SelectedFields` if you wish with remove fields between other
steps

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

- Renamed: the program is `better-acars-processor`, the container image is
  `ghcr.io/wptk-org/better-acars-processor` and the Go module is
  `github.com/WPTK-org/better-acars-processor/v3`. See
  [UPGRADING.md](UPGRADING.md).
- `better-acars-processor -version` prints the version, commit and build date.
- Releases are built only from `v*` tags on commits in `main`. Binaries for Linux (amd64, arm64),
  Windows (amd64) and macOS (arm64) are attached to a GitHub release with
  SHA-256 checksums, and the container image is tagged with the version. Nothing
  is published from the main branch, and beta releases never move `latest`.
- Every change runs build, `go vet`, tests, lint, a check that the generated
  files are current, a dependency licence check, a workflow lint and a container
  image build.
- `schema.json` is readable (indented) and has an `$id`. Generating it with
  `-s` finishes in one run and makes no network calls.
- ACARS and VDLM2 sources connect to IPv6 addresses correctly.
- The SQLite and MySQL database drivers are newer, and an unused dependency was
  removed.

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

# Sizing

The defaults suit one station. If the log shows that the queue is full, or the
counts logged every 10 minutes show `queued` growing:

- Put the cheap filters (`HasText`, `Labels`, `DuplicateWindowSeconds`) before
  any annotator step, so that fewer messages cause a lookup.
- Raise `ACARSHub.MaxConcurrentRequests` (1 when unset) to process several
  messages at once. They can then finish out of order.
- `MessageQueueSize` (1000 when unset) is how many wait in memory. When it is
  full, messages are dropped, unless the database is enabled: then they are
  saved and processed later.

Receivers with rate limits, such as Discord, set their own pace whatever these
are.

# Docker Compose

[examples/docker-compose.yml](examples/docker-compose.yml) runs acars_router,
tar1090 and better-acars-processor together. In `examples/`, copy
`.env.example` to `.env`, fill it in and run `docker compose up -d`. Its config
is [examples/config.yaml](examples/config.yaml), and the database is kept in a
volume.

# General Configuration

By default, it loads config from [config.yaml](config.yaml) and there is a
well-documented schema to help you fill it out as well as a file with all
possible options and helpful comments at
[config_all_options.yaml](config_all_options.yaml).

You can use your own environment variables (ex: `${apikey}`) in the config and
they will be substituted from the environment before the app starts.

> [!NOTE]
>
> It's highly recommended to quote your string values to lower the chance of
> confusing errors in case substitution fails. Unquoted values will be typed by
> YAML implicitly, example `VALUE=1` in a line `SomeValue: ${VALUE}` will
> evaluate to `SomeValue: 1` which will be interpreted as an integer, not a
> string.

## Available Fields

See [default_fields.md](default_fields.md) for a list of all fields available
from all Sources (eg. ACARS/VDLM2) and Annotators. These are the only modules
that produce fields.

## Available Filters

- Builtin: Filter on aspects of the message such as if an emergency was
  specified or if the message has additional message text.

### A Note on Filters

Filters fail **CLOSED** by default which means if they fail (only when something
goes wrong, not if the message doesn't pass the filter), **by default they do
not filter the message**. This could overwhelm subsequent steps. Use
`FilterOnFailure` to change this behavior.

You may also add `Invert: true` to any filter to have the logic inverted. For
example, a filter that has `DictionaryPhraseLengthMinimum: 4` and `Invert: true`
would only forward messages that **do not** have 4 sequential dictionary words
in it.

## Available Annotators

- ADS-B Exchange: Adds geolocation information for the transmitter of the
  message and optionally calculates distance to a configurable geolocation.

- Tar1090: Adds information from a tar1090 instance including location. It's
  advised to use one running in the same geographical location as the
  ACARS/VDLM2 receiver so it's more likely location information will be
  available for any given aircraft.

## Available Receivers

- New Relic: Sends custom events to New Relic.

- Discord: Calls a Discord webhook to post messages in a channel.

- Custom Webhook: Calls a webhook however you want. See
  [templating](#templating-for-receivers), and
  [the recipes](docs/webhook-recipes.md) for ntfy, Pushover, Loki, InfluxDB and
  OpenSearch.

#### Templating for Receivers

Discord, Mastodon and Webhook receivers support templating, which means you
provide a string with some value references and they'll replace those references
with the information from your messages.

Refer to [this page](https://pkg.go.dev/text/template#section-documentation) for
what you can do with Go templating. For example, for Mastodon you could set
`PostGoTemplate` like this:

```
  PostGoTemplate: |
    Tail: {{ index . "ACARSProcessor.TailCode" }}
    Step: {{ index . ".ACARSProcessor.StepNumber" }}
```

Make sure to annotate before this step and select all of the fields you want to
use in previous steps, otherwise the value will be `<no value>` when it's sent
off, **and there is no checking that the values are present before calling the
receiver**.

> [!NOTE]
>
> If you're familiar with Go templating ("text/template"), you'll know that
> `{{ .value }}` notation is possible and cleaner however since the fields
> always have periods in them, the parser will not correctly insert the values
> when used this way since it assumes periods means accessing a struct of the
> field, which is not how APMessages are structured (`map[string]any`)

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
- ADS-B Exchange
- Discord
- New Relic