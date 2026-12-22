# Changelog

All notable changes to this project are recorded here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versions are described in
[UPGRADING.md](UPGRADING.md).

## [Unreleased]

### Changed

- The program, container image and Go module are renamed to
  `better-acars-processor`, `ghcr.io/wptk-org/better-acars-processor` and
  `github.com/WPTK-org/better-acars-processor/v3`.
- The User-Agent sent to webhooks and the Discord message footer name this
  fork.
- `schema.json` is indented, has an `$id` pointing at this repository, and the
  example config points editors at it.
- `go.mod` requires Go 1.27.5.
- `go-sql-driver/mysql` 1.11.0.
- The SQLite driver is `ncruces/go-sqlite3`, which needs no CGO. It uses one
  connection, and a database file runs in WAL mode with a busy timeout and
  `synchronous=NORMAL`.
- Release binaries and the container image are built with CGO off.

### Added

- Filter options `DuplicateWindowSeconds` (exact duplicates, in memory) and
  `MaxAgeSeconds`.
- `-version` flag. The version, commit and build date are set at build time and
  logged at startup.
- CI workflow with one required check named `ci`: build, vet, `go test -race`,
  lint on new code, generated-file check, dependency licence check, workflow
  lint and a container image build.
- Nightly workflow with `govulncheck` and a check for new upstream commits.
- Release workflow for `v*` tags: native builds for Linux (amd64, arm64),
  Windows (amd64) and macOS (arm64), SHA-256 checksums, a draft GitHub release
  and a container image. `latest` moves only for the highest stable version,
  never for a prerelease or an older release. Malformed tags, and tags on commits that are not on main, are rejected.
- Dependabot for Go modules, Docker and GitHub Actions.
- GitHub Actions lockfile (`.github/workflows/actions.lock`) pinning every
  action, direct and transitive, to a commit. Pull requests check that it covers
  every workflow, and the nightly workflow verifies it against GitHub.
- `SECURITY.md`, `UPGRADING.md`, issue forms and a pull request template.
- README notice of modification, privacy and legal notice, and a
  "Differences from upstream" section.

### Fixed

- A regex listed twice, or used in two steps, left later ones uncompiled and the
  program exited on the first matching message. A bad regex is now a plain error
  at load.
- `FilterOnFailure` was ignored when data was missing, and `Invert` turned
  missing data into a drop.
- `More` and `ASSStatus` filtered every message, and `HasText: false` acted like
  `true`.
- `AboveSignaldBm`, `BelowSignaldBm` and `Emergency` never ran. The signal
  options are renamed to `AboveSignaldB` and `BelowSignaldB`.
- `Frequency` did not match ACARS messages given in MHz.
- The dictionary phrase count carried on across words that are not in the
  dictionary. Looking words up is also much faster. Words separated only by a
  line break or tab were read as one.
- `PreviousMessageSimilarity` compared with the oldest stored messages, stopped
  at a shorter match under `DontFilterIfLonger`, and ignored database errors.
- `FromAircraft` behaved like `FromTower`.
- A binary built without CGO could not open its database, so it did not start.
- The release workflow could not build: it pinned Go 1.23.6 and its matrix
  excluded every Windows build.
- The image workflow published `latest` on every push to main and put the tag
  name into a shell script.
- Generating `schema.json`, `config_all_options.yaml` and `default_fields.md`
  needed two runs and called planespotters.net.
- ACARS and VDLM2 sources could not connect to IPv6 addresses, written with or
  without brackets.

### Removed

- The `mattn/go-sqlite3` and `gorm.io/driver/sqlite` dependencies.
- The unused `github.com/avast/retry-go` dependency.
- The `build.yaml` workflow and the `wangyoucao577/go-release-action` action.
