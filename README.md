# better-acars-processor

Airplanes send short text messages to the ground, and if you have your own radio
receiver you can catch them. A lot of it is machines talking to machines.
better-acars-processor picks out the ones you care about and sends them
somewhere you'll see them, like a Discord channel, with the plane's distance from
you if you want it. It runs in Docker or as a single program.

[![ci](https://github.com/WPTK-org/better-acars-processor/actions/workflows/ci.yaml/badge.svg)](https://github.com/WPTK-org/better-acars-processor/actions/workflows/ci.yaml) [![License: GPL v3](https://img.shields.io/badge/license-GPLv3-blue.svg)](LICENSE)

![A dry run in a terminal: four made-up messages arrive, two would be sent to Discord and two are filtered for having no readable words](docs/img/demo.gif)

## Why the name change

All of the features of the original acars-processor, without the bugs and
pretentiousness about AI. Enjoy better-acars-processor without a scolding!

It's a fork of [tyzbit/acars-processor](https://github.com/tyzbit/acars-processor).
Coming from that one? Read [UPGRADING.md](UPGRADING.md) first.

## Install

You need Docker, decoders such as acarsdec or dumpvdl2, and an ADS-B receiver
that serves Beast data.

```sh
git clone https://github.com/WPTK-org/better-acars-processor
cd better-acars-processor/examples
cp .env.example .env    # set your webhook, location and ADS-B host
docker compose up -d
```

Then point your decoders at this machine: ACARS to UDP port 5550, VDLM2 to 5555.

## Use

```sh
docker compose logs -f better-acars-processor
```

Each message it keeps is logged, along with whether it was filtered or made
it to the end. What gets through, and where it goes, is set in
`examples/config.yaml`. Restart the container after changing it.

More: [other ways to install](docs/install.md) ·
[configuration](docs/configuration.md) · [Windows](docs/windows.md) ·
[webhook recipes](docs/webhook-recipes.md) ·
[privacy and legal](docs/legal.md)

## License

[GNU GPL version 3](LICENSE). Since 2026-12-21 this has been a modified version
of tyzbit/acars-processor; [CHANGELOG.md](CHANGELOG.md) says what changed.
