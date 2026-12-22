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
		if err := send(w, newStore(), receivedMessage()); err != nil {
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

// Any field can show that a template leaves out json, and a number may be put
// in without it.
func TestWarnsOfUnescapedJSONWithAnyField(t *testing.T) {
	useConfig(t, Config{})
	for template, warned := range map[string]bool{
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}, "t": "{{ index . "ACARSProcessor.MessageText" }}"}`:    true,
		`{"text": "{{ index . "ACARSMessage.MessageText" }}"}`:                                                     true,
		`{"text": "{{ index . "VDLM2Message.VDL2.AVLC.ACARS.MessageText" }}"}`:                                     true,
		`{"reg": "{{ index . "Tar1090Annotator.Registration" }}"}`:                                                 true,
		`{"squawk": "{{ index . "ADSBExchangeAnnotator.Aircraft.[0].Squawk" }}"}`:                                  true,
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}}`:                                                       false,
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}, "t": {{ json (index . "ACARSMessage.MessageText") }}}`: false,
		`{"km": {{ index . "Tar1090Annotator.GsFIXME" }}, "at": {{ index . "ACARSProcessor.UnixTimestamp" }}}`:     false,
	} {
		if got := unescapedJSON("test", template); got != warned {
			t.Errorf("%s: warned = %v", template, got)
		}
	}
}

// Links and the ISO time are made by the program and cannot hold a quote or a
// line break, so a template may put them in without json.
func TestNoWarningForFieldsTheProgramMakes(t *testing.T) {
	useConfig(t, Config{})
	for _, field := range []string{
		"TrackingLink", "PhotosLink", "ACARSDramaTailNumberLink", "TranslateLink",
		"ThumbnailLink", "ImageLink", "ReceivedAtISO8601",
	} {
		template := `{"v": "{{ index . "ACARSProcessor.` + field + `" }}"}`
		if unescapedJSON("test", template) {
			t.Errorf("%s: warned", field)
		}
	}
}
