# Contributing

With the Go version named in [go.mod](../go.mod):

```sh
go build .
go test ./...
go run . -s -check   # fails if the generated files are out of date
node --test web/test/*.test.mjs   # the interface's scripts; needs Node 22 or later
```

`schema.json`, `examples/config_all_options.yaml` and `docs/default_fields.md`
are generated from the code. Regenerate them with `go run . -s`; do not edit them by hand.
`docs/THIRD_PARTY_LICENSES.txt` holds the licences of the Go modules. After adding
or updating one, run `go run scripts/licences.go`.

## Layout

`main.go` reads the flags. The rest is under `internal/`, and each package only
imports the ones above it in this list:

| Package | What is in it |
| --- | --- |
| `core` | Messages and decoding, the types modules share, settings, logging, HTTP, caches, the LLM client |
| `filters` | The filters and the filter part of a step |
| `annotators` | The annotators, the annotate part of a step and reference data |
| `receivers` | The receivers, the send part of a step and redaction |
| `config` | Loading and checking the config, and the generated schema and documents |
| `web` | The pages, scripts, styles, icons and fonts of the web interface, embedded in the program. No Go logic |
| `app` | Sources, database upkeep, the pipeline, the HTTP server and the Windows service |

`testutil`, which only tests import, holds the helpers that several packages
use. `data/`, `decoder/` and `prompts/` hold what is embedded in the program.
Tests are beside their code, except those of the program and repository as a
whole, which are in `test/`. The sample messages tests share are in `testdata/`.

## Log colors

So that log colors keep meaning one thing each, use the helpers in
[logging.go](../internal/core/logging.go):

| Helper | Use for | Color |
| --- | --- | --- |
| `Success` | Something worked | Green |
| `Content` | Information for the user | Magenta |
| `Note` | Important information | Cyan |
| `Attention` | A possible problem | Yellow |
| `Aside` | Detail that matters less | Grey |
| `Emphasised` | Output or results | Bold italic |

## The web interface

The pages are plain ES modules in [web/](../web/), with no build step and no
dependency, embedded in the program with `go:embed`. Pages are in `web/pages`,
and scripts, styles, icons, fonts and `labels.json` in `web/assets`. A page may
load only files from the program itself (a test fails on an inline script or
style, or on an address on another site), and never builds markup from a string.

Words the interface shows are in `web/assets/labels.json`, not in the scripts.
Tests walk the config schema and fail when a setting has no label, group or
hint, or when a label names a setting that does not exist. Add a setting, and
the test tells you what is missing. The interface says "Ground station" and
"Aircraft", and never shows an option name of the schema.

[scripts/gui-check](../scripts/gui-check/README.md) holds `check.py`. It
builds the program and drives each page in a real browser, in light and dark
themes at 1280 and 390 pixels wide, with Playwright; it checks the console, the
contrast, the size of targets and what the page shows, and takes screenshots. They
go to the folder `--out` names, which must be outside the repository; the ones in
[docs/img](img/) are copied from there by hand. It runs on
[testdata/gui](../testdata/gui/) only, whose config and messages are made up.
Run `check.py` by hand on a pull request that changes a page, and on the commit a
release is tagged on.

Tests that start the program's server must listen on `127.0.0.1:0` and read the
port back. A fixed port fails when another test run is using it. A test that
needs a replay child process runs the test binary again through a helper in
`TestMain`, so the child is the code under test.
