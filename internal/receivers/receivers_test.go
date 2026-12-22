package receivers_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWebhookReceiver(t *testing.T) {
	f := testutil.NewFakeServer(t)
	w := receivers.WebHookReceiver{
		URL:               f.URL + "/hook",
		Method:            "PUT",
		Headers:           []receivers.WebHookReceiverHeaders{{Name: "X-Made-Up", Value: "yes"}},
		PayloadGoTemplate: `{"tail":"{{ index . "ACARSProcessor.TailCode" }}"}`,
	}
	if err := testutil.Send(w, core.NewStore(), testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	r := testutil.OnlyRequest(t, f)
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
	for name, w := range map[string]receivers.WebHookReceiver{
		"no URL":      {Method: "POST"},
		"server down": {URL: testutil.DownURL(t), Method: "POST", PayloadGoTemplate: "x"},
	} {
		if err := testutil.Send(w, core.NewStore(), testutil.ReceivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func discordPayload(t *testing.T, d receivers.DiscordReceiver) receivers.DiscordWebhookMessage {
	t.Helper()
	return testutil.DiscordPayloadOf(t, d, testutil.ReceivedMessage())
}

func TestDiscordReceiverPlain(t *testing.T) {
	m := discordPayload(t, receivers.DiscordReceiver{FormatText: true})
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
	m := discordPayload(t, receivers.DiscordReceiver{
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
	for name, d := range map[string]receivers.DiscordReceiver{
		"no URL":      {},
		"server down": {URL: testutil.DownURL(t)},
	} {
		if err := testutil.Send(d, core.NewStore(), testutil.ReceivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestMastodonReceiver(t *testing.T) {
	f := testutil.NewFakeServer(t)
	mr := receivers.MastodonReceiver{
		Server:         f.URL,
		AccessToken:    "made-up-token",
		Visibility:     "unlisted",
		PostGoTemplate: `Text: {{ index . "ACARSProcessor.MessageText" }}`,
	}
	if err := testutil.Send(mr, core.NewStore(), testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	r := testutil.OnlyRequest(t, f)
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
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "made up", http.StatusForbidden) }
	for name, mr := range map[string]receivers.MastodonReceiver{
		"no server":    {},
		"refused post": {Server: f.URL, PostGoTemplate: "x"},
	} {
		if err := testutil.Send(mr, core.NewStore(), testutil.ReceivedMessage()); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// The server would accept the message, so only the template can stop it.
func TestReceiversRefuseBadTemplate(t *testing.T) {
	for name, receiver := range map[string]func(url string) core.Receiver{
		"webhook": func(url string) core.Receiver {
			return receivers.WebHookReceiver{URL: url, Method: "POST", PayloadGoTemplate: "{{"}
		},
		"discord":  func(url string) core.Receiver { return receivers.DiscordReceiver{URL: url, MessageGoTemplate: "{{"} },
		"mastodon": func(url string) core.Receiver { return receivers.MastodonReceiver{Server: url, PostGoTemplate: "{{"} },
	} {
		t.Run(name, func(t *testing.T) {
			f := testutil.NewFakeServer(t)
			err := testutil.Send(receiver(f.URL), core.NewStore(), testutil.ReceivedMessage())
			if err == nil || !strings.Contains(err.Error(), "unclosed action") {
				t.Errorf("error = %v, want the template parse error", err)
			}
			if n := len(f.All()); n != 0 {
				t.Errorf("%d requests, want none", n)
			}
		})
	}
}

func TestReceiverStepCallsEveryReceiver(t *testing.T) {
	testutil.NoRetryWait(t)
	failing := testutil.NewFakeServer(t)
	failing.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }
	working := testutil.NewFakeServer(t)
	err := receivers.ReceiverStep{
		Discord:  receivers.DiscordReceiver{URL: failing.URL},
		Webhook:  receivers.WebHookReceiver{URL: working.URL, Method: "POST", PayloadGoTemplate: "x"},
		Mastodon: receivers.MastodonReceiver{Server: failing.URL, AccessToken: "made-up", PostGoTemplate: "x"},
	}.Send(core.NewStore(), core.Delivery{Message: testutil.ReceivedMessage()})
	if n := len(working.All()); n != 1 {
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
	f := testutil.NewFakeServer(t)
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"MessageText"] = "hi @someone and @other@example.invalid"
	err := testutil.Send(receivers.MastodonReceiver{Server: f.URL, PostGoTemplate: `@owner: {{ index . "ACARSProcessor.MessageText" }}`}, core.NewStore(), m)
	if err != nil {
		t.Fatal(err)
	}
	form, err := url.ParseQuery(testutil.OnlyRequest(t, f).Body)
	if err != nil {
		t.Fatal(err)
	}
	want := "@owner: hi @\u200bsomeone and @\u200bother@\u200bexample.invalid"
	if got := form.Get("status"); got != want {
		t.Errorf("status = %q, want %q", got, want)
	}
	if got := m[core.ACARSProcessorPrefix+"MessageText"]; got != "hi @someone and @other@example.invalid" {
		t.Errorf("the message was changed for later receivers: %q", got)
	}
}
