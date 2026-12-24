# better-acars-processor

Airliners text the ground all day: gate changes, unruly passengers, broken
toilets, medical emergencies, etc. With a radio receiver and a decoder you can
catch those messages, but they arrive as a firehose, much of it machine
readouts. better-acars-processor sits between your decoder and wherever you want
to read them. You give it a list of steps: throw out the noise, look up where the
plane is, then send what's left to Discord, Mastodon, Telegram, a webhook or a
file.

[![ci](https://github.com/WPTK-org/better-acars-processor/actions/workflows/ci.yaml/badge.svg)](https://github.com/WPTK-org/better-acars-processor/actions/workflows/ci.yaml) [![License: GPL v3](https://img.shields.io/badge/license-GPLv3-blue.svg)](LICENSE)

![A dry run in a terminal: four made-up messages arrive, two would be sent to Discord and two are filtered for having no readable words](docs/img/demo.gif)

It has a page in your browser. Open a message there to see what each step did
with it:

![The Messages page: a list of made-up messages, and beside it one of them with its text and what each step did](docs/img/gui/messages.png)

You add and change the steps there too:

![The Pipeline page: six steps in order, each with its counts, and the form of the first one beside them](docs/img/gui/pipeline.png)

## Why the name change

It's acars-processor without the bugs, and without the lecture about AI. Run it,
enjoy it, and nobody will scold you.

It's a fork of [tyzbit/acars-processor](https://github.com/tyzbit/acars-processor).
Coming from that one? Read [UPGRADING.md](docs/UPGRADING.md) first.

## Improvements over the original acars-processor

- 65 bugs fixed, including crashes, a startup hang, silently lost messages and
  filters that did the opposite of what you set.
- 24 security fixes and hardening changes, and 15 dependency alerts closed.
- More than 30 new features, including Telegram, Matrix, Bluesky and MQTT
  output, free ADS-B lookups, a daily digest, dry runs and a Windows service.
- AI filtering and annotation, rebuilt.
- An actual GUI: watch messages arrive, change every step and setting, and try
  changes on old messages before you use them.
- A revolutionary policy of letting you use your own software however you want.
  What you do with it is between you and your receiver.

## Install

You need Docker, an ACARS or VDLM2 decoder (acarsdec or dumpvdl2, say), and an
ADS-B receiver such as readsb or dump1090 so it can tell where the planes are.

```sh
git clone https://github.com/WPTK-org/better-acars-processor
cd better-acars-processor/examples
cp .env.example .env    # set your webhook, location and ADS-B host
mkdir config && cp config.yaml config/
sudo chown -R 10001:10001 config    # on Linux: the container's user writes there
docker compose up -d    # the first run builds the image, which takes a while
```

Then point your decoders at this machine: ACARS to UDP port 5550, VDLM2 to 5555.

## Use

Open <http://127.0.0.1:15580> on the same machine. The first time, it asks for a
setup code, which is in the log:

```sh
docker compose logs better-acars-processor
```

Enter the code, choose a password, and set up your sources and steps in the
browser.

The log also has each message it keeps, along with whether it was filtered or
made it to the end. Your settings are in `examples/config/config.yaml`, which you
can edit by hand too. On Linux the container's user owns it, so edit it with
`sudo`. Restart the container after changing it.

More: [other ways to install](docs/install.md) ·
[configuration](docs/configuration.md) · [Windows](docs/windows.md) ·
[webhook recipes](docs/webhook-recipes.md) ·
[privacy and legal](docs/legal.md)

## License

[GNU GPL version 3](LICENSE). Since 2026-12-21 this has been a modified version
of tyzbit/acars-processor.
