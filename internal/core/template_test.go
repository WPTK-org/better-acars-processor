package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mcuadros/go-defaults"
)

// The example templates show the fields of both message kinds.
func TestExampleTemplatesRender(t *testing.T) {
	useConfig(t, Config{})
	var send ReceiverStep
	defaults.SetDefaults(&send)
	a := ACARSMessage{MessageText: `made "up" text`, AircraftTailCode: ".N00001"}
	v := VDLM2Message{}
	v.VDL2.AVLC.ACARS.MessageText = `made "up" text`
	v.VDL2.AVLC.ACARS.Registration = ".N00001"
	for kind, m := range map[string]APMessage{"acars": a.Prepare(), "vdlm2": v.Prepare()} {
		body, err := renderTemplate("webhook", send.Webhook.PayloadGoTemplate, m)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(body), &got); err != nil || got["tail_code"] != "N00001" {
			t.Errorf("%s: webhook body %q: %v", kind, body, err)
		}
		for name, text := range map[string]string{"discord": send.Discord.MessageGoTemplate, "mastodon": send.Mastodon.PostGoTemplate} {
			out, err := renderTemplate(name, text, m)
			if err != nil || !strings.HasSuffix(out, `made "up" text`) {
				t.Errorf("%s: %s: %q, %v", kind, name, out, err)
			}
		}
	}
}

func TestJSONTemplateFunc(t *testing.T) {
	got, err := renderTemplate("t", `{{ json (index . "a") }} {{ json (index . "missing") }}`, APMessage{"a": "say \"hi\"\n"})
	if want := `"say \"hi\"\n" null`; err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

func TestBadTemplatesStopTheLoad(t *testing.T) {
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = writeConfig(t, `
Steps:
  - Send:
      Discord: {URL: "http://example.invalid/", MessageGoTemplate: "{{"}
      Webhook: {URL: "http://example.invalid/", PayloadGoTemplate: "{{ nope }}"}
      Mastodon: {PostGoTemplate: "{{ end }}"}
`)
	_, err := LoadConfig()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"step 1: Discord: MessageGoTemplate", "step 1: Webhook: PayloadGoTemplate", "step 1: Mastodon: PostGoTemplate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: lacks %q", err, want)
		}
	}
}
