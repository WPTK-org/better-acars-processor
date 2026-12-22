package receivers_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Every receiver that sends over HTTP leaves the status of the reply that
// delivered the message on its successful try, without code of its own. A new
// receiver of the step must be added here, or named as one that sends no HTTP.
func TestEveryHTTPReceiverRecordsStatus(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	f := testutil.NewFakeServer(t)
	// One reply that every receiver can read. The Bluesky login is answered
	// differently from the post, and it comes first, so the post's status is the
	// one left (the core test covers that the last status noted wins).
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusAccepted
		if strings.HasSuffix(r.URL.Path, "createSession") {
			status = http.StatusOK
		}
		// Mastodon's library accepts nothing but 200.
		if strings.HasPrefix(r.URL.Path, "/api/v1/") {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":42},"event_id":"$made-up","id":"1","accessJwt":"a","refreshJwt":"r","did":"did:plc:made-up","uri":"at://did:plc:made-up/app.bsky.feed.post/3kmade"}`)
	}
	oldAPI := receivers.TelegramAPI
	t.Cleanup(func() { receivers.TelegramAPI = oldAPI })
	receivers.TelegramAPI = f.URL
	testutil.UseNewRelicAt(t, f.URL)

	cases := map[string]struct {
		receiver core.Receiver
		want     int
	}{
		"AppriseReceiver":  {receivers.AppriseReceiver{URL: f.URL, ConfigKey: "made-up"}, http.StatusAccepted},
		"BlueskyReceiver":  {receivers.BlueskyReceiver{Service: f.URL, Identifier: "made-up.example", AppPassword: "made-up"}, http.StatusAccepted},
		"DiscordReceiver":  {receivers.DiscordReceiver{URL: f.URL}, http.StatusAccepted},
		"MastodonReceiver": {receivers.MastodonReceiver{Server: f.URL, AccessToken: "made-up"}, http.StatusOK},
		"MatrixReceiver":   {receivers.MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!room:example.invalid"}, http.StatusAccepted},
		"NewRelicReceiver": {receivers.NewRelicReceiver{APIKey: "made-up"}, http.StatusAccepted},
		"TelegramReceiver": {receivers.TelegramReceiver{BotToken: "1:made-up", ChatID: "-100"}, http.StatusAccepted},
		"WebHookReceiver":  {receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"}, http.StatusAccepted},
	}
	// These do not send over HTTP, so there is no reply status to record.
	noHTTP := map[string]bool{"ForwardReceiver": true, "JSONLinesReceiver": true, "MQTTReceiver": true}

	for _, module := range new(receivers.ReceiverStep).Modules() {
		name := module.Name()
		c, ok := cases[name]
		switch {
		case noHTTP[name]:
			continue
		case !ok:
			t.Errorf("%s is not in this test: add it, or name it as one that does not send over HTTP", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			trace := core.NewTrace()
			trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: name, Result: core.ResultNotReached}})
			d := core.Delivery{Message: testutil.ReceivedMessage(), Trace: trace, Ref: &core.SendRef{T: trace, I: 0}}
			if err := receivers.SendTo(core.NewStore(), c.receiver, d); err != nil {
				t.Fatal(err)
			}
			tries := trace.Snapshot().Rows[0].Tries
			if len(tries) != 1 || !tries[0].OK || tries[0].Status != c.want {
				t.Errorf("tries %+v, want one with status %d", tries, c.want)
			}
		})
	}
}
