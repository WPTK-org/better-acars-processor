# Security policy

## Reporting a vulnerability

Please report security problems privately. Use the **Report a vulnerability**
button on the repository's Security tab
(<https://github.com/WPTK-org/better-acars-processor/security/advisories/new>).
Do not open a public issue or pull request for a security problem.

Include the version (`better-acars-processor -version`), what you did, and what
happened. Expect a first reply within about a week. This is a small project run
in spare time, so there is no guaranteed fix time.

## Supported versions

Only the latest release, and the main branch, receive fixes.

## Secrets in your config

The config file can hold secrets: Discord webhook URLs, Mastodon access tokens,
New Relic keys and ADS-B Exchange API keys. Anyone with a webhook URL can post
as that webhook.

- Keep `config.yaml`, and the draft, the previous config and the recording beside
  it, out of version control (they are in `.gitignore`).
- Config values can be filled from environment variables with `${VAR}`, so
  secrets can stay out of the file. Substitution happens on the whole file
  before it is parsed, so quote your values.
- Do not paste a config, a log or a bug report without removing secrets first.
  Rotate any secret that has been shared.
- Read a config from somebody else before you run it, above all every `${...}`,
  every `file:` value and every address. It can take a secret from your environment
  or your files and send it to an address of its own.

## The web interface

**A session is administrator of the program.** Whoever is signed in can change
the config, and the config decides what the program reads, where it sends it, which
files it opens and which addresses it connects to. They can also read every kept
message, and turn on recording. Give the password only to people you would give
the machine to.

**Served without a login:** the pages and their scripts and fonts, `/api/session`
(which says only whether a password is set or you are signed in), the setup and
login routes, and `/healthz`, which answers only 200 or 503. Everything else needs
a session, and `/metrics` needs a session or the metrics token. Being on the
same machine is not a login for any route. A route added later is closed unless it
is named as open.

**What the edge enforces**, in this order, for every route:

- The `Host` header must be an address, `localhost`, the machine's name or a name
  in the allowed list, or the answer is 421. This stops DNS rebinding, where a
  page on another site points its own name at your machine. Until a password is
  set, the pages, `/api/session` and `/api/setup` answer to any name, so that the
  program can learn the name you set up through. The setup code protects them.
- A cross-site request to `/api` is refused, by the browser's `Sec-Fetch-Site`
  header and by Go's cross-origin protection, which compares the `Origin` with
  the allowed host names. A write must be JSON, and bodies are capped at 1 MiB.
- Every response carries a Content-Security-Policy that allows only the program's
  own scripts and styles, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`,
  and `no-store` on the API and the login page.
- The session cookie is `HttpOnly` and `SameSite=Strict`. Over HTTPS it is
  `Secure` and its name starts with `__Host-`. The name carries the port of the
  `Host` the request came to: `bap_session_15580` over plain `http`,
  `__Host-bap_session_15580` over HTTPS, so two programs on one machine do not
  share a session. A `Host` with no port, as behind a proxy on port 80 or 443
  that passes on the `Host` the browser sent, keeps `bap_session` and
  `__Host-bap_session`. A session ends after 12 hours without use or
  7 days, there are at most 20, and a client may write about 20 times a second.
- A browser sends the cookies of a host name to every port of it. So other
  programs on that machine receive the session cookie too when you open them under
  the same name. If other people's programs run there, give this one a name of its
  own.
- A second cookie, `bap_known` with the same prefix and port, marks a browser in
  which the right password was given. It lasts 400 days, is as closed as the
  session cookie, and is worthless once the password is changed. It is not a
  session and opens nothing: it only gives the browser tries of its own (below).
  The program keeps nothing about it. Logging out leaves it in the browser.
- Wrong passwords are limited by client address: five free tries, then one every
  30 seconds, and a limit for everyone together while the failures keep coming.
  The right password waits like a wrong one. A browser that has logged in before
  has five tries and then one every 30 seconds of its own, from any address, so
  a flood of guesses does not keep you out of it. The first login of a new
  browser during a flood does wait: log in from the machine itself, or stop the
  traffic at the proxy. A request from the machine itself (a loopback address
  that carries no proxy header) has a limit of its own. Wrong setup codes are
  not limited, so nobody can keep you from setting up: a code has 80 random bits
  and is new at every start. The client address is read from `X-Forwarded-For`
  only when the connection comes from a trusted proxy. The log names an address
  that sends the header without being one.

**Paths and addresses.** A path setting written through the interface must stay
inside the config folder after links are followed, and so must a `file:` value,
except that a `file:` secret may also be in `/run/secrets`. A network share or
device path (`\\server\share`, `\\?\`) is refused, because opening one makes
Windows sign in to that server. A secret is not sent to another address when the
address it goes to changes: the interface asks for the secret again.

**The password is asked for again** when a change needs more than a session.
These changes are refused until the request carries the password: a value read
from an environment variable or a file (`${NAME}` or `file:`), a key-file path,
and a path that makes the program write to a file that exists already. The
interface opens a dialog, "Enter your password", and sends the same change again
with it. The password goes with that one request and is not kept on the session.
A wrong password is asked for again, and counts as a wrong try at the login. If
you choose Cancel, the change is not saved and the page shows the program's
sentence under the setting. The program's own files are refused with or without
the password.

**The program's own files** are never a path setting: no setting that names a file
may name the config file, its draft, `auth.json`, the recording and the other files
that [Secrets and files](configuration.md#secrets-and-files) lists, or lie under
them. Otherwise whoever can edit the config could aim a setting at the login and
replace it. The check follows links and hard links, and on Windows and macOS
ignores case. A config that breaks this is an error when it is checked or
loaded, and the interface refuses the edit. A setting that would make the
program write to a file that exists already (a JSON Lines file, the database
file, a watchlist's downloaded list) is refused too, unless the running config
already writes to that file in the same way or the request carries the password.

**Where things are kept.** The password is a salted PBKDF2-SHA-256 hash in
`auth.json` beside the config, with the allowed host names, the trusted proxies
and a hash of the metrics token. It cannot be read back. Files that hold
secrets or messages are private to the program's account (mode `0600`, and `0700`
for the `recording` folder, or an access list on Windows): `auth.json`,
`setup-code.txt`, `config.draft.yaml`, `config.previous.yaml` and the
`recording` folder. Apply leaves who can read `config.yaml` as it is, so keep that
file private yourself. A copy of the config, a draft or a recording keeps what
the config holds, so treat them like it. The interface does not show a secret it holds: it shows `Set`, or the `${NAME}` or `file:` text that
names it, and hides a password inside an address. For a setting that is an
address, such as a webhook URL, it also says where it points, as the scheme and
host with the port and a slash and an ellipsis (`Stored: https://example.com/…`),
and never the user part, the path or the query. An address with an `@` after its
host shows only `Set`. A service that puts its token in the host name shows it
there. The one exception is a new
metrics token, which it shows once, when it is made. A secret written in a
comment, in free prose, cannot be recognised, so keep them out of comments.
Records, traces and sessions are in memory only and are gone when the program
stops.

**Recording** is off unless you turn it on with `Recording.KeepMegabytes` (shown
as "Recording size (MB)"). When on, it keeps the raw lines the program received,
**unredacted**, in the `recording` folder beside the config file, so it holds
message text. Its total size is capped at that many megabytes, up to 2000, and
the oldest are deleted first. It is not kept in a dry run or for standard input.
A replay of it runs in a child process of the program, which reads no secret
file, writes no log, calls no receiver, annotator or model, and refuses the
connections the program itself makes, so a config under test cannot send
anything and a recorded line is never logged. See [legal.md](legal.md).

**Changing the password** ends every session but the one that does it. The
metrics token, the trusted proxies, the allowed host names and the config stay.
If you change it because someone got in, check those too: someone with a session
can add a proxy, a name or a receiver, or make a metrics token.

**Resetting the password.** Stop the program and run it with `-reset-password`.
It removes the password and keeps the other lists. The next start logs a new
setup code. Anyone who can run the program as the same account can do this, which
is why the config folder must be private. The file keeps its owner, mode or access
list, so an administrator or root can do it for a program that runs as another
account. If `auth.json` cannot be read the program will not set a new password
until you fix or delete the file.

**The profiler** (`-profile-port`) listens on `127.0.0.1` only and answers only a
loopback `Host`. A heap profile holds secrets once resolved. The pages do not offer
it, but a session can write the old settings `ProfilingPort` and
`HTTPServer.Address` into the config, which count from the next start of the
program unless a flag or variable is given. Start it with `-profile-port 0` and
`-listen` to rule that out.
