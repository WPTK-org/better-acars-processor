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
		"defaults": {Enabled: true},
		"hashed":   {Enabled: true, Identifiers: "hash", Salt: "made-up-salt-16-characters"},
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

func TestRedactHashes(t *testing.T) {
	p := ACARSProcessorPrefix
	got := (RedactStep{Enabled: true}).apply(sensitiveMessage())
	if got[p+"TailCode"] != "" || got[p+"FlightNumber"] != "" || got[p+"MessageText"] != "" {
		t.Errorf("left: %v", got)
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
}

// What each receiver is really sent, through the whole pipeline.
func TestRedactedPublicReceiverIsSentNothingElse(t *testing.T) {
	network := newFakeServer(t)
	useConfig(t, Config{})
	steps := []ProcessingStep{
		{Redact: RedactStep{Enabled: true}},
		{Send: ReceiverStep{Webhook: WebHookReceiver{
			PublicPosting: PublicPosting{Public: true, AllowUnredactedPublic: true}, URL: network.URL, Method: "POST",
			PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`,
		}}},
	}
	s := newStore()
	defer s.close()
	newPipeline(steps, s).process(APMessageQeueueItem{APMessage: sensitiveMessage(), Raw: []byte(`{"tail":"N123AB"}`)})
	assertNoSecrets(t, "the webhook", onlyRequest(t, network).Body)
}
