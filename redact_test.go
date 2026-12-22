package main

import (
	"fmt"
	"strings"
	"testing"
)

// A message with something of each kind that must not get out.
func sensitiveMessage() APMessage {
	m := ACARSMessage{
		AircraftTailCode: ".N123AB", FlightNumber: "XY0042", ICAO: "ABC123", Label: "5Z", Timestamp: 1_700_000_000,
		FrequencyMHz: 131.55, StationID: "MADE-UP-STATION", MessageNumber: "M01A",
		MessageText: "CAPT JONES EMP 123456 ON XY42 N123AB CALL 555-123-4567 OR A.B@EXAMPLE.COM",
		Libacars:    `{"arinc622":{"secret":"SECRETDECODE"}}`,
	}.Prepare()
	m["Tar1090Annotator.Registration"] = "N123AB"
	m["Tar1090Annotator.Tar1090Link"] = "http://example.invalid/?icao=abc123"
	m[ACARSProcessorPrefix+"AircraftLatitude"] = 35.5
	m[ACARSProcessorPrefix+"ThumbnailLink"] = "https://example.invalid/N123AB.jpg"
	return m
}

var secretsOfTheMessage = []string{
	"JONES", "123456", "XY0042", "XY42", "N123AB", "555-123-4567", "A.B@EXAMPLE.COM", "ABC123", "abc123",
	"SECRETDECODE", "MADE-UP-STATION", "example.invalid", "35.5",
}

func assertNoSecrets(t *testing.T, what, sent string) {
	t.Helper()
	upper := strings.ToUpper(sent)
	for _, secret := range secretsOfTheMessage {
		if strings.Contains(upper, strings.ToUpper(secret)) {
			t.Errorf("%s has %q: %s", what, secret, sent)
		}
	}
}

// Nothing that identifies the aircraft is left anywhere in the message.
func TestRedactKeepsOnlyWhatIsSafe(t *testing.T) {
	for name, r := range map[string]RedactStep{
		"defaults":     {Enabled: true},
		"text removed": {Enabled: true, Text: "remove"},
		"hashed":       {Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"},
	} {
		original := sensitiveMessage()
		got := r.apply(original)
		assertNoSecrets(t, name, fmt.Sprint(map[string]any(got)))
		for key := range got {
			if !strings.HasPrefix(key, ACARSProcessorPrefix) {
				t.Errorf("%s: kept %s", name, key)
			}
		}
		if got[ACARSProcessorPrefix+"Label"] != "5Z" {
			t.Errorf("%s: label %v", name, got[ACARSProcessorPrefix+"Label"])
		}
		// The message it was made from is untouched.
		if original["ACARSMessage.AircraftTailCode"] != "N123AB" {
			t.Errorf("%s: changed the original", name)
		}
	}
}

func TestRedactTextAndHashes(t *testing.T) {
	p := ACARSProcessorPrefix
	text := p + "MessageText"
	if got := (RedactStep{Enabled: true, Text: "remove"}).apply(sensitiveMessage()); got[text] != "" {
		t.Errorf("text = %v", got[text])
	}
	got := (RedactStep{Enabled: true}).apply(sensitiveMessage())
	if s := got[text].(string); !strings.Contains(s, redacted) || !strings.Contains(s, "CALL") {
		t.Errorf("text = %q", s)
	}
	if got[p+"TailCode"] != "" || got[p+"FlightNumber"] != "" {
		t.Errorf("identifiers: %v %v", got[p+"TailCode"], got[p+"FlightNumber"])
	}
	hashed := RedactStep{Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"}
	a, b := hashed.apply(sensitiveMessage()), hashed.apply(sensitiveMessage())
	if a[p+"TailCode"] == "" || a[p+"TailCode"] != b[p+"TailCode"] {
		t.Errorf("hash: %v %v", a[p+"TailCode"], b[p+"TailCode"])
	}
	hashed.Salt = "another-salt-16-characters"
	if c := hashed.apply(sensitiveMessage()); c[p+"TailCode"] == a[p+"TailCode"] {
		t.Error("the salt does not matter")
	}
	// Medical details take the whole text with them, as do your own patterns.
	compiledPattern(t, `ACME-\d+`)
	for in, want := range map[string]string{
		"PAX IN SEAT 12A HAD A SEIZURE": redacted,
		"REF ACME-7 OK":                 "REF " + redacted + " OK",
		"NAME SMITH/JOHN":               "NAME " + redacted,
		"PNR AB12CD":                    "PNR " + redacted,
		"SEAT 12A":                      "SEAT " + redacted,
		"PSN N35123W080456":             "PSN " + redacted,
		"SEE HTTPS://X.INVALID/A":       "SEE " + redacted,
		"REG G-ABCD AND N5001":          "REG " + redacted + " AND " + redacted,
		"CLIMB FL350 THANKS":            "CLIMB FL350 THANKS",
		"POS N3047.6 W08232.9/ALT":      "POS " + redacted + "/ALT",
		"POS N2936.7W08303.4/FL":        "POS " + redacted + "/FL",
		"LAT 35.21 LON -80.94":          "LAT " + redacted + " LON " + redacted,
		"LOG XYZ-2600-019":              "LOG " + redacted + "-019",
	} {
		r := RedactStep{Enabled: true, Patterns: []string{`ACME-\d+`}}
		if got := r.redactText(in, nil); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

// publicConfig is a config with a public Discord receiver in the last of steps.
func publicConfig(steps ...ProcessingStep) Config {
	steps[len(steps)-1].Send.Discord = DiscordReceiver{URL: "https://discord.com/api/webhooks/1/x", PublicPosting: PublicPosting{Public: true}}
	return Config{Steps: steps}
}

func TestPublicReceiverNeedsRedaction(t *testing.T) {
	on := RedactStep{Enabled: true}
	annotate := AnnotateStep{Label: LabelAnnotator{Enabled: true}}
	digest := publicConfig(ProcessingStep{Redact: on})
	digest.Digest = DigestConfig{Schedule: "daily", Send: ReceiverStep{Discord: DiscordReceiver{URL: "https://discord.com/api/webhooks/1/y", PublicPosting: PublicPosting{Public: true}}}}
	digest.ACARSProcessorSettings.Database.Enabled = true
	forward := Config{Steps: []ProcessingStep{{Redact: on, Send: ReceiverStep{Forward: ForwardReceiver{Address: "127.0.0.1:1", PublicPosting: PublicPosting{Public: true}}}}}}
	for name, c := range map[string]struct {
		config Config
		ok     bool
	}{
		"no redaction":                    {publicConfig(ProcessingStep{}), false},
		"switched off":                    {publicConfig(ProcessingStep{Redact: RedactStep{Text: "remove"}}), false},
		"same step":                       {publicConfig(ProcessingStep{Redact: on}), true},
		"an earlier step":                 {publicConfig(ProcessingStep{Redact: on}, ProcessingStep{}), true},
		"annotated before, same step":     {publicConfig(ProcessingStep{Annotate: annotate, Redact: on}), true},
		"annotated after":                 {publicConfig(ProcessingStep{Redact: on}, ProcessingStep{Annotate: annotate}), false},
		"annotated after, redacted again": {publicConfig(ProcessingStep{Redact: on}, ProcessingStep{Annotate: annotate, Redact: on}), true},
		"only after the receiver":         {Config{Steps: []ProcessingStep{publicConfig(ProcessingStep{}).Steps[0], {Redact: on}}}, false},
		"digest":                          {digest, false},
		"forwarding the raw line":         {forward, false},
	} {
		err := checkOptions(c.config)
		if c.ok != (err == nil || !strings.Contains(err.Error(), "Public")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRedactSettingsAreChecked(t *testing.T) {
	for name, r := range map[string]RedactStep{
		"identifiers":           {Enabled: true, Identifiers: "keep"},
		"text":                  {Enabled: true, Text: "keep"},
		"hash without salt":     {Enabled: true, Identifiers: "hash"},
		"short salt":            {Enabled: true, Identifiers: "hash", Salt: "short"},
		"settings, not enabled": {Text: "remove"},
	} {
		if len(r.info().problems) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	c := Config{Steps: []ProcessingStep{{Redact: RedactStep{Enabled: true, Patterns: []string{"("}}}}}
	if compileRegexes(c) == nil {
		t.Error("a bad pattern was accepted")
	}
}

// What each receiver is really sent, through the whole pipeline.
func TestRedactedPublicReceiverIsSentNothingElse(t *testing.T) {
	network := newFakeServer(t)
	useConfig(t, Config{})
	steps := []ProcessingStep{
		{Redact: RedactStep{Enabled: true}},
		{Send: ReceiverStep{Webhook: WebHookReceiver{
			PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST",
			PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`,
		}}},
	}
	s := newStore()
	defer s.close()
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: sensitiveMessage(), Raw: []byte(`{"tail":"N123AB"}`)})
	assertNoSecrets(t, "the webhook", onlyRequest(t, network).Body)
}

// Whatever the config check allowed, a message that was not redacted is not
// sent to a public receiver.
func TestUnredactedIsNeverSentToAPublicReceiver(t *testing.T) {
	network := newFakeServer(t)
	useConfig(t, Config{})
	webhook := &WebHookReceiver{PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST", PayloadGoTemplate: "x"}
	if err := sendTo(newStore(), webhook, Delivery{Message: sensitiveMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if got := network.all(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// Selecting fields must not stop the message's own identifiers from being
// hidden in its text, and a registration an annotator found is hidden too.
func TestRedactKnowsIdentifiersThatWereNotSelected(t *testing.T) {
	network := newFakeServer(t)
	useConfig(t, Config{})
	config.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = []string{ACARSProcessorPrefix + "MessageText"}
	message := &ACARSMessage{AircraftTailCode: "CFMUP", FlightNumber: "XY0042", MessageText: "SHIP CFMUP FLT 42 AT GATE, was xy99 near cfabc"}
	prepared := message.Prepare()
	steps := []ProcessingStep{{Redact: RedactStep{Enabled: true}, Send: ReceiverStep{Webhook: WebHookReceiver{
		PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}}}
	s := newStore()
	defer s.close()
	prepared["Made.Registration"] = "C-FABC"
	newPipeline(steps, s).process(APMessageQeueueItem{Message: message, APMessage: prepared})
	sent := onlyRequest(t, network).Body
	for _, secret := range []string{"CFMUP", "42", "xy99", "cfabc"} {
		if strings.Contains(sent, secret) {
			t.Errorf("%q was sent: %s", secret, sent)
		}
	}
}
