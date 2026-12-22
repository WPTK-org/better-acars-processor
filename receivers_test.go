package main

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// receivedMessage is what every receiver test sends.
func receivedMessage() APMessage {
	return APMessage{
		ACARSProcessorPrefix + "TailCode":      "N00001",
		ACARSProcessorPrefix + "MessageText":   "MADE UP MESSAGE",
		ACARSProcessorPrefix + "FlightNumber":  "XX0001",
		ACARSProcessorPrefix + "ThumbnailLink": "https://example.invalid/thumb.jpg",
	}
}

// send sends m to one receiver, without the step around it.
func send(r Receiver, s *store, m APMessage) error {
	_, err := r.Send(s, Delivery{Message: m})
	return err
}

func onlyRequest(t *testing.T, f *fakeServer) fakeRequest {
	t.Helper()
	got := f.all()
	if len(got) != 1 {
		t.Fatalf("%d requests, want 1", len(got))
	}
	return got[0]
}

// downURL is a loopback URL with nothing listening on it.
func downURL(t *testing.T) string {
	f := newFakeServer(t)
	f.Close()
	return f.URL
}

func TestWebhookReceiver(t *testing.T) {
	f := newFakeServer(t)
	w := WebHookReceiver{
		URL:               f.URL + "/hook",
		Method:            "PUT",
		Headers:           []WebHookReceiverHeaders{{Name: "X-Made-Up", Value: "yes"}},
		PayloadGoTemplate: `{"tail":"{{ index . "ACARSProcessor.TailCode" }}"}`,
	}
	if err := send(w, newStore(), receivedMessage()); err != nil {
		t.Fatal(err)
	}
	r := onlyRequest(t, f)
	if r.Method != "PUT" || r.Path != "/hook" {
		t.Errorf("got %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("X-Made-Up"); got != "yes" {
		t.Errorf("header = %q", got)
	}
	if want := `{"tail":"N00001"}`; r.Body != want {
		t.Errorf("body = %q, want %q", r.Body, want)
	}
}

func TestWebhookReceiverErrors(t *testing.T) {
	for name, w := range map[string]WebHookReceiver{
		"no URL":      {Method: "POST"},
		"server down": {URL: downURL(t), Method: "POST", PayloadGoTemplate: "x"},
	} {
		if err := send(w, newStore(), receivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func discordPayload(t *testing.T, d DiscordReceiver) DiscordWebhookMessage {
	t.Helper()
	return discordPayloadOf(t, d, receivedMessage())
}

// discordPayloadOf sends message and returns what Discord was given.
func discordPayloadOf(t *testing.T, d DiscordReceiver, message APMessage) DiscordWebhookMessage {
	t.Helper()
	f := newFakeServer(t)
	d.URL = f.URL
	if err := send(d, newStore(), message); err != nil {
		t.Fatal(err)
	}
	r := onlyRequest(t, f)
	if r.Method != http.MethodPost {
		t.Errorf("method = %s", r.Method)
	}
	if got := r.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
	if got := r.Header.Get("User-Agent"); got != WebhookUserAgent {
		t.Errorf("User-Agent = %q", got)
	}
	var m DiscordWebhookMessage
	if err := json.Unmarshal([]byte(r.Body), &m); err != nil {
		t.Fatalf("%s: %s", err, r.Body)
	}
	return m
}

func TestDiscordReceiverPlain(t *testing.T) {
	m := discordPayload(t, DiscordReceiver{FormatText: true})
	if len(m.Embeds) != 0 {
		t.Errorf("%d embeds, want none", len(m.Embeds))
	}
	for _, want := range []string{"N00001", "```MADE UP MESSAGE```", "XX0001"} {
		if !strings.Contains(m.Content, want) {
			t.Errorf("content lacks %q: %s", want, m.Content)
		}
	}
}

func TestDiscordReceiverEmbed(t *testing.T) {
	m := discordPayload(t, DiscordReceiver{
		Embed:             true,
		MessageGoTemplate: `Text: {{ index . "ACARSProcessor.MessageText" }}`,
	})
	if len(m.Embeds) != 1 {
		t.Fatalf("%d embeds, want 1", len(m.Embeds))
	}
	e := m.Embeds[0]
	if !strings.HasPrefix(e.Title, "ACARS Message") {
		t.Errorf("title = %q", e.Title)
	}
	if e.Description != "Text: MADE UP MESSAGE" {
		t.Errorf("description = %q", e.Description)
	}
	if e.Thumbnail == nil || e.Thumbnail.URL != "https://example.invalid/thumb.jpg" {
		t.Errorf("thumbnail = %+v", e.Thumbnail)
	}
}

func TestDiscordReceiverErrors(t *testing.T) {
	for name, d := range map[string]DiscordReceiver{
		"no URL":      {},
		"server down": {URL: downURL(t)},
	} {
		if err := send(d, newStore(), receivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMastodonReceiver(t *testing.T) {
	f := newFakeServer(t)
	mr := MastodonReceiver{
		Server:         f.URL,
		AccessToken:    "made-up-token",
		Visibility:     "unlisted",
		PostGoTemplate: `Text: {{ index . "ACARSProcessor.MessageText" }}`,
	}
	if err := send(mr, newStore(), receivedMessage()); err != nil {
		t.Fatal(err)
	}
	r := onlyRequest(t, f)
	if r.Method != http.MethodPost || r.Path != "/api/v1/statuses" {
		t.Errorf("got %s %s", r.Method, r.Path)
	}
	if got := r.Header.Get("Authorization"); got != "Bearer made-up-token" {
		t.Errorf("Authorization = %q", got)
	}
	form, err := url.ParseQuery(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := form.Get("status"); got != "Text: MADE UP MESSAGE" {
		t.Errorf("status = %q", got)
	}
	if got := form.Get("visibility"); got != "unlisted" {
		t.Errorf("visibility = %q", got)
	}
}

func TestMastodonReceiverErrors(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "made up", http.StatusForbidden) }
	for name, mr := range map[string]MastodonReceiver{
		"no server":    {},
		"refused post": {Server: f.URL, PostGoTemplate: "x"},
	} {
		if err := send(mr, newStore(), receivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// The server would accept the message, so only the template can stop it.
func TestReceiversRefuseBadTemplate(t *testing.T) {
	for name, receiver := range map[string]func(url string) Receiver{
		"webhook": func(url string) Receiver {
			return WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "{{"}
		},
		"discord":  func(url string) Receiver { return DiscordReceiver{URL: url, MessageGoTemplate: "{{"} },
		"mastodon": func(url string) Receiver { return MastodonReceiver{Server: url, PostGoTemplate: "{{"} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeServer(t)
			err := send(receiver(f.URL), newStore(), receivedMessage())
			if err == nil || !strings.Contains(err.Error(), "unclosed action") {
				t.Errorf("error = %v, want the template parse error", err)
			}
			if n := len(f.all()); n != 0 {
				t.Errorf("%d requests, want none", n)
			}
		})
	}
}

func TestReceiverStepCallsEveryReceiver(t *testing.T) {
	noRetryWait(t)
	failing := newFakeServer(t)
	failing.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	working := newFakeServer(t)
	err := ReceiverStep{
		Discord:  DiscordReceiver{URL: failing.URL},
		Webhook:  WebHookReceiver{URL: working.URL, Method: "POST", PayloadGoTemplate: "x"},
		Mastodon: MastodonReceiver{Server: failing.URL, AccessToken: "made-up", PostGoTemplate: "x"},
	}.Send(newStore(), Delivery{Message: receivedMessage()})
	if n := len(working.all()); n != 1 {
		t.Errorf("the webhook got %d requests, want 1", n)
	}
	for _, name := range []string{"DiscordReceiver", "MastodonReceiver"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("error = %v, want it to name %s", err, name)
		}
	}
}

// Radio text must not mention anyone; the template's own text is left alone.
func TestMastodonMessageTextCannotMention(t *testing.T) {
	f := newFakeServer(t)
	m := receivedMessage()
	m[ACARSProcessorPrefix+"MessageText"] = "hi @someone and @other@example.invalid"
	err := send(MastodonReceiver{Server: f.URL, PostGoTemplate: `@owner: {{ index . "ACARSProcessor.MessageText" }}`}, newStore(), m)
	if err != nil {
		t.Fatal(err)
	}
	form, err := url.ParseQuery(onlyRequest(t, f).Body)
	if err != nil {
		t.Fatal(err)
	}
	want := "@owner: hi @\u200bsomeone and @\u200bother@\u200bexample.invalid"
	if got := form.Get("status"); got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got := m[ACARSProcessorPrefix+"MessageText"]; got != "hi @someone and @other@example.invalid" {
		t.Errorf("the message was changed for later receivers: %q", got)
	}
}
