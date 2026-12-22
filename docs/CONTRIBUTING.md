# Contributing

With the Go version named in [go.mod](../go.mod):

```sh
go build .
go test ./...
go run . -s -check   # fails if the generated files are out of date
```

`schema.json`, `examples/config_all_options.yaml` and `docs/default_fields.md`
are generated from the code. Regenerate them with `go run . -s`; do not edit them by hand.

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
