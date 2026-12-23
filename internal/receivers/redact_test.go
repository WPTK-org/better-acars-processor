package receivers_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Nothing that identifies the aircraft is left anywhere in the message.
func TestRedactKeepsOnlyWhatIsSafe(t *testing.T) {
	for name, r := range map[string]receivers.RedactStep{
		"defaults":     {Enabled: true},
		"text removed": {Enabled: true, Text: "remove"},
		"hashed":       {Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"},
	} {
		original := testutil.SensitiveMessage()
		got := r.Apply(original)
		testutil.AssertNoSecrets(t, name, fmt.Sprint(map[string]any(got)))
		for key := range got {
			if !strings.HasPrefix(key, core.ACARSProcessorPrefix) {
				t.Errorf("%s: kept %s", name, key)
			}
		}
		if got[core.ACARSProcessorPrefix+"Label"] != "5Z" {
			t.Errorf("%s: label %v", name, got[core.ACARSProcessorPrefix+"Label"])
		}
		// The message it was made from is untouched.
		if original["ACARSMessage.AircraftTailCode"] != "N123AB" {
			t.Errorf("%s: changed the original", name)
		}
	}
}

func TestRedactTextAndHashes(t *testing.T) {
	p := core.ACARSProcessorPrefix
	text := p + "MessageText"
	if got := (receivers.RedactStep{Enabled: true, Text: "remove"}).Apply(testutil.SensitiveMessage()); got[text] != "" {
		t.Errorf("text = %v", got[text])
	}
	got := (receivers.RedactStep{Enabled: true}).Apply(testutil.SensitiveMessage())
	if s := got[text].(string); !strings.Contains(s, receivers.Redacted) || !strings.Contains(s, "CALL") {
		t.Errorf("text = %q", s)
	}
	if got[p+"TailCode"] != "" || got[p+"FlightNumber"] != "" {
		t.Errorf("identifiers: %v %v", got[p+"TailCode"], got[p+"FlightNumber"])
	}
	hashed := receivers.RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}
	a, b := hashed.Apply(testutil.SensitiveMessage()), hashed.Apply(testutil.SensitiveMessage())
	if a[p+"TailCode"] == "" || a[p+"TailCode"] != b[p+"TailCode"] {
		t.Errorf("hash: %v %v", a[p+"TailCode"], b[p+"TailCode"])
	}
	hashed.Salt = "another-salt-16-characters"
	if c := hashed.Apply(testutil.SensitiveMessage()); c[p+"TailCode"] == a[p+"TailCode"] {
		t.Error("the salt does not matter")
	}
	// Medical details take the whole text with them, as do your own patterns.
	testutil.CompiledPattern(t, `ACME-\d+`)
	for in, want := range map[string]string{
		"PAX IN SEAT 12A HAD A SEIZURE": receivers.Redacted,
		"REF ACME-7 OK":                 "REF " + receivers.Redacted + " OK",
		"NAME SMITH/JOHN":               "NAME " + receivers.Redacted,
		"PNR AB12CD":                    "PNR " + receivers.Redacted,
		"SEAT 12A":                      "SEAT " + receivers.Redacted,
		"PSN N35123W080456":             "PSN " + receivers.Redacted,
		"SEE HTTPS://X.INVALID/A":       "SEE " + receivers.Redacted,
		"REG G-ABCD AND N5001":          "REG " + receivers.Redacted + " AND " + receivers.Redacted,
		"CLIMB FL350 THANKS":            "CLIMB FL350 THANKS",
		"POS N3047.6 W08232.9/ALT":      "POS " + receivers.Redacted + "/ALT",
		"POS N2936.7W08303.4/FL":        "POS " + receivers.Redacted + "/FL",
		"LAT 35.21 LON -80.94":          "LAT " + receivers.Redacted + " LON " + receivers.Redacted,
		"LOG XYZ-2600-019":              "LOG " + receivers.Redacted + "-019",
	} {
		r := receivers.RedactStep{Enabled: true, Patterns: []string{`ACME-\d+`}}
		if got := r.RedactText(in, nil, nil); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// publicConfig is a config with a public Discord receiver in the last of steps.
func publicConfig(steps ...config.ProcessingStep) config.Config {
	steps[len(steps)-1].Send.Discord = receivers.DiscordReceiver{URL: "https://discord.com/api/webhooks/1/x", PublicPosting: core.PublicPosting{Public: true}}
	return config.Config{Steps: steps}
}

func TestPublicReceiverNeedsRedaction(t *testing.T) {
	on := receivers.RedactStep{Enabled: true}
	annotate := annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}
	digest := publicConfig(config.ProcessingStep{Redact: on})
	digest.Digest = config.DigestConfig{Schedule: "daily", Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{URL: "https://discord.com/api/webhooks/1/y", PublicPosting: core.PublicPosting{Public: true}}}}
	digest.ACARSProcessorSettings.Database.Enabled = true
	forward := config.Config{Steps: []config.ProcessingStep{{Redact: on, Send: receivers.ReceiverStep{Forward: receivers.ForwardReceiver{Address: "127.0.0.1:1", PublicPosting: core.PublicPosting{Public: true}}}}}}
	for name, c := range map[string]struct {
		config config.Config
		ok     bool
	}{
		"no redaction":                    {publicConfig(config.ProcessingStep{}), false},
		"switched off":                    {publicConfig(config.ProcessingStep{Redact: receivers.RedactStep{Text: "remove"}}), false},
		"same step":                       {publicConfig(config.ProcessingStep{Redact: on}), true},
		"an earlier step":                 {publicConfig(config.ProcessingStep{Redact: on}, config.ProcessingStep{}), true},
		"annotated before, same step":     {publicConfig(config.ProcessingStep{Annotate: annotate, Redact: on}), true},
		"annotated after":                 {publicConfig(config.ProcessingStep{Redact: on}, config.ProcessingStep{Annotate: annotate}), false},
		"annotated after, redacted again": {publicConfig(config.ProcessingStep{Redact: on}, config.ProcessingStep{Annotate: annotate, Redact: on}), true},
		"only after the receiver":         {config.Config{Steps: []config.ProcessingStep{publicConfig(config.ProcessingStep{}).Steps[0], {Redact: on}}}, false},
		"digest":                          {digest, false},
		"forwarding the raw line":         {forward, false},
	} {
		err := config.CheckOptions(c.config)
		if c.ok != (err == nil || !strings.Contains(err.Error(), "Public")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRedactSettingsAreChecked(t *testing.T) {
	for name, r := range map[string]receivers.RedactStep{
		"identifiers":           {Enabled: true, Identifiers: "keep"},
		"text":                  {Enabled: true, Text: "keep"},
		"hash without salt":     {Enabled: true, Identifiers: "hash"},
		"short salt":            {Enabled: true, Identifiers: "hash", Salt: "short"},
		"settings, not enabled": {Text: "remove"},
	} {
		if len(r.Info().Problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	c := config.Config{Steps: []config.ProcessingStep{{Redact: receivers.RedactStep{Enabled: true, Patterns: []string{"("}}}}}
	if config.CompileRegexes(c) == nil {
		t.Error("a bad pattern was accepted")
	}
}

// What each receiver is really sent, through the whole pipeline.
func TestRedactedPublicReceiverIsSentNothingElse(t *testing.T) {
	network := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	steps := []config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
			PublicPosting: core.PublicPosting{Public: true}, URL: network.URL, Method: "POST",
			PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`,
		}}},
	}
	s := core.NewStore()
	defer s.Close()
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{APMessage: testutil.SensitiveMessage(), Raw: []byte(`{"tail":"N123AB"}`)})
	testutil.AssertNoSecrets(t, "the webhook", testutil.OnlyRequest(t, network).Body)
}

// Whatever the config check allowed, a message that was not redacted is not
// sent to a public receiver.
func TestUnredactedIsNeverSentToAPublicReceiver(t *testing.T) {
	network := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	webhook := &receivers.WebHookReceiver{PublicPosting: core.PublicPosting{Public: true}, URL: network.URL, Method: "POST", PayloadGoTemplate: "x"}
	if err := receivers.SendTo(core.NewStore(), webhook, core.Delivery{Message: testutil.SensitiveMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if got := network.All(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// Selecting fields must not stop the message's own identifiers from being
// hidden in its text, and a registration an annotator found is hidden too.
func TestRedactKnowsIdentifiersThatWereNotSelected(t *testing.T) {
	network := testutil.NewFakeServer(t)
	testutil.UseConfig(t, config.Config{})
	core.Settings.ACARSHub.ACARS.SelectedFields = []string{core.ACARSProcessorPrefix + "MessageText"}
	message := &core.ACARSMessage{AircraftTailCode: "CFMUP", FlightNumber: "XY0042", MessageText: "SHIP CFMUP FLT 42 AT GATE, was xy99 near cfabc"}
	prepared := message.Prepare()
	steps := []config.ProcessingStep{{Redact: receivers.RedactStep{Enabled: true}, Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
		PublicPosting: core.PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}}}
	s := core.NewStore()
	defer s.Close()
	prepared["Made.Registration"] = "C-FABC"
	app.NewPipeline(steps, s).Process(core.APMessageQeueueItem{Message: message, APMessage: prepared})
	sent := testutil.OnlyRequest(t, network).Body
	for _, secret := range []string{"CFMUP", "42", "xy99", "cfabc"} {
		if strings.Contains(sent, secret) {
			t.Errorf("%q was sent: %s", secret, sent)
		}
	}
}

// A message from a ground station keeps its direction, which templates and the
// Discord title and colour read: "Ground station" is longer than "Aircraft".
func TestRedactKeepsGroundStationDirection(t *testing.T) {
	for _, from := range []string{core.FromAircraft, core.FromGroundStation} {
		m := testutil.SensitiveMessage()
		m[core.ACARSProcessorPrefix+"From"] = from
		got := receivers.RedactStep{Enabled: true}.Apply(m)
		if got[core.ACARSProcessorPrefix+"From"] != from {
			t.Errorf("From %q became %v", from, got[core.ACARSProcessorPrefix+"From"])
		}
	}
}

// Two decimals already say where the aircraft is to a kilometre.
func TestRedactPositionWithTwoDecimals(t *testing.T) {
	m := testutil.SensitiveMessage()
	m[core.ACARSProcessorPrefix+"MessageText"] = "12,M,0203,1,1,KAAA,30.50,-81.75,30.48,-81.72,35"
	got := receivers.RedactStep{Enabled: true}.Apply(m)[core.ACARSProcessorPrefix+"MessageText"].(string)
	for _, secret := range []string{"30.50", "81.75", "30.48", "81.72"} {
		if strings.Contains(got, secret) {
			t.Errorf("kept %s: %s", secret, got)
		}
	}
}
