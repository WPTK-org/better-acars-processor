package receivers_test

import (
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// discordUpload is the payload and the attached file of a request body.
func discordUpload(t *testing.T, r testutil.FakeRequest) (receivers.DiscordWebhookMessage, string) {
	t.Helper()
	kind, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" {
		t.Fatalf("Content-Type %q", r.Header.Get("Content-Type"))
	}
	var payload receivers.DiscordWebhookMessage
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
			payload = testutil.DecodeDiscord(t, string(data))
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
	m := testutil.TextMessage(long)
	m["VDLM2Message.Last"] = "the end"
	for name, tc := range map[string]struct {
		d    receivers.DiscordReceiver
		want []string
	}{
		"fields":   {receivers.DiscordReceiver{}, []string{long, "**VDLM2Message.Last**: the end", core.Footer}},
		"template": {receivers.DiscordReceiver{MessageGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}|end`}, []string{long + "|end"}},
	} {
		f := testutil.NewFakeServer(t)
		tc.d.URL = f.URL
		if err := testutil.Send(tc.d, core.NewStore(), m); err != nil {
			t.Fatal(err)
		}
		r := testutil.OnlyRequest(t, f)
		if r.Query != "wait=true" {
			t.Errorf("%s: query %q", name, r.Query)
		}
		payload, file := discordUpload(t, r)
		if utf16Count(payload.Content) > receivers.MaxContent || !strings.Contains(payload.Content, "…") {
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
		d    receivers.DiscordReceiver
		text string
	}{
		"short": {receivers.DiscordReceiver{}, "made up"},
		"exact": {receivers.DiscordReceiver{MessageGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`}, strings.Repeat("a", receivers.MaxContent-len("# ACARS Message\n"))},
		"embed": {receivers.DiscordReceiver{Embed: true}, long},
	} {
		f := testutil.NewFakeServer(t)
		tc.d.URL = f.URL
		if err := testutil.Send(tc.d, core.NewStore(), testutil.TextMessage(tc.text)); err != nil {
			t.Fatal(err)
		}
		if got := testutil.OnlyRequest(t, f).Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("%s: Content-Type %q", name, got)
		}
	}
}

// A retry sends the whole body again.
func TestDiscordAttachmentIsSentAgain(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	useDiscordClock(t)
	f := testutil.NewFakeServer(t)
	d := receivers.DiscordReceiver{URL: f.URL}
	delays := core.RetryDelays
	t.Cleanup(func() { core.RetryDelays = delays })
	core.RetryDelays = [3]time.Duration{}
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if len(f.All()) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}
	if err := receivers.SendTo(core.NewStore(), &d, core.Delivery{Message: testutil.TextMessage(strings.Repeat("made up ", 400))}); err != nil {
		t.Fatal(err)
	}
	got := f.All()
	if len(got) != 2 {
		t.Fatalf("%d requests", len(got))
	}
	first, firstFile := discordUpload(t, got[0])
	again, file := discordUpload(t, got[1])
	if file != firstFile || file == "" || again.Content != first.Content {
		t.Errorf("the retry differs: %d and %d bytes", len(firstFile), len(file))
	}
}
