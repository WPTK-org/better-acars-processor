package receivers_test

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func telegramServer(t *testing.T) *testutil.FakeServer {
	t.Helper()
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":42}}`)
	}
	old := receivers.TelegramAPI
	t.Cleanup(func() { receivers.TelegramAPI = old })
	receivers.TelegramAPI = f.URL
	return f
}

func TestTelegramReceiver(t *testing.T) {
	f := telegramServer(t)
	r := receivers.TelegramReceiver{
		BotToken: "1:made-up", ChatID: "-100", MessageThreadID: 7, ParseMode: "HTML",
		MessageGoTemplate: `<b>{{ index . "ACARSProcessor.MessageText" }}</b>`,
	}
	m := testutil.ReceivedMessage()
	m[core.ACARSProcessorPrefix+"MessageText"] = "@here <i> & co"
	id, err := r.Send(core.NewStore(), core.Delivery{Message: m})
	if err != nil || id != "42" {
		t.Fatalf("%q, %v", id, err)
	}
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true,"result":true}`)
	}
	if err := r.Delete(core.NewStore(), id); err != nil {
		t.Fatal(err)
	}
	requests := f.All()
	want := `{"chat_id":"-100","message_thread_id":7,"text":"<b>@` + "\u200b" + `here &lt;i&gt; &amp; co</b>","parse_mode":"HTML","link_preview_options":{"is_disabled":true}}`
	var got, wanted any
	if err := json.Unmarshal([]byte(requests[0].Body), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &wanted); err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(got)
	b, _ := json.Marshal(wanted)
	if requests[0].Path != "/bot1:made-up/sendMessage" || string(a) != string(b) {
		t.Errorf("%s %s", requests[0].Path, a)
	}
	if requests[1].Path != "/bot1:made-up/deleteMessage" || requests[1].Body != `{"chat_id":"-100","message_id":42}` {
		t.Errorf("%s %s", requests[1].Path, requests[1].Body)
	}
}

// A message too long for Telegram loses its markup rather than leave a tag open.
func TestTelegramLongMessage(t *testing.T) {
	r := receivers.TelegramReceiver{MessageGoTemplate: `<b>{{ index . "ACARSProcessor.MessageText" }}</b>`}
	text, mode, err := r.Text(core.APMessage{core.ACARSProcessorPrefix + "MessageText": strings.Repeat("<", 5000)})
	if err != nil || mode != "" || receivers.Utf16Len(text) > receivers.TelegramCharacters || !strings.HasPrefix(text, "<<<") {
		t.Errorf("mode %q, %d characters, %v", mode, receivers.Utf16Len(text), err)
	}
	// Within the limit once the markup is gone.
	text, mode, err = r.Text(core.APMessage{core.ACARSProcessorPrefix + "MessageText": strings.Repeat("<", 4096)})
	if err != nil || mode != "HTML" || !strings.HasPrefix(text, "<b>&lt;") {
		t.Errorf("mode %q, %v", mode, err)
	}
}

func TestTelegramErrors(t *testing.T) {
	f := telegramServer(t)
	r := receivers.TelegramReceiver{BotToken: "1:made-up-secret", ChatID: "1", MessageGoTemplate: "x"}
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"ok":false,"parameters":{"retry_after":9}}`)
	}
	err := testutil.Send(r, core.NewStore(), testutil.ReceivedMessage())
	var limited *core.RetriableError
	if !errors.As(err, &limited) || limited.RetryAfter != 9*time.Second {
		t.Errorf("%v", err)
	}
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"ok":false,"description":"Bad Request: chat not found"}`)
	}
	bad := testutil.Send(r, core.NewStore(), testutil.ReceivedMessage())
	receivers.TelegramAPI = testutil.DownURL(t)
	down := testutil.Send(r, core.NewStore(), testutil.ReceivedMessage())
	for _, err := range []error{err, bad, down} {
		if err == nil || strings.Contains(err.Error(), "made-up-secret") {
			t.Errorf("%v", err)
		}
	}
	if !strings.Contains(bad.Error(), "chat not found") {
		t.Error(bad)
	}
}

// A field the message lacks is left empty: Telegram refuses the tag that
// "<no value>" reads as.
func TestTelegramMissingField(t *testing.T) {
	r := receivers.TelegramReceiver{ParseMode: "HTML", MessageGoTemplate: `<b>{{ index . "Made.Up" }}</b> {{ .Gone }}`}
	text, _, err := r.Text(testutil.ReceivedMessage())
	if err != nil || text != "<b></b> " {
		t.Errorf("%q, %v", text, err)
	}
}
