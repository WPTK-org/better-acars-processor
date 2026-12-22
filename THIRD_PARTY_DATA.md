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

## Bluesky

The `Bluesky` receiver posts to [Bluesky](https://bsky.social), or another
server of the [AT Protocol](https://atproto.com), with an account of yours and
under that service's terms.

## Matrix

The `Matrix` receiver posts through the
[Client-Server API](https://spec.matrix.org/latest/client-server-api/) of the
homeserver you name, under that server's terms.

## Airframes

[Airframes](https://airframes.io) collects ACARS and VDL messages that
volunteers receive. The `Forward` receiver can feed it, or any other service
that takes decoder JSON over TCP or UDP. Its documentation for feeders is at
<https://docs.airframes.io/>. Feeding it needs your own station ident.
