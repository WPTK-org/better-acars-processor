package main

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// postServer answers as Discord and Mastodon do to a post, with its ID.
func postServer(t *testing.T) *fakeServer {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/hook" && r.URL.Query().Get("wait") != "true" {
			w.WriteHeader(http.StatusNoContent) // Discord says nothing unless asked
			return
		}
		_, _ = io.WriteString(w, `{"id":"123"}`)
	}
	return f
}

// The reference in the log takes the post down.
func TestTakedownFromTheLoggedReference(t *testing.T) {
	f := postServer(t)
	useConfig(t, Config{Steps: []ProcessingStep{{}, {Send: ReceiverStep{
		Discord:  DiscordReceiver{URL: f.URL + "/hook?thread_id=7"},
		Mastodon: MastodonReceiver{Server: f.URL, AccessToken: "made-up", PostGoTemplate: "x"},
		Webhook:  WebHookReceiver{URL: f.URL + "/other", Method: "POST", PayloadGoTemplate: "x"},
	}}}})
	logs := captureLogs(t)
	state := newStore()
	if err := config.Steps[1].Send.Send(state, Delivery{Message: receivedMessage(), Step: 2}); err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`2/[A-Za-z]+/123`).FindAllString(logs.String(), -1)
	if strings.Join(refs, " ") != "2/Discord/123 2/Mastodon/123" {
		t.Fatalf("references = %v in %s", refs, logs.String())
	}
	before := len(f.all())
	for _, ref := range refs {
		if err := takedown(state, ref); err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
	}
	var got []string
	for _, r := range f.all()[before:] {
		got = append(got, r.Method+" "+r.Path)
	}
	want := "DELETE /hook/messages/123,DELETE /api/v1/statuses/123"
	if strings.Join(got, ",") != want {
		t.Errorf("requests = %v, want %s", got, want)
	}
}

func TestDiscordURL(t *testing.T) {
	got, err := discordURL("https://example.invalid/api/webhooks/1/abc?thread_id=7", "messages/9", nil)
	if want := "https://example.invalid/api/webhooks/1/abc/messages/9?thread_id=7"; err != nil || got != want {
		t.Errorf("%q, %v, want %q", got, err, want)
	}
}

func TestTakedownRefused(t *testing.T) {
	f := newFakeServer(t)
	useConfig(t, Config{Steps: []ProcessingStep{{Send: ReceiverStep{
		Discord: DiscordReceiver{URL: f.URL},
		Webhook: WebHookReceiver{URL: f.URL},
	}}}})
	for ref, want := range map[string]string{
		"nonsense":          "not a takedown reference",
		"1/Discord/":        "not a takedown reference",
		"2/Discord/1":       "no step",
		"0/Discord/1":       "no step",
		"1/Nothing/1":       "no receiver",
		"1/Webhook/1":       "cannot be taken down",
		"1/Mastodon/1":      "has no Mastodon",
		"1/Discord/..":      "not a Discord message ID",
		"1/Discord/1/../..": "not a Discord message ID",
	} {
		if err := takedown(newStore(), ref); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", ref, err, want)
		}
	}
	if n := len(f.all()); n != 0 {
		t.Errorf("%d requests, want none", n)
	}
}

// While the file exists, public receivers are sent nothing; others are.
func TestPublicKillSwitch(t *testing.T) {
	public, private := newFakeServer(t), newFakeServer(t)
	useConfig(t, Config{})
	old := configFilePath
	t.Cleanup(func() { configFilePath = old })
	configFilePath = filepath.Join(t.TempDir(), "config.yaml")
	config.ACARSProcessorSettings.PublicKillSwitchFile = "stop"
	step := ReceiverStep{
		Discord: DiscordReceiver{URL: public.URL, PublicPosting: PublicPosting{Public: true, AllowUnredactedPublic: true}},
		Webhook: WebHookReceiver{URL: private.URL, Method: "POST", PayloadGoTemplate: "x"},
	}
	state, logs := newStore(), captureLogs(t)
	stop := filepath.Join(filepath.Dir(configFilePath), "stop")
	for _, on := range []bool{false, true, false} {
		if on {
			if err := os.WriteFile(stop, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		} else if err := os.RemoveAll(stop); err != nil {
			t.Fatal(err)
		}
		if err := step.Send(state, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
			t.Fatal(err)
		}
	}
	if got, others := len(public.all()), len(private.all()); got != 2 || others != 3 {
		t.Errorf("%d public and %d private requests, want 2 and 3", got, others)
	}
	if !strings.Contains(logs.String(), "kill switch") {
		t.Error("the skip was not logged")
	}
}
