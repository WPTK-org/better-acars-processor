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
