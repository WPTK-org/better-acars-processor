package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/mcuadros/go-defaults"
)

// The example templates show the fields of both message kinds.
func TestExampleTemplatesRender(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	var send receivers.ReceiverStep
	defaults.SetDefaults(&send)
	a := core.ACARSMessage{MessageText: `made "up" text`, AircraftTailCode: ".N00001"}
	v := core.VDLM2Message{}
	v.VDL2.AVLC.ACARS.MessageText = `made "up" text`
	v.VDL2.AVLC.ACARS.Registration = ".N00001"
	for kind, m := range map[string]core.APMessage{"acars": a.Prepare(), "vdlm2": v.Prepare()} {
		body, err := core.RenderTemplate("webhook", send.Webhook.PayloadGoTemplate, m)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(body), &got); err != nil || got["tail_code"] != "N00001" {
			t.Errorf("%s: webhook body %q: %v", kind, body, err)
		}
		for name, text := range map[string]string{"discord": send.Discord.MessageGoTemplate, "mastodon": send.Mastodon.PostGoTemplate} {
			out, err := core.RenderTemplate(name, text, m)
			if err != nil || !strings.HasSuffix(out, `made "up" text`) {
				t.Errorf("%s: %s: %q, %v", kind, name, out, err)
			}
		}
	}
}

func TestJSONTemplateFunc(t *testing.T) {
	got, err := core.RenderTemplate("t", `{{ json (index . "a") }} {{ json (index . "missing") }}`, core.APMessage{"a": "say \"hi\"\n"})
	if want := `"say \"hi\"\n" null`; err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

// A template is kept once it is used, and only for the config in use: a page checks
// each version of a draft.
func TestTemplatesAreKeptForTheConfigInUse(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	core.ForgetTemplates()
	const text = "MADE UP {{ . }}"
	loaded, _, err := config.Parse([]byte("Steps:\n  - Send:\n      Webhook: {URL: http://127.0.0.1:9, PayloadGoTemplate: '"+text+"'}\n"), t.TempDir(), config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if n := core.TemplatesKept(); n != 0 {
		t.Errorf("%d templates are kept after a check", n)
	}
	for range 2 {
		if got, err := core.RenderTemplate("t", text, 1); err != nil || got != "MADE UP 1" {
			t.Errorf("%q, %v", got, err)
		}
	}
	if n := core.TemplatesKept(); n != 1 {
		t.Errorf("%d templates are kept after one was used twice", n)
	}
	config.Commit(loaded)
	if n := core.TemplatesKept(); n != 0 {
		t.Errorf("%d templates are kept after another config took over", n)
	}
}

func TestBadTemplatesStopTheLoad(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	old := core.ConfigFilePath
	t.Cleanup(func() { core.ConfigFilePath = old })
	core.ConfigFilePath = testutil.WriteConfig(t, `
Steps:
  - Send:
      Discord: {URL: "http://example.invalid/", MessageGoTemplate: "{{"}
      Webhook: {URL: "http://example.invalid/", PayloadGoTemplate: "{{ nope }}"}
      Mastodon: {PostGoTemplate: "{{ end }}"}
`)
	_, err := config.LoadConfig()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"step 1: Discord: MessageGoTemplate", "step 1: Webhook: PayloadGoTemplate", "step 1: Mastodon: PostGoTemplate"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%v: lacks %q", err, want)
		}
	}
}

func TestZoneName(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, c := range []struct{ set, want string }{{"", "UTC"}, {"America/New_York", "America/New_York"}, {"Europe/Paris", "Europe/Paris"}} {
		core.Settings.Timezone = c.set
		if got := core.ZoneName(); got != c.want {
			t.Errorf("Timezone %q: ZoneName = %q, want %q", c.set, got, c.want)
		}
	}
}
