package receivers_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMatrixReceiver(t *testing.T) {
	f := testutil.NewFakeServer(t)
	var paths []string
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		_, _ = io.WriteString(w, `{"event_id":"$made/up+id"}`)
	}
	r := receivers.MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!room:example.invalid"}
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"MessageText"] = "@room <b>"
	id, err := r.Send(core.NewStore(), core.Delivery{Message: m})
	if err != nil || id != "$made/up+id" {
		t.Fatalf("%q, %v", id, err)
	}
	for _, again := range []core.APMessage{m, testutil.ReceivedMessage()} {
		if err := testutil.Send(r, core.NewStore(), again); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Delete(core.NewStore(), id); err != nil {
		t.Fatal(err)
	}
	const room = "/_matrix/client/v3/rooms/%21room:example.invalid"
	if !strings.HasPrefix(paths[0], room+"/send/m.room.message/") || paths[1] != paths[0] || paths[2] == paths[0] {
		t.Errorf("the transaction does not follow the message: %q", paths[:3])
	}
	if !strings.HasPrefix(paths[3], room+"/redact/$made%2Fup+id/") {
		t.Errorf("redact: %s", paths[3])
	}
	sent := f.All()[0]
	var got map[string]any
	if err := json.Unmarshal([]byte(sent.Body), &got); err != nil {
		t.Fatal(err)
	}
	if sent.Method != "PUT" || sent.Header.Get("Authorization") != "Bearer made-up" ||
		got["body"] != "N00001: @room <b>" || got["formatted_body"] != "<pre><code>N00001: @room &lt;b&gt;</code></pre>" {
		t.Errorf("%s %v", sent.Method, got)
	}
	if mentions, ok := got["m.mentions"].(map[string]any); !ok || len(mentions) != 0 {
		t.Errorf("m.mentions = %v", got["m.mentions"])
	}
	if err := r.Delete(core.NewStore(), "../x"); err == nil {
		t.Error("deleted a post that is not an event ID")
	}
}

// A send that may have arrived is tried again, which the transaction makes safe.
func TestMatrixRetries(t *testing.T) {
	testutil.NoRetryWait(t)
	testutil.UseConfig(t, config.Config{})
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if len(f.All()) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"event_id":"$1"}`)
	}
	r := receivers.MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!a:b"}
	if err := receivers.SendTo(core.NewStore(), &r, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if got := f.All(); len(got) != 2 || got[0].Path != got[1].Path {
		t.Errorf("requests: %v", got)
	}
}

// The homeserver says how long to wait in its reply, not in a header.
func TestMatrixWaitsAsLongAsItIsTold(t *testing.T) {
	testutil.Bubble(t, func(t *testing.T) {
		testutil.UseConfig(t, config.Config{})
		f := testutil.NewBubbleServer(t)
		var at []time.Time
		f.Respond = func(w http.ResponseWriter, _ *http.Request) {
			if at = append(at, time.Now()); len(at) == 1 {
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"errcode":"M_LIMIT_EXCEEDED","retry_after_ms":25000}`)
				return
			}
			_, _ = io.WriteString(w, `{"event_id":"$1"}`)
		}
		r := receivers.MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!a:b"}
		if err := receivers.SendTo(core.NewStore(), &r, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
		if len(at) != 2 || at[1].Sub(at[0]) != 25*time.Second {
			t.Errorf("asked at %v, want twice, 25 seconds apart", at)
		}
	})
}

// The homeserver drops a repeated transaction, so two Matrix steps, and the
// same text received twice, each need their own. A message read back from the
// database keeps its transaction.
func TestMatrixTransactions(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"event_id":"$1"}`) }
	testutil.NewTestDB(t)
	step := receivers.ReceiverStep{Matrix: receivers.MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!a:b", MessageGoTemplate: "same"}}
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Send: step}, {Send: step}}})
	p := app.NewPipeline(config.Active.Steps, core.NewStore())
	for _, id := range []uint{1, 2} {
		m := &core.ACARSMessage{MessageText: "made up"}
		if err := core.DB.Create(m).Error; err != nil {
			t.Fatal(err)
		}
		p.Process(core.APMessageQeueueItem{Message: m, SavedIn: core.OpenedDatabase(), APMessage: m.Prepare()})
		// Sent again after a restart.
		again, err := app.LoadSaved(core.RowRef{ID: id})
		if err != nil {
			t.Fatal(err)
		}
		p.Process(again)
	}
	got := f.All()
	if len(got) != 8 {
		t.Fatalf("%d requests, want 8", len(got))
	}
	distinct := map[string]bool{}
	for _, r := range got {
		distinct[r.Path] = true
	}
	if len(distinct) != 4 || got[0].Path != got[2].Path || got[1].Path != got[3].Path {
		t.Errorf("%d transactions: %v", len(distinct), got)
	}
}
