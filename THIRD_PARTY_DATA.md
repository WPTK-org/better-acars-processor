# Third-party data and services

Services this program can use, with their credit. Each is used only when you
configure it, under its own terms.

## Apprise

The `Apprise` receiver sends to an [Apprise API](https://github.com/caronc/apprise-api)
server that you run, which passes messages on to the services
[Apprise](https://github.com/caronc/apprise) supports.

## Telegram

The `Telegram` receiver posts through the
[Telegram Bot API](https://core.telegram.org/bots/api) with a bot of yours,
under [Telegram's bot terms](https://telegram.org/tos/bot-developers).

## Airframes

[Airframes](https://airframes.io) collects ACARS and VDL messages that
volunteers receive. The `Forward` receiver can feed it, or any other service
that takes decoder JSON over TCP or UDP. Its documentation for feeders is at
<https://docs.airframes.io/>. Feeding it needs your own station ident.
