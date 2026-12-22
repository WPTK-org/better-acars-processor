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
| [adsbdb](https://www.adsbdb.com/) | `ADSBdb` | See below | adsbdb |
| [planespotters.net](https://www.planespotters.net/photo/api) | Photo links | Its photo API terms | The photographer and planespotters.net |

The program sends at most one request a second to each of adsb.lol,
airplanes.live and adsb.fi, and two to adsbdb. The count against a daily limit
is kept in memory, so it starts again at nothing when the program restarts. A
service that fails or does not answer in time is left alone for a minute.

The `ADSBProvidersAnnotator.Credit` and `ADSBdbAnnotator.Credit` fields hold the
credit of the answer in hand. If you publish it, include that field.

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
