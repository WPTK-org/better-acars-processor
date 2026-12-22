package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestMatrixReceiver(t *testing.T) {
	f := newFakeServer(t)
	var paths []string
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.EscapedPath())
		_, _ = io.WriteString(w, `{"event_id":"$made/up+id"}`)
	}
	r := MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!room:example.invalid"}
	m := receivedMessage()
	m[ACARSProcessorPrefix+"MessageText"] = "@room <b>"
	id, err := r.Send(newStore(), Delivery{Message: m})
	if err != nil || id != "$made/up+id" {
		t.Fatalf("%q, %v", id, err)
	}
	for _, again := range []APMessage{m, receivedMessage()} {
		if err := send(r, newStore(), again); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Delete(newStore(), id); err != nil {
		t.Fatal(err)
	}
	const room = "/_matrix/client/v3/rooms/%21room:example.invalid"
	if !strings.HasPrefix(paths[0], room+"/send/m.room.message/") || paths[1] != paths[0] || paths[2] == paths[0] {
		t.Errorf("the transaction does not follow the message: %q", paths[:3])
	}
	if !strings.HasPrefix(paths[3], room+"/redact/$made%2Fup+id/") {
		t.Errorf("redact: %s", paths[3])
	}
	sent := f.all()[0]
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
	if err := r.Delete(newStore(), "../x"); err == nil {
		t.Error("deleted a post that is not an event ID")
	}
}

// A send that may have arrived is tried again, which the transaction makes safe.
func TestMatrixRetries(t *testing.T) {
	noRetryWait(t)
	useConfig(t, Config{})
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		if len(f.all()) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"event_id":"$1"}`)
	}
	r := MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!a:b"}
	if err := sendTo(newStore(), &r, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if got := f.all(); len(got) != 2 || got[0].Path != got[1].Path {
		t.Errorf("requests: %v", got)
	}
}

// The homeserver drops a repeated transaction, so two Matrix steps, and the
// same text received twice, each need their own. A message read back from the
// database keeps its transaction.
func TestMatrixTransactions(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"event_id":"$1"}`) }
	newTestDB(t)
	step := ReceiverStep{Matrix: MatrixReceiver{Homeserver: f.URL, AccessToken: "made-up", RoomID: "!a:b", MessageGoTemplate: "same"}}
	useConfig(t, Config{Steps: []ProcessingStep{{Send: step}, {Send: step}}})
	p := newPipeline(config.Steps, newStore())
	for _, id := range []uint{1, 2} {
		m := &ACARSMessage{MessageText: "made up"}
		if err := db.Create(m).Error; err != nil {
			t.Fatal(err)
		}
		p.process(APMessageQeueueItem{Message: m, APMessage: m.Prepare()})
		// Sent again after a restart.
		again, err := loadSaved(rowRef{id: id})
		if err != nil {
			t.Fatal(err)
		}
		p.process(again)
	}
	got := f.all()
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
