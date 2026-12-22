# Third-party data and services

What this program is built with or can ask, under which terms, and the credit
due. Terms were read in December 2026 and can change: check them before relying
on them.

## Built into the program

### Virtual Radar Server standing data

- Used for: the `Airline` annotator, and the callsigns `ADSBdb` asks for
- Files: `data/vrs/airlines.csv`, from `airlines/schema-01/` at commit
  [`524a76d99488e018f88fde02ae3d1f05112d3192`](https://github.com/vradarserver/standing-data/tree/524a76d99488e018f88fde02ae3d1f05112d3192)
- Licence: [CC0 1.0](data/vrs/LICENSE)
- Credit: [vradarserver/standing-data](https://github.com/vradarserver/standing-data)
  and its contributors

To update it, copy the same files from a newer commit and change the commit
above.

### OurAirports

- Used for: the `Airports` annotator
- File: `data/ourairports/airports.csv`, from `airports.csv` of
  [`davidmegginson/ourairports-data`](https://github.com/davidmegginson/ourairports-data/tree/94e1aa5ecf4c882269de48952bcabd4f00deee78)
  at commit `94e1aa5ecf4c882269de48952bcabd4f00deee78` (22 December 2026)
- Kept: open large, medium and small airports with an ICAO or IATA code, and
  only the columns the program reads
- Licence: public domain. <https://ourairports.com/data/> says: "All data is
  released to the Public Domain, and comes with no guarantee of accuracy or
  fitness for use."
- Credit (not required): [OurAirports](https://ourairports.com/)

To update it, download `airports.csv` from
<https://davidmegginson.github.io/ourairports-data/airports.csv>, run
`go run data/ourairports/trim.go airports.csv data/ourairports/airports.csv`
and change the commit above.

## Downloaded while running

These are not part of the program or its source. Each is downloaded only if you
turn its annotator on, into `ReferenceDataDirectory` on your own machine.

### tar1090-db / Mictronics aircraft database

- Used for: the `AircraftDB` annotator
- File: <https://raw.githubusercontent.com/wiedehopf/tar1090-db/csv/aircraft.csv.gz>
- Licence: **none is stated.** [wiedehopf/tar1090-db](https://github.com/wiedehopf/tar1090-db)
  has no licence file and says it uses the database maintained by Mictronics.
  The page it links, <https://www.mictronics.de/aircraft-database/>, could not
  be read (HTTP 404, December 2026), and the licence of
  [Mictronics/readsb-protobuf](https://github.com/Mictronics/readsb-protobuf)
  covers its program code and says nothing about the data. So it is not shipped
- Credit: [Mictronics](https://www.mictronics.de/) and
  [wiedehopf](https://github.com/wiedehopf/tar1090-db)
- Memory: about 30 MB (40 MB with `IncludeOwner`), and about 100 MB while it is
  read, on a file of 600,000 aircraft (December 2026). A refresh reads the new
  one while the old is in use

### FAA releasable aircraft database

- Used for: the `FAA` annotator
- File: <https://registry.faa.gov/database/ReleasableAircraft.zip>, from the
  FAA's
  [download page](https://www.faa.gov/licenses_certificates/aircraft_certification/aircraft_registry/releasable_aircraft_download)
- Terms: the download page states **no licence and no terms of use** (read
  December 2026). Works of the US government are generally not under copyright
  there, but the file holds names and addresses of private people. The page says
  owners can ask to have them withheld from public display. So it is not shipped
- What is read: registration, ICAO address, make and model, year and kind of
  aircraft. The owner's name and state only with `IncludeOwner`. Street
  addresses are never read
- Credit: Federal Aviation Administration
- The FAA's server refused the program's download (HTTP 403, December 2026,
  from Windows and from a Linux container), and a command line download too.
  Download the file in a browser and name it in `File`
- Memory: the data takes about 25 MB (35 MB with `IncludeOwner`). Loading it
  made the program some 65 MB larger (80 with `IncludeOwner`), measured on the
  December 2026 file. A refresh reads the new one while the old is in use

## Services asked while running

Each is used only if you configure it. The tail code, ICAO address or callsign
of a message is sent to it. Answers are kept in memory only, for a short time.
Whatever you publish from them is under their terms.

| Service | Used by | Terms and limits | Credit |
| --- | --- | --- | --- |
| Your own [tar1090](https://github.com/wiedehopf/tar1090) | `Tar1090`, `ADSBProviders` | Your receiver | None |
| [ADS-B Exchange](https://www.adsbexchange.com/) | `ADSB` | Your API subscription's terms | ADS-B Exchange |
| [adsb.lol](https://www.adsb.lol/docs/open-data/api/) | `ADSBProviders` | Data under [ODbL 1.0](https://opendatacommons.org/licenses/odbl/1-0/). 500 requests a day without a key, 7,200 with a feeder's | adsb.lol |
| [airplanes.live](https://airplanes.live/) | `ADSBProviders` | Its terms could not be read. Others report non-commercial use, one request a second, and since 2026 answers only to people who feed it | airplanes.live |
| [adsb.fi](https://github.com/adsbfi/opendata) | `ADSBProviders` | Personal, non-commercial use only; one request a second; cite adsb.fi with a link | [adsb.fi](https://adsb.fi) |
| [Airframes API](https://docs.airframes.io/api) | `Airframes` | See below. Paced from the limits its replies report. The ICAO address or tail code is sent, with your key | See below |
| [aviationweather.gov](https://aviationweather.gov/data/api/) | `Weather` | US National Weather Service data. At most 100 requests a minute. An airport code is sent | NOAA / NWS Aviation Weather Center |
| [adsbdb](https://www.adsbdb.com/) | `ADSBdb` | See below | adsbdb |
| [planespotters.net](https://www.planespotters.net/photo/api) | Photo links | Its photo API terms | The photographer and planespotters.net |

The program sends at most one request a second to each of adsb.lol,
airplanes.live and adsb.fi, and two to adsbdb. The count against a daily limit
is kept in memory, so it starts again at nothing when the program restarts. A
service that fails or does not answer in time is left alone for a minute.

The `ADSBProvidersAnnotator.Credit` and `ADSBdbAnnotator.Credit` fields hold the
credit of the answer in hand. If you publish it, include that field.

The `WeatherAnnotator` fields name an airport. When `WeatherAnnotator.Source`
is `ADSBdb route`, that airport is adsbdb's route data, below. The program does
not take the airport from a route while any receiver is marked `Public`.

### Airframes API

[Data licensing](https://docs.airframes.io/api/licensing) (read December 2026)
asks for the credit "Data provided by Airframes.io and its community of
feeders." with a link to <https://airframes.io> appreciated, says "Bulk
redistribution, resale, or commercial use beyond your access tier requires prior
arrangement", forbids trying to identify people from station or message data,
and says the terms are still being written. The `AirframesAnnotator.Credit`
field holds the credit line: show it wherever you show the rest. Unless
`AllowPublicRepost` is set, no `AirframesAnnotator` field is sent to a receiver
marked `Public`, and the flight, its airline, origin and destination are not
sent to one even then. Only the aircraft, flight, airline and route are read from the
replies, none of the station or user data.

### Not used

The OpenSky Network's
[terms of use](https://opensky-network.org/about/terms-of-use) (read December
2026) require a written licence for any operational use of its API, so there is
no OpenSky annotator.

### adsbdb routes

adsbdb's [README](https://github.com/mrjackwills/adsbdb) says its flight route
data is the work of David Taylor, Edinburgh, and Jim Mason, Glasgow, and may
not be copied, published, or incorporated into other databases without David J
Taylor's permission.

The program removes the `ADSBdbAnnotator.Route` fields from what it sends to a
receiver marked `Public: true`, and no setting changes that. The rest is up to
you, unless you have that permission:

- Mark every receiver that anyone can read `Public: true`. One that is not marked
  is sent the routes.
- Do not send the routes to a database or a service that stores messages. Keep
  them from a receiver with the annotator's `SelectedFields`, which applies to
  every receiver after it, or with a template that does not name them.
- The web page and `/events` of `HTTPServer` show the routes, so do not open
  them to others.

## Datasets downloaded while running

### plane-alert-db

- Used for: the `Watchlist` annotator, only if you set it up
- From: [sdr-enthusiasts/plane-alert-db](https://github.com/sdr-enthusiasts/plane-alert-db),
  file `plane-alert-db.csv`. It is not part of this program: you give its
  address in `Watchlist.URL` or a copy in `Watchlist.Path`.
- Licence: the database is under the
  [Open Database License (ODbL) 1.0](https://opendatacommons.org/licenses/odbl/1-0/),
  its contents under the
  [Database Contents License (DbCL) 1.0](https://opendatacommons.org/licenses/dbcl/1-0/)
- Credit: the plane-alert-db contributors and sdr-enthusiasts

The `WatchlistAnnotator.Credit` field holds the credit of a hit. If you publish
anything from the list, include it.

## Services messages are sent to

Each is used only when you configure it, under its own terms.

### Apprise

The `Apprise` receiver sends to an [Apprise API](https://github.com/caronc/apprise-api)
server that you run, which passes messages on to the services
[Apprise](https://github.com/caronc/apprise) supports.

### Telegram

The `Telegram` receiver posts through the
[Telegram Bot API](https://core.telegram.org/bots/api) with a bot of yours,
under [Telegram's bot terms](https://telegram.org/tos/bot-developers).

### Bluesky

The `Bluesky` receiver posts to [Bluesky](https://bsky.social), or another
server of the [AT Protocol](https://atproto.com), with an account of yours and
under that service's terms.

### Matrix

The `Matrix` receiver posts through the
[Client-Server API](https://spec.matrix.org/latest/client-server-api/) of the
homeserver you name, under that server's terms.

### Airframes

[Airframes](https://airframes.io) collects ACARS and VDL messages that
volunteers receive. The `Forward` receiver can feed it, or any other service
that takes decoder JSON over TCP or UDP. Its documentation for feeders is at
<https://docs.airframes.io/>. Feeding it needs your own station ident.

## Links

Messages can link to FlightAware, ACARS Drama, Google Translate, the
ADS-B Exchange map, OpenStreetMap, Google Maps and your tar1090. A link sends
nothing until someone opens it.
