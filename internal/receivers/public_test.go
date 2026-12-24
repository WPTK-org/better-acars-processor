package receivers_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// A public receiver needs an explicit yes while nothing can redact for it.
func TestPublicReceiverNeedsAllowUnredactedPublic(t *testing.T) {
	blocks := map[string]string{
		"Discord":   `URL: http://example.invalid`,
		"Bluesky":   `Identifier: made-up.example, AppPassword: made-up`,
		"Matrix":    `Homeserver: http://example.invalid, AccessToken: made-up, RoomID: "!a:b"`,
		"Telegram":  `BotToken: "1:made-up", ChatID: "1"`,
		"MQTT":      `Broker: "mqtt://example.invalid:1883"`,
		"Apprise":   `URL: http://example.invalid`,
		"Webhook":   `URL: http://example.invalid`,
		"Mastodon":  `Server: http://example.invalid, AccessToken: made-up`,
		"NewRelic":  `APIKey: made-up`,
		"JSONLines": `Path: made-up.jsonl`,
		"Forward":   `Address: "example.invalid:5550"`,
	}
	for _, module := range new(receivers.ReceiverStep).Modules() {
		if name := module.Info().Block; blocks[name] == "" {
			t.Errorf("%s is not in this test: add it", name)
		}
	}
	for receiver, block := range blocks {
		for extra, ok := range map[string]bool{
			"Public: true": false,
			"Public: true, AllowUnredactedPublic: true": true,
			"Public: false": true,
		} {
			testutil.UseConfig(t, config.Config{})
			old := core.ConfigFilePath
			t.Cleanup(func() { core.ConfigFilePath = old })
			core.ConfigFilePath = filepath.Join(t.TempDir(), "config.yaml")
			yaml := "Steps:\n  - Send:\n      " + receiver + ": {" + block + ", " + extra + "}\n"
			if err := os.WriteFile(core.ConfigFilePath, []byte(yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			warnings, err := config.LoadConfig()
			if (err == nil) != ok {
				t.Errorf("%s with %s: %v", receiver, extra, err)
			}
			if !ok && err != nil && !strings.Contains(err.Error(), "AllowUnredactedPublic") {
				t.Errorf("%s: the error does not say what to set: %v", receiver, err)
			}
			if strings.Contains(strings.Join(warnings, "\n"), "not a setting") {
				t.Errorf("%s: %s: %v", receiver, extra, warnings)
			}
		}
	}
}

// adsbdb does not allow its routes to be published: a public receiver gets
// none, however it is sent, and a private one in the same step still does.
func TestPublicReceiversGetNoADSBdbRoute(t *testing.T) {
	m, err := (annotators.ADSBdbAnnotator{Enabled: true, URL: testutil.ADSBdbServer(t).URL}).Annotate(core.NewStore(), testutil.FlightMessage("N00001", "DL0042"))
	if err != nil {
		t.Fatal(err)
	}
	const template = `type={{ index . "ADSBdbAnnotator.Aircraft.ICAOType" }} ` +
		`from={{ index . "ADSBdbAnnotator.Route.Origin.ICAOCode" }} credit={{ index . "ADSBdbAnnotator.Credit" }}`
	for name, c := range map[string]struct {
		publicWebhook, publicJSON bool
		delay                     string
	}{
		"public template":       {publicWebhook: true},
		"public every field":    {publicJSON: true},
		"delayed public sends":  {publicWebhook: true, publicJSON: true, delay: "10ms"},
		"private receivers get": {},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{})
			path := filepath.Join(t.TempDir(), "messages.jsonl")
			f, state := testutil.NewFakeServer(t), core.NewStore()
			// Before the directory goes, as it closes the file.
			t.Cleanup(state.Close)
			step := receivers.ReceiverStep{
				JSONLines: receivers.JSONLinesReceiver{Path: path,
					PublicPosting: core.PublicPosting{Public: c.publicJSON, AllowUnredactedPublic: true}, PublicationDelay: core.PublicationDelay{Delay: c.delay}},
				Webhook: receivers.WebHookReceiver{URL: f.URL, Method: "POST", PayloadGoTemplate: template,
					PublicPosting: core.PublicPosting{Public: c.publicWebhook, AllowUnredactedPublic: true}, PublicationDelay: core.PublicationDelay{Delay: c.delay}},
			}
			if err := step.Send(state, core.Delivery{Message: m, Step: 1}); err != nil {
				t.Fatal(err)
			}
			var body string
			select {
			case r := <-f.Requests:
				body = r.Body
			case <-time.After(5 * time.Second):
				t.Fatal("the webhook got nothing")
			}
			var line []byte
			for deadline := time.Now().Add(5 * time.Second); !strings.HasSuffix(string(line), "\n"); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("nothing was written")
				}
				line, _ = os.ReadFile(path)
			}

			if got := strings.Contains(body, "KAAA"); got == c.publicWebhook {
				t.Errorf("webhook, public %t: %s", c.publicWebhook, body)
			}
			if got := strings.Contains(string(line), "ADSBdbAnnotator.Route."); got == c.publicJSON {
				t.Errorf("JSONLines, public %t: %s", c.publicJSON, line)
			}
			for _, want := range []string{"type=EX10", "credit=Data: adsbdb"} {
				if !strings.Contains(body, want) {
					t.Errorf("the webhook lacks %q: %s", want, body)
				}
			}
			for _, want := range []string{"ADSBdbAnnotator.Aircraft.ICAOType", "ADSBdbAnnotator.Credit"} {
				if !strings.Contains(string(line), want) {
					t.Errorf("JSONLines lacks %s: %s", want, line)
				}
			}
			if m["ADSBdbAnnotator.Route.Origin.ICAOCode"] != "KAAA" {
				t.Error("the route was taken out of the step's own message")
			}
		})
	}
}
