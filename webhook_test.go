package main

import (
	"strings"
	"testing"
)

func TestWebhookContentType(t *testing.T) {
	for name, tc := range map[string]struct {
		headers []WebHookReceiverHeaders
		want    string
	}{
		"unset": {nil, "application/json"},
		"set":   {[]WebHookReceiverHeaders{{Name: "content-type", Value: "text/plain"}}, "text/plain"},
	} {
		f := newFakeServer(t)
		w := WebHookReceiver{URL: f.URL, Method: "POST", Headers: tc.headers, PayloadGoTemplate: "{}"}
		if err := w.Send(receivedMessage()); err != nil {
			t.Fatal(err)
		}
		if got := onlyRequest(t, f).Header.Values("Content-Type"); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: Content-Type = %q", name, got)
		}
	}
}

// A JSON template that puts radio text in without json is reported when the
// config loads.
func TestWarnsOfUnescapedJSONTemplate(t *testing.T) {
	for template, warned := range map[string]bool{
		`{"text": "{{ index . "ACARSProcessor.MessageText" }}"}`:      true,
		`{"text": {{ json (index . "ACARSProcessor.MessageText") }}}`: false,
		`Text: {{ index . "ACARSProcessor.MessageText" }}`:            false,
	} {
		c := Config{Steps: []ProcessingStep{{Send: ReceiverStep{Webhook: WebHookReceiver{
			URL: "http://example.invalid", PayloadGoTemplate: template,
		}}}}}
		got := strings.Contains(strings.Join(stepWarnings(c), "\n"), "without json")
		if got != warned {
			t.Errorf("%s: warned = %v", template, got)
		}
	}
}
