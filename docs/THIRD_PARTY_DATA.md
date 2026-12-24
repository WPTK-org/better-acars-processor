# Third-party data and services

What this program is built with or can ask, under which terms, and the credit
due. Terms were read in December 2026 and can change: check them before relying
on them.

## Built into the program

### Virtual Radar Server standing data

- Used for: the `Airline` annotator, and the callsigns `ADSBdb` asks for
- Files: `data/vrs/airlines.csv`, from `airlines/schema-01/` at commit
  [`524a76d99488e018f88fde02ae3d1f05112d3192`](https://github.com/vradarserver/standing-data/tree/524a76d99488e018f88fde02ae3d1f05112d3192)
- Licence: [CC0 1.0](../data/vrs/LICENSE)
- Credit: [vradarserver/standing-data](https://github.com/vradarserver/standing-data)
  and its contributors

To update it, copy the same files from a newer commit and change the commit
above.

### Atkinson Hyperlegible fonts

The web interface uses Atkinson Hyperlegible Next and Atkinson Hyperlegible Mono,
so no page loads a font from another site.

- Files: `web/assets/fonts/`, the Latin and Latin Extended subsets as Google
  Fonts serves them
- Licence: [SIL Open Font License 1.1](../web/assets/fonts/OFL-Atkinson-Hyperlegible-Next.txt),
  with the [Mono text](../web/assets/fonts/OFL-Atkinson-Hyperlegible-Mono.txt)
  beside it
- Credit: Copyright 2020-2024 The Atkinson Hyperlegible Next Project Authors
  ([googlefonts/atkinson-hyperlegible-next](https://github.com/googlefonts/atkinson-hyperlegible-next)
  and [the Mono project](https://github.com/googlefonts/atkinson-hyperlegible-next-mono))

### Airframes decoder, pako and the libacars tables

The `Translation` and `TranslatedText` fields come from
[@airframes/acars-decoder](https://github.com/airframesio/acars-decoder-typescript)
1.22.0 (MIT, Copyright (c) 2026 Airframes contributors), bundled with
[pako](https://github.com/nodeca/pako) 2.2.0 (MIT, Copyright (C) 2014-2017 by
Vitaly Puzrin and Andrei Tuputcyn; its zlib part under the zlib licence) into
`decoder/bundle.js`. The decoder's CPDLC tables were generated from
[libacars](https://github.com/szpajder/libacars) (MIT, (c) 2018-2023 Tomasz
Lemiech). `cd decoder && npm ci && npm run build` makes the bundle again.

The MIT licence of those, under the copyright lines above:

```text
Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

pako's zlib part:

```text
(C) 1995-2013 Jean-loup Gailly and Mark Adler
(C) 2014-2017 Vitaly Puzrin and Andrey Tupitsin

This software is provided 'as-is', without any express or implied
warranty. In no event will the authors be held liable for any damages
arising from the use of this software.

Permission is granted to anyone to use this software for any purpose,
including commercial applications, and to alter it and redistribute it
freely, subject to the following restrictions:

1. The origin of this software must not be misrepresented; you must not
  claim that you wrote the original software. If you use this software
  in a product, an acknowledgment in the product documentation would be
  appreciated but is not required.
2. Altered source versions must be plainly marked as such, and must not be
  misrepresented as being the original software.
3. This notice may not be removed or altered from any source distribution.
```

### Sobek and what it brings

The decoder is run by [sobek](https://github.com/grafana/sobek), a JavaScript
engine in Go, under the MIT licence:

```text
Copyright (c) 2016 Dmitry Panov

Copyright (c) 2012 Robert Krimen

Permission is hereby granted, free of charge, to any person obtaining a copy of this software and associated
documentation files (the "Software"), to deal in the Software without restriction, including without limitation
the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies of the Software, and to
permit persons to whom the Software is furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE
WARRANTIES OF MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR
COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR
OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
```

Its `ftoa` package, which formats numbers, carries this notice:

```text
Copyright (C) 1998, 1999 by Lucent Technologies
All Rights Reserved

Permission to use, copy, modify, and distribute this software and
its documentation for any purpose and without fee is hereby
granted, provided that the above copyright notice appear in all
copies and that both that the copyright notice and this
permission notice and warranty disclaimer appear in supporting
documentation, and that the name of Lucent or any of its entities
not be used in advertising or publicity pertaining to
distribution of the software without specific, written prior
permission.

LUCENT DISCLAIMS ALL WARRANTIES WITH REGARD TO THIS SOFTWARE,
INCLUDING ALL IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS.
IN NO EVENT SHALL LUCENT OR ANY OF ITS ENTITIES BE LIABLE FOR ANY
SPECIAL, INDIRECT OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER
IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION,
ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF
THIS SOFTWARE.
```

It depends on:

- [regexp2](https://github.com/dlclark/regexp2) (MIT, Copyright (c) Doug Clark),
  parts of which were ported from .NET's
  [corefx](https://github.com/dotnet/corefx) (MIT)
- [pprof](https://github.com/google/pprof), its profile format
  ([Apache 2.0](https://github.com/google/pprof/blob/main/LICENSE), Google)
- [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) (BSD-3-Clause,
  Copyright 2009 The Go Authors)
- [sourcemap](https://github.com/go-sourcemap/sourcemap), under this licence:

```text
Copyright (c) 2016 The github.com/go-sourcemap/sourcemap Contributors.
All rights reserved.

Redistribution and use in source and binary forms, with or without
modification, are permitted provided that the following conditions are
met:

   * Redistributions of source code must retain the above copyright
notice, this list of conditions and the following disclaimer.
   * Redistributions in binary form must reproduce the above
copyright notice, this list of conditions and the following disclaimer
in the documentation and/or other materials provided with the
distribution.

THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS AND CONTRIBUTORS
"AS IS" AND ANY EXPRESS OR IMPLIED WARRANTIES, INCLUDING, BUT NOT
LIMITED TO, THE IMPLIED WARRANTIES OF MERCHANTABILITY AND FITNESS FOR
A PARTICULAR PURPOSE ARE DISCLAIMED. IN NO EVENT SHALL THE COPYRIGHT
OWNER OR CONTRIBUTORS BE LIABLE FOR ANY DIRECT, INDIRECT, INCIDENTAL,
SPECIAL, EXEMPLARY, OR CONSEQUENTIAL DAMAGES (INCLUDING, BUT NOT
LIMITED TO, PROCUREMENT OF SUBSTITUTE GOODS OR SERVICES; LOSS OF USE,
DATA, OR PROFITS; OR BUSINESS INTERRUPTION) HOWEVER CAUSED AND ON ANY
THEORY OF LIABILITY, WHETHER IN CONTRACT, STRICT LIABILITY, OR TORT
(INCLUDING NEGLIGENCE OR OTHERWISE) ARISING IN ANY WAY OUT OF THE USE
OF THIS SOFTWARE, EVEN IF ADVISED OF THE POSSIBILITY OF SUCH DAMAGE.
```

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

Each is used only if you configure it, except planespotters.net. The tail code,
ICAO address or callsign of a message is sent to it. Answers are kept in memory
only, for a short time. Whatever you publish from them is under their terms.

planespotters.net is asked for a photo of the aircraft whenever a message goes to
a receiver, that is, after the filters. It is sent the ICAO address, and its tail
code if the message has no address, or there is no photo for that address. A photo
is remembered for a day, and that there is none for an hour. A message that was redacted is not looked up. To ask for no
photos at all, set `ACARSProcessorSettings.PhotoLookup` to `false`.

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
credit of the answer in hand. If you publish it, include that field. The same
goes for a photo and `ACARSProcessor.ImageCredit`.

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
marked `Public`, and the flight, its airline, origin, destination and CPDLC
instruction are not sent to one even then. For a CPDLC reply from an aircraft,
its ICAO address is also sent to ask for that aircraft's CPDLC messages of the
last hour, to find the ground instruction the reply answers. That instruction
may hold a route clearance, and it is in neither `/api/messages` nor `/api/events`.
Only the aircraft, flight, airline, route and CPDLC messages are read from the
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
receiver marked `Public: true`, and from the `/api/messages` and `/api/events`
routes of `HTTPServer`, and no setting changes that. The rest is up to
you, unless you have that permission:

- Mark every receiver that anyone can read `Public: true`. One that is not marked
  is sent the routes.
- Do not send the routes to a database or a service that stores messages. Keep
  them from a receiver with the annotator's `SelectedFields`, which applies to
  every receiver after it, or with a template that does not name them.
- With no receiver marked `Public`, `Weather` can name the route's destination
  in its `WeatherAnnotator` fields. `/api/messages` and `/api/events` leave those
  fields out when `WeatherAnnotator.Source` is `ADSBdb route`. If a
  `SelectedFields` removes `Source` and `ADSBdb` is on, they leave out all
  weather, as it cannot be told where the airport came from.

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
