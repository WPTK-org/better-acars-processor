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
	// These do not send over HTTP, so there is no reply status to record:
	// Forward writes to a socket, JSONL to a file, MQTT talks to a broker.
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

// sendOnce sends d to r with a trace, and returns the tries of the row. The
// stop channel is closed, so that a failure that would be tried again ends the
// send after the one try.
func sendOnce(t *testing.T, r core.Receiver, m core.APMessage) []core.Try {
	t.Helper()
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: r.Name(), Result: core.ResultNotReached}})
	stop := make(chan struct{})
	close(stop)
	d := core.Delivery{Message: m, Trace: trace, Ref: &core.SendRef{T: trace, I: 0}, Stop: stop}
	_ = receivers.SendTo(core.NewStore(), r, d)
	return trace.Snapshot().Rows[0].Tries
}

// A refused request leaves its status on the failed try, whatever the reason.
func TestFailedReplyStatusIsOnTheTry(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, status := range []int{http.StatusInternalServerError, http.StatusTooManyRequests} {
		f := testutil.Answers(t, status, `{}`)
		for name, r := range map[string]core.Receiver{
			"Webhook": receivers.WebHookReceiver{URL: f.URL, PayloadGoTemplate: "x"},
			"Discord": receivers.DiscordReceiver{URL: f.URL},
		} {
			tries := sendOnce(t, r, testutil.ReceivedMessage())
			if len(tries) != 1 || tries[0].OK || tries[0].Status != status {
				t.Errorf("%s, %d: tries %+v, want one failed try with that status", name, status, tries)
			}
		}
	}
}

// A send of several requests keeps the status of the one that delivered the
// message, not of the login, the renewal or the map before it.
func TestStatusIsThatOfTheRequestThatDelivered(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	t.Run("Bluesky renews an expired session", func(t *testing.T) {
		f := testutil.NewFakeServer(t)
		posts := 0
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			switch strings.TrimPrefix(r.URL.Path, "/xrpc/com.atproto.") {
			case "server.createSession", "server.refreshSession":
				_, _ = io.WriteString(w, `{"accessJwt":"a","refreshJwt":"r","did":"did:plc:made-up"}`)
			default:
				if posts++; posts == 1 {
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(w, `{"error":"ExpiredToken"}`)
					return
				}
				w.WriteHeader(http.StatusAccepted)
				_, _ = io.WriteString(w, `{"uri":"at://did:plc:made-up/app.bsky.feed.post/3kmade"}`)
			}
		}
		r := &receivers.BlueskyReceiver{Service: f.URL, Identifier: "made-up.example", AppPassword: "made-up"}
		tries := sendTo(t, core.NewStore(), r, testutil.ReceivedMessage())
		// Login, the post that is refused, the renewal, the post again.
		if got := len(f.All()); got != 4 {
			t.Fatalf("%d requests, want 4: the expired session was not walked", got)
		}
		if len(tries) != 1 || !tries[0].OK || tries[0].Status != http.StatusAccepted {
			t.Errorf("tries %+v, want one ok try with the status of the post, 202", tries)
		}
	})
	t.Run("Mastodon with a map", func(t *testing.T) {
		f := testutil.NewFakeServer(t)
		f.Respond = func(w http.ResponseWriter, r *http.Request) {
			// The map is fetched with a status of its own; the library reads 200 only.
			if r.URL.Path == "/map" {
				w.WriteHeader(http.StatusNonAuthoritativeInfo)
				_, _ = io.WriteString(w, "made-up picture")
				return
			}
			_, _ = io.WriteString(w, `{"id":"1"}`)
		}
		r := receivers.MastodonReceiver{Server: f.URL, AccessToken: "made-up", PostGoTemplate: "x",
			StaticMap: receivers.StaticMap{MapURL: f.URL + "/map?lat={lat}&lon={lon}"}}
		tries := sendTo(t, core.NewStore(), r, positionMessage())
		paths := map[string]bool{}
		for _, q := range f.All() {
			paths[q.Path] = true
		}
		if !paths["/map"] || !paths["/api/v2/media"] || !paths["/api/v1/statuses"] {
			t.Fatalf("the send did not walk the map, the upload and the post: %v", paths)
		}
		if len(tries) != 1 || !tries[0].OK || tries[0].Status != http.StatusOK {
			t.Errorf("tries %+v, want one ok try with the status of the post, 200", tries)
		}
	})
}

func sendTo(t *testing.T, s *core.Store, r core.Receiver, m core.APMessage) []core.Try {
	t.Helper()
	trace := core.NewTrace()
	trace.Begin(core.TraceHead{}, []core.TraceRow{{StepID: "s1", Kind: core.KindSend, Module: r.Name(), Result: core.ResultNotReached}})
	d := core.Delivery{Message: m, Trace: trace, Ref: &core.SendRef{T: trace, I: 0}}
	if err := receivers.SendTo(s, r, d); err != nil {
		t.Fatal(err)
	}
	return trace.Snapshot().Rows[0].Tries
}
