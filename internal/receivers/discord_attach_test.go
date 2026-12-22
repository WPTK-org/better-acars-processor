package main

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"
)

// discordUpload is the payload and the attached file of a request body.
func discordUpload(t *testing.T, r fakeRequest) (DiscordWebhookMessage, string) {
	t.Helper()
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" {
		t.Fatalf("Content-Type %q", r.Header.Get("Content-Type"))
	}
	var payload DiscordWebhookMessage
	var file string
	parts := multipart.NewReader(strings.NewReader(r.Body), params["boundary"])
	for {
		part, err := parts.NextPart()
		if errors.Is(err, io.EOF) {
			return payload, file
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(part)
		if err != nil {
			t.Fatal(err)
		}
		switch part.FormName() {
		case "payload_json":
			payload = decodeDiscord(t, string(data))
		case "files[0]":
			if part.FileName() != "message.txt" {
				t.Errorf("file name %q", part.FileName())
			}
			file = string(data)
		default:
			t.Errorf("part %q", part.FormName())
		}
	}
}

// A plain message too long for one post carries all of itself in a file.
func TestDiscordLongPlainMessageIsAttached(t *testing.T) {
	long := strings.Repeat("made up ", 400)
	m := textMessage(long)
	m["VDLM2Message.Last"] = "the end"
	for name, tc := range map[string]struct {
		d    DiscordReceiver
		want []string
	}{
		"fields":   {DiscordReceiver{}, []string{long, "**VDLM2Message.Last**: the end", footer}},
		"template": {DiscordReceiver{MessageGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}|end`}, []string{long + "|end"}},
	} {
		f := newFakeServer(t)
		tc.d.URL = f.URL
		if err := send(tc.d, newStore(), m); err != nil {
			t.Fatal(err)
		}
		r := onlyRequest(t, f)
		if r.Query != "wait=true" {
			t.Errorf("%s: query %q", name, r.Query)
		}
		payload, file := discordUpload(t, r)
		if utf16Count(payload.Content) > maxContent || !strings.Contains(payload.Content, "…") {
			t.Errorf("%s: content %q", name, payload.Content)
		}
		if payload.AllowedMentions.Parse == nil || !strings.Contains(r.Body, `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("%s: mentions are allowed", name)
		}
		for _, want := range tc.want {
			if !strings.Contains(file, want) {
				t.Errorf("%s: the file lacks %.40q", name, want)
			}
		}
	}
}

// Short messages and embeds are plain JSON, as before.
func TestDiscordShortAndEmbedAreNotAttached(t *testing.T) {
	long := strings.Repeat("made up ", 400)
	for name, tc := range map[string]struct {
		d    DiscordReceiver
		text string
	}{
		"short": {DiscordReceiver{}, "made up"},
		"exact": {DiscordReceiver{MessageGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}, strings.Repeat("a", maxContent-len("# ACARS Message\n"))},
		"embed": {DiscordReceiver{Embed: true}, long},
	} {
		f := newFakeServer(t)
		tc.d.URL = f.URL
		if err := send(tc.d, newStore(), textMessage(tc.text)); err != nil {
			t.Fatal(err)
		}
		if got := onlyRequest(t, f).Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("%s: Content-Type %q", name, got)
		}
	}
}

// A retry sends the whole body again.
func TestDiscordAttachmentIsSentAgain(t *testing.T) {
	useConfig(t, Config{})
	useDiscordClock(t)
	f := newFakeServer(t)
	d := DiscordReceiver{URL: f.URL}
	delays := retryDelays
	t.Cleanup(func() { retryDelays = delays })
	retryDelays = [3]time.Duration{}
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		if len(f.all()) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}
	if err := sendTo(newStore(), &d, Delivery{Message: textMessage(strings.Repeat("made up ", 400))}); err != nil {
		t.Fatal(err)
	}
	got := f.all()
	if len(got) != 2 {
		t.Fatalf("%d requests", len(got))
	}
	first, firstFile := discordUpload(t, got[0])
	again, file := discordUpload(t, got[1])
	if file != firstFile || file == "" || again.Content != first.Content {
		t.Errorf("the retry differs: %d and %d bytes", len(firstFile), len(file))
	}
}
