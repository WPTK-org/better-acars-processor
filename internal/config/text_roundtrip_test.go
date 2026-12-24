package config_test

import (
	"encoding/json"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A text that a page saves is read back as it was typed, whatever it starts with.
func TestSavedTextStartsAsTyped(t *testing.T) {
	for _, text := range []string{"\nText", "\n\n  Text\nmore\n", "\u2028Text", "\u2029a\u0085b", "\tText", "\tText\nmore", "\t\n\tText", " \n\tText", "\r\nText", " Text", "\n", "\t"} {
		value, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		var ops []config.Op
		if err := json.Unmarshal([]byte(`[{"op":"set","path":["Steps",0,"Send","Webhook","PayloadGoTemplate"],"value":`+string(value)+`}]`), &ops); err != nil {
			t.Fatal(err)
		}
		got, err := config.ApplyOps([]byte("Steps:\n  - Send:\n      Webhook: {URL: \"http://127.0.0.1:9\", PayloadGoTemplate: x}\n"), nil, nil, ops, t.TempDir())
		if err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		loaded, _, err := config.Parse(got.Data, t.TempDir(), config.Options{Sandbox: true})
		if err != nil {
			t.Errorf("%q: %v\n%s", text, err, got.Data)
			continue
		}
		if read := loaded.Config.Steps[0].Send.Webhook.PayloadGoTemplate; read != text {
			t.Errorf("%q is read back as %q\n%s", text, read, got.Data)
		}
	}
}
