package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// One login serves every post; an expired session is renewed, or made again.
func TestBlueskyReceiver(t *testing.T) {
	f := newFakeServer(t)
	var expire, refreshFails bool
	logins := 0
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		method := strings.TrimPrefix(r.URL.Path, "/xrpc/com.atproto.")
		switch {
		case method == "server.createSession":
			logins++
			_, _ = io.WriteString(w, `{"accessJwt":"access","refreshJwt":"refresh","did":"did:plc:made-up"}`)
		case method == "server.refreshSession" && !refreshFails:
			_, _ = io.WriteString(w, `{"accessJwt":"access2","refreshJwt":"refresh2","did":"did:plc:made-up"}`)
		case method == "server.refreshSession", expire:
			expire = false
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"ExpiredToken"}`)
		default:
			_, _ = io.WriteString(w, `{"uri":"at://did:plc:made-up/app.bsky.feed.post/3kabc"}`)
		}
	}
	r := BlueskyReceiver{Service: f.URL + "/", Identifier: "made-up.example", AppPassword: "made-up"}
	state := newStore()
	m := receivedMessage()
	m[ACARSProcessorPrefix+"MessageText"] = "@someone " + strings.Repeat("é", 400)
	id, err := r.Send(state, Delivery{Message: m})
	if err != nil || id != "3kabc" {
		t.Fatalf("%q, %v", id, err)
	}
	expire = true
	if err := send(r, state, receivedMessage()); err != nil {
		t.Fatal(err)
	}
	expire, refreshFails = true, true
	if err := r.Delete(state, id); err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, request := range f.all() {
		calls = append(calls, strings.TrimPrefix(request.Path, "/xrpc/com.atproto.")+" "+request.Header.Get("Authorization"))
	}
	want := []string{
		"server.createSession ",
		"repo.createRecord Bearer access",
		"repo.createRecord Bearer access",
		"server.refreshSession Bearer refresh",
		"repo.createRecord Bearer access2",
		"repo.getRecord Bearer access2",
		"server.refreshSession Bearer refresh2",
		"server.createSession ",
		"repo.getRecord Bearer access",
		"repo.deleteRecord Bearer access",
	}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") || logins != 2 {
		t.Errorf("%d logins, calls:\n%s", logins, strings.Join(calls, "\n"))
	}
	var post struct {
		Repo, Collection string
		Record           struct{ Text, CreatedAt string }
	}
	if err := json.Unmarshal([]byte(f.all()[1].Body), &post); err != nil {
		t.Fatal(err)
	}
	if post.Repo != "did:plc:made-up" || post.Collection != "app.bsky.feed.post" || post.Record.CreatedAt == "" ||
		utf8.RuneCountInString(post.Record.Text) != 300 || !strings.HasPrefix(post.Record.Text, "N00001: @\u200bsomeone ") {
		t.Errorf("%+v", post)
	}
	if err := r.Delete(state, "a/b"); err == nil {
		t.Error("deleted something that is not a record key")
	}
}

func TestBlueskyLoginRefused(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"AuthenticationRequired"}`)
	}
	err := send(BlueskyReceiver{Service: f.URL, Identifier: "a", AppPassword: "made-up-secret"}, newStore(), receivedMessage())
	if err == nil || !strings.Contains(err.Error(), "AuthenticationRequired") || strings.Contains(err.Error(), "made-up-secret") {
		t.Errorf("%v", err)
	}
}

// A login that may work a moment later is tried again: nothing was posted.
func TestBlueskyLoginIsRetried(t *testing.T) {
	noRetryWait(t)
	useConfig(t, Config{})
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		if len(f.all()) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, `{"accessJwt":"a","refreshJwt":"r","did":"did:plc:made-up","uri":"at://did:plc:made-up/app.bsky.feed.post/3kabc"}`)
	}
	r := BlueskyReceiver{Service: f.URL, Identifier: "a", AppPassword: "made-up"}
	if err := sendTo(newStore(), &r, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.all()); n != 3 {
		t.Errorf("%d requests, want two logins and a post", n)
	}
}

// A refused password is not tried again with every message: servers allow few
// logins.
func TestBlueskyRefusedLoginIsRemembered(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":"AuthenticationRequired"}`)
	}
	r := BlueskyReceiver{Service: f.URL, Identifier: "a", AppPassword: "made-up"}
	state := newStore()
	for range 3 {
		if err := send(r, state, receivedMessage()); err == nil || !strings.Contains(err.Error(), "AuthenticationRequired") {
			t.Fatalf("%v", err)
		}
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d logins, want 1", n)
	}
	// Once the cooldown is over.
	session := keep(state, blueskyKey{f.URL, "a", "made-up"}, func() *blueskySession { return nil })
	session.refusedUntil = time.Now()
	_ = send(r, state, receivedMessage())
	if n := len(f.all()); n != 2 {
		t.Errorf("%d logins, want 2", n)
	}
}

// The server says a delete worked whether or not there was a post, so it is
// looked for first.
func TestBlueskyDeleteMissingPost(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".getRecord") {
			q := r.URL.Query()
			if r.Method != http.MethodGet || q.Get("repo") != "did:plc:made-up" || q.Get("collection") != "app.bsky.feed.post" || q.Get("rkey") != "3gone" {
				t.Errorf("%s %s", r.Method, r.URL)
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"RecordNotFound"}`)
			return
		}
		_, _ = io.WriteString(w, `{"accessJwt":"a","refreshJwt":"r","did":"did:plc:made-up"}`)
	}
	err := BlueskyReceiver{Service: f.URL, Identifier: "a", AppPassword: "made-up"}.Delete(newStore(), "3gone")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("%v", err)
	}
	if n := len(f.all()); n != 2 {
		t.Errorf("%d requests, want a login and a look", n)
	}
}
