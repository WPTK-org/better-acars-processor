# Installing

The [README](../README.md#install) has the Docker Compose route. This page has
the others, and more about that one.

## The Compose example

[examples/docker-compose.yml](../examples/docker-compose.yml) runs acars_router,
tar1090 and better-acars-processor. There is no released image yet, so Compose
builds better-acars-processor from the source in your clone. After a
`git pull`, run `docker compose up -d --build`. Its settings come from `.env`:

| Variable | What it is |
| --- | --- |
| `DISCORD_WEBHOOK` | Where messages are posted. Empty turns Discord off |
| `BEASTHOST` | The host serving your ADS-B receiver's Beast data on port 30005 |
| `LAT`, `LONG` | Where your receiver is. Distances are measured from here |
| `TZ` | Time zone for tar1090 |

tar1090 is served on port 8078. The database is kept in a named volume, and the
config in `examples/config`. Before the first start, make that folder and copy the
config into it. In `examples`:

```sh
mkdir config && cp config.yaml config/
sudo chown -R 10001:10001 config    # on Linux
```

The web interface keeps its password and drafts beside the config, so the
container's user, 10001, must be able to write to the folder, not only to the
file. With Docker Desktop, a folder on the Mac or on Windows needs only the first
line: containers reach it [as the user who runs Docker
Desktop](https://docs.docker.com/security/faqs/containers/).

On Linux the example does not start while the folder is missing: "bind source
path does not exist". It needs Compose 2 or newer (`docker compose`); the old
`docker-compose` 1 refuses the file. Earlier copies of the example let Docker make
the folder, empty and for root. Then the program starts on an empty config and the
interface cannot save a password. If you have such a folder, fill it and restart:

```sh
sudo cp config.yaml config/ && sudo chown -R 10001:10001 config
docker compose restart better-acars-processor
```

The interface is published on `127.0.0.1:15580`: see [First start](#first-start).

## The image on its own

Build it in the repository's folder. It runs as user `10001`, listens on port
15580 and reads `/data/config.yaml`, or the file `ACARS_PROCESSOR_CONFIG` names.
The image makes `/data` writable by that user, so keep the config there. The
interface keeps `auth.json`, the draft, the previous config and the recording
beside the config, so a single mounted file will not do. A new named volume
mounted anywhere else is owned by root and the program cannot write to it:

```sh
docker build -t better-acars-processor .
docker run -d --restart unless-stopped --stop-timeout 120 \
  -p 127.0.0.1:15580:15580 \
  -v bap-data:/data \
  better-acars-processor
```

With no config file the program starts on an empty config, and you can build it
in the interface. The container has to be able to reach the decoders named in the
config. Publish the port on `127.0.0.1` unless something in front of it adds
HTTPS: see [Behind a reverse proxy or a tunnel](#behind-a-reverse-proxy-or-a-tunnel).

## Running it once with a flag

In Docker, `-check`, `-dry-run`, `-reset-password` and the other flags need the
program's path in front of them. For the Compose example, in its folder:

```sh
docker compose run --rm --no-deps better-acars-processor /better-acars-processor -check
```

For the image on its own, with the `-v` and `-e` options you start it with:

```sh
docker run --rm -v bap-data:/data better-acars-processor /better-acars-processor -check
```

Stop the program first for `-reset-password`: `docker compose stop
better-acars-processor`, or `docker stop <container>`.

## First start

The program starts a web server at `127.0.0.1:15580`, even with no config file.
Open <http://127.0.0.1:15580> in a browser on the same machine.

1. Find the setup code. It is in the log, and in `setup-code.txt` beside the
   config file. In Docker, `docker logs <container>` shows it, and so does
   `docker exec <container> cat /config/setup-code.txt` for the Compose example
   (`/data/setup-code.txt` for the image on its own). It looks like
   `XXXX-XXXX-XXXX-XXXX`.
2. Enter it and choose a password of 12 to 256 characters.
3. No source is set yet, so the Pipeline page says "No source is set, so no
   messages arrive." Follow its **Set a source** link to Settings and enter the
   address, or the port to listen on, of each decoder or router. An empty
   **Address** leaves a source off.
4. Add your steps, then **Apply draft**. A source says "Connecting" until its
   first attempt to connect has ended. See [The
   interface](configuration.md#the-interface).

![The Pipeline page on a first start: no source is set, with a link to Settings.](img/gui/first-start.png)

After that, the interface asks for the password at the log-in page.

![The log-in page of the interface, with the password box.](img/gui/login.png)

The code is made at each start while no password is set. Setting a password
deletes `setup-code.txt`. If you lose the password, stop the program and run it once with
`-reset-password`. In Docker, see [Running it once with a flag](#running-it-once-with-a-flag).

Reaching it from another computer takes two choices. Set where it listens, with
`-listen 0.0.0.0:15580` or `ACARS_PROCESSOR_LISTEN` (the image already listens on
all addresses inside the container; the compose example publishes the port on
`127.0.0.1` only), and set up the password while you are on the machine or on the
LAN.

**Plain `http` on a LAN sends your password in the clear**, and anyone on the
network can read the session cookie. Use it only where you trust the network, or
put HTTPS in front of it.

The pages do not offer what is [set at start](configuration.md#set-at-start), such
as `-listen`. Apply restarts the pipeline, not the program, so a restart takes
a few seconds: counters start again and UDP lines that arrive meanwhile are lost.

## Behind a reverse proxy or a tunnel

A reverse proxy or a tunnel (Cloudflare Tunnel, for one) lets you open the
interface over HTTPS at a name of your own. Do these in order:

1. Point it at `127.0.0.1:15580`, or at the container's published port.
2. Read the setup code from the log or `setup-code.txt`, and open the interface
   through the **public name**. The program answers only to host names it
   allows, and it learns the name you set up through, so set up through the name
   you will use. A name can be added or removed later under Settings, Login and
   access. A request for any other name gets a 421 answer.
3. Under Login and access, add the proxy's address as a **trusted proxy**: the
   address the program sees it come from. When both run on the same machine
   without Docker it is `127.0.0.1`. With Docker it is another one: see [A proxy
   and Docker](#a-proxy-and-docker). The program then believes its
   `X-Forwarded-For` and `X-Forwarded-Proto` headers. Without that it sees every
   visitor as the proxy, so every visitor shares one limit on wrong passwords,
   and it cannot tell that the page came over HTTPS.
4. Make sure the proxy sends `X-Forwarded-For`. A proxy on the same machine that
   adds none makes everyone count as a request from the machine itself, which
   shares one limit of its own. Check what your proxy sends.
5. Make sure the proxy passes on the `Host` the browser sent. nginx puts its own
   in its place unless you add `proxy_set_header Host $http_host;`. Otherwise
   the setup, the login and every change can be refused with 403.

If you are not sure of the address, log in once through the public name and look
in the log. A proxy that sends `X-Forwarded-For` and is not trusted is named
there: "a request to log in from 172.18.0.1 carries X-Forwarded-For, but
172.18.0.1 is not a trusted proxy".

### A proxy and Docker

When this program runs in a container, a proxy is not seen as `127.0.0.1`:

- **The proxy runs on the host** and uses the published port. The program sees
  the gateway of its Docker network, such as `172.18.0.1`. Trust that address, and
  only while the port is published on `127.0.0.1`, as in the examples. On a port
  that other machines can reach, they may arrive from the gateway too, and could
  then give any address as theirs.
- **The proxy or tunnel runs in a container** of the same Compose project. Point it
  at the service's name, `http://better-acars-processor:15580`. The program sees the
  proxy container's address, which can change when it is made again, so trust the
  project's network, such as `172.18.0.0/16`. The gateway is part of it, so here
  too publish the port on `127.0.0.1` only, or not at all.

The log names the address, as above, and
`docker network inspect <project>_default` shows the network and its gateway.

### Cookies

Over HTTPS the session cookie is named `__Host-bap_session_<port>` and is `Secure`:
the browser sends it to that name only. Over plain `http` the cookie is
`bap_session_<port>`, without `Secure`. The port is the one in the `Host` the
program receives, so two programs on one machine do not sign each other out. A
proxy on port 80 or 443 that passes on the `Host` the browser sent gives a `Host`
with no port, and then the names are `__Host-bap_session` and `bap_session`. A proxy rule that names the cookie must
use the name that applies. Sessions end after 12 hours idle or 7 days.

A second cookie, with `bap_known` in place of `bap_session` in those names, marks
a browser that has logged in before. It lets nobody in. It gives that browser
tries of its own at the password, so that strangers who guess passwords cannot
use up yours. It lasts 400 days, or until the password is changed. A new browser
has none, so its first login may have to wait while someone is guessing.

### Files and permissions

The program makes `auth.json` private to its own account. If it cannot, or cannot
write there, it still starts, but it refuses to set a password: the page and the log
say so.

A new database is made private too. On a disk that has no permissions, such as FAT,
that is only a warning. Where the program is refused, no messages are received: the
log says "unable to open the database", `/healthz` answers 503, and the program tries
again until it can. With `-listen off` it ends instead.

So keep the config folder and the database on a local disk.
[SECURITY.md](SECURITY.md) says what a session can do.

## A downloaded program

There is no release to download yet: until then, build [from
source](#from-source). The
[releases page](https://github.com/WPTK-org/better-acars-processor/releases)
will have programs for Linux (amd64, arm64, armv7), Windows (amd64, arm64) and macOS
(amd64, arm64). Copy [config_example.yaml](../examples/config_example.yaml) to
`config.yaml`, edit it, then:

```sh
chmod +x better-acars-processor-linux-amd64
./better-acars-processor-linux-amd64 -check
./better-acars-processor-linux-amd64
```

The first line of the example tells an editor where the schema of the options is.
It is the one of `main`, which can be newer than your program. For the one of your
version, put `refs/tags/v3.0.0` in place of `refs/heads/main`, with your number.

The example config filters on distance and posts to Discord, so it needs the
`reference_geolocation` and `acars_discord_webhook` environment variables. On
Windows the program can run as a service: see [windows.md](windows.md). Start it
with no config file instead to build one in the [web interface](#first-start).

[RELEASING.md](RELEASING.md#checking-a-download) shows how to check that a
download or image is the one the release built.

## From source

In a clone of the repository, with the Go version named in [go.mod](../go.mod):

```sh
go build .
```

Do not use `go install`. Go takes only versions of three numbers, and after 3.0.0
they have two here, so its `@latest` stays at 3.0.0.

## Copying the database

Do not copy `messages.db` while the program runs. The copy can be damaged, and it
misses the newest messages, which are in `messages.db-wal` beside it.

- **With the program stopped:** copy `messages.db`. If `messages.db-wal` is still
  there, which is so after a crash or a kill, copy it too and keep the two together.
- **With the program running**, with the `sqlite3` command:

  ```sh
  sqlite3 messages.db "VACUUM INTO 'copy.db'"
  ```

- **To put a copy back:** stop the program, delete `messages.db-wal` and
  `messages.db-shm`, put the copy in the place of `messages.db` (with the `-wal` file
  you copied with it, if there was one), and start. A newer `-wal` file beside it can
  damage it.

With the Compose example, in its folder:

```sh
docker compose stop better-acars-processor
docker compose cp better-acars-processor:/data/messages.db messages-copy.db
docker compose start better-acars-processor
```

To put that copy back:

```sh
docker compose stop better-acars-processor
docker compose run --rm --no-deps --user 0 -v "${PWD}:/copy" better-acars-processor sh -c "cp /copy/messages-copy.db /data/new.db && rm -f /data/messages.db-wal /data/messages.db-shm && mv /data/new.db /data/messages.db && chown 10001:10001 /data/messages.db"
docker compose start better-acars-processor
```

## Upgrading

[UPGRADING.md](UPGRADING.md) says what changes for a setup from
`tyzbit/acars-processor`.
