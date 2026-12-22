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
