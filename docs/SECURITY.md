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

- Keep `config.yaml` out of version control (it is in `.gitignore`).
- Config values can be filled from environment variables with `${VAR}`, so
  secrets can stay out of the file. Substitution happens on the whole file
  before it is parsed, so quote your values.
- Do not paste a config, a log or a bug report without removing secrets first.
  Rotate any secret that has been shared.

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
  page on another site points its own name at your machine.
- A cross-site request to `/api` is refused, by the browser's `Sec-Fetch-Site`
  header and by Go's cross-origin protection, which compares the `Origin` with
  the allowed host names. A write must be JSON, and bodies are capped at 1 MiB.
- Every response carries a Content-Security-Policy that allows only the program's
  own scripts and styles, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`,
  and `no-store` on the API and the login page.
- The session cookie is `HttpOnly` and `SameSite=Strict`. Over HTTPS it is
  `Secure` and named `__Host-bap_session`. A session ends after 12 hours without use or
  7 days, there are at most 20, and a client may write about 20 times a second.
- Wrong passwords and wrong setup codes are limited by client address: five free
  tries, then one every 30 seconds, and a limit for everyone together while the
  failures keep coming. Five wrong setup codes from one client block `/api/setup`
  for about six hours. A request from the machine itself has its own limit and is
  never blocked from setup. The client address is read from `X-Forwarded-For` only
  when the connection comes from a trusted proxy.

**Paths and addresses.** A `file:` value, and any path setting written through the
interface, must stay inside the config folder after links are followed, and a
network share or device path (`\\server\share`, `\\?\`) is refused, because opening one
makes Windows sign in to that server. A secret is not sent to another address
when the address changes: the interface asks for the secret again.

**Where things are kept.** The password is a salted PBKDF2-SHA-256 hash in
`auth.json` beside the config, with the allowed host names, the trusted proxies
and a hash of the metrics token. It cannot be read back. Files that hold
secrets or messages are private to the program's account (mode `0600`, or an
access list on Windows): `auth.json`, `setup-code.txt`, `config.draft.yaml`,
`config.previous.yaml` and the `recording` folder. A copy of the config, a draft
or a recording keeps what the config holds, so treat them like it. The
interface never shows a secret: it shows `Set`, or the `${NAME}` or `file:` text
that names it. A secret written in a comment, in free prose, cannot be
recognised, so keep them out of comments. Records, traces and sessions are in
memory only and are gone when the program stops.

**Recording** is off unless you turn it on. When on, it keeps the raw lines the
program received, unredacted, on disk up to its cap. See [legal.md](legal.md).

**Resetting the password.** Stop the program and run it with `-reset-password`.
It removes the password and keeps the other lists. The next start logs a new
setup code. Anyone who can run the program as the same account can do this, which
is why the config folder must be private. If `auth.json` cannot be read the
program will not set a new password until you fix or delete the file.

**The profiler** (`-profile-port`) listens on `127.0.0.1` only, answers only a
loopback `Host`, and can be started only with a flag or variable, never from the
interface. A heap profile holds secrets once resolved.
