# Contributing

With the Go version named in [go.mod](go.mod):

```sh
go build .
go test ./...
go run . -s -check   # fails if the generated files are out of date
```

`schema.json`, `config_all_options.yaml` and `default_fields.md` are generated
from the code. Regenerate them with `go run . -s`; do not edit them by hand.

## Log colors

So that log colors keep meaning one thing each, use the helpers in
[logging.go](logging.go):

| Helper | Use for | Color |
| --- | --- | --- |
| `Success` | Something worked | Green |
| `Content` | Information for the user | Magenta |
| `Note` | Important information | Cyan |
| `Attention` | A possible problem | Yellow |
| `Aside` | Detail that matters less | Grey |
| `Emphasised` | Output or results | Bold italic |
