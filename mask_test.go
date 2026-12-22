package main

import (
	"strings"
	"testing"
)

// sentText is the text a public webhook is sent for m after redaction.
func sentText(t *testing.T, m *ACARSMessage, redact RedactStep, before ...ProcessingStep) string {
	t.Helper()
	network := newFakeServer(t)
	steps := append(before, ProcessingStep{Redact: redact, Send: ReceiverStep{Webhook: WebHookReceiver{
		PublicPosting: PublicPosting{Public: true}, URL: network.URL, Method: "POST",
		PayloadGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`,
	}}})
	s := newStore()
	defer s.close()
	newPipeline(steps, s).process(APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
	return onlyRequest(t, network).Body
}

func assertHidden(t *testing.T, text, sent string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(strings.ToUpper(sent), strings.ToUpper(secret)) {
			t.Errorf("%q: %q was sent: %q", text, secret, sent)
		}
	}
}

// Every mask looks at the text as received, so that one cannot hide part of
// what another would have recognised.
func TestMasksDoNotBreakEachOther(t *testing.T) {
	useConfig(t, Config{})
	for text, secrets := range map[string][]string{
		"AT N40.123 W073.456 OK":               {"40.", "073", "456"},
		"MAIL JO.XY123@EXAMPLE.COM OK":         {"JO.", "EXAMPLE"},
		"CALL 555-123-4567 OR +1 212 555 0123": {"555", "4567", "0123"},
	} {
		sent := sentText(t, &ACARSMessage{FlightNumber: "XY123", MessageText: text}, RedactStep{Enabled: true})
		assertHidden(t, text, sent, secrets...)
	}
}

