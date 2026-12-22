package main

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime/multipart"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

// sentToDiscord sends m and returns the request body.
func sentToDiscord(t *testing.T, d DiscordReceiver, m APMessage) string {
	t.Helper()
	f := newFakeServer(t)
	d.URL = f.URL
	if err := send(d, newStore(), m); err != nil {
		t.Fatal(err)
	}
	return onlyRequest(t, f).Body
}

func decodeDiscord(t *testing.T, body string) (m DiscordWebhookMessage) {
	t.Helper()
	// With a file attached, the message is the form's payload_json.
	if first, _, isForm := strings.Cut(body, "\r\n"); isForm && strings.HasPrefix(first, "--") {
		form, err := multipart.NewReader(strings.NewReader(body), first[2:]).ReadForm(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		body = form.Value["payload_json"][0]
	}
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("%s: %s", err, body)
	}
	return m
}

func textMessage(text string) APMessage {
	return APMessage{ACARSProcessorPrefix + "MessageText": text}
}

// Radio text must not ping anyone.
func TestDiscordAllowsNoMentions(t *testing.T) {
	for name, d := range map[string]DiscordReceiver{"plain": {}, "embed": {Embed: true}} {
		body := sentToDiscord(t, d, textMessage("@everyone @here <@&1>"))
		if !strings.Contains(body, `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestDiscordTextCannotCloseTheFence(t *testing.T) {
	for _, text := range []string{"```x", "a````b", "`````"} {
		m := decodeDiscord(t, sentToDiscord(t, DiscordReceiver{FormatText: true}, textMessage(text)))
		if n := strings.Count(m.Content, "```"); n != 2 {
			t.Errorf("%q: %d fences, want 2: %q", text, n, m.Content)
		}
	}
}

func utf16Count(s string) int { return len(utf16.Encode([]rune(s))) }

func TestDiscordLengthLimits(t *testing.T) {
	long := strings.Repeat("A\U0001F6E9", 4000)
	m := textMessage(long)
	m[ACARSProcessorPrefix+"From"] = long
	for name, tc := range map[string]struct {
		d      DiscordReceiver
		footer bool
	}{
		"plain":          {DiscordReceiver{FormatText: true}, true},
		"embed":          {DiscordReceiver{Embed: true, FormatText: true}, true},
		"plain template": {DiscordReceiver{MessageGoTemplate: "{{ index . \"ACARSProcessor.MessageText\" }}"}, false},
		"embed template": {DiscordReceiver{Embed: true, MessageGoTemplate: "```{{ index . \"ACARSProcessor.MessageText\" }}```"}, false},
	} {
		got := decodeDiscord(t, sentToDiscord(t, tc.d, m))
		text, limit := got.Content, 2000
		if tc.d.Embed {
			e := got.Embeds[0]
			text, limit = e.Description, 4096
			if utf16Count(e.Title) > 256 || utf16Count(e.Title)+utf16Count(e.Description) > 6000 {
				t.Errorf("%s: title is %d long", name, utf16Count(e.Title))
			}
		}
		if n := utf16Count(text); n > limit {
			t.Errorf("%s: %d long, limit %d", name, n, limit)
		}
		if strings.Count(text, "```")%2 != 0 {
			t.Errorf("%s: a code block is left open", name)
		}
		if tc.footer && !strings.HasSuffix(text, footer) {
			t.Errorf("%s: the footer is gone: %q", name, text[len(text)-80:])
		}
		if !strings.Contains(text, "…") {
			t.Errorf("%s: no ellipsis", name)
		}
	}
}

func TestDiscordPayloadShape(t *testing.T) {
	m := textMessage("x")
	m[ACARSProcessorPrefix+"TailCode"] = "N00001"
	body := sentToDiscord(t, DiscordReceiver{Embed: true, EmbedColorFacetFields: []string{ACARSProcessorPrefix + "TailCode"}}, m)
	var payload struct {
		Embeds []map[string]any `json:"embeds"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	e := payload.Embeds[0]
	if _, ok := e["color"].(float64); !ok {
		t.Errorf("color is %#v, want a number", e["color"])
	}
	for _, key := range []string{"fields", "thumbnail", "url"} {
		if v, ok := e[key]; ok {
			t.Errorf("%s = %v, want it left out", key, v)
		}
	}
}

// Any type, or no value at all, in a colour or timestamp field must not panic.
func TestDiscordColourFromAnyField(t *testing.T) {
	field := ACARSProcessorPrefix + "AircraftDistanceNm"
	colour := func(value any) int {
		m := textMessage("x")
		if value != nil {
			m[field] = value
		}
		d := DiscordReceiver{Embed: true, EmbedColorGradientField: field}
		return decodeDiscord(t, sentToDiscord(t, d, m)).Embeds[0].Color
	}
	for _, value := range []any{50.2, int64(50), 50, uint64(50), "50"} {
		if got, want := colour(value), rgbForInt(50, nil); got != want {
			t.Errorf("%T: colour %d, want %d", value, got, want)
		}
	}
	// 0 is a value, and out of range values are clamped.
	for value, clamped := range map[float64]int{0: 1, -12.5: 1, 1e300: 100} {
		if got, want := colour(value), rgbForInt(clamped, nil); got != want {
			t.Errorf("%v: colour %d, want %d", value, got, want)
		}
	}
	for _, value := range []any{nil, "", "far", true, math.NaN()} {
		if got := colour(value); got != 0 {
			t.Errorf("%#v: colour %d, want none", value, got)
		}
	}
}

// Only the fields known to hold seconds are shown as times, whatever their type.
func TestDiscordTimestampOfAnyType(t *testing.T) {
	const acars, vdlm2 = "ACARSMessage.Timestamp", "VDLM2Message.VDL2.Timestamp.UnixTimestamp"
	m := APMessage{acars: int64(5), vdlm2: 6.0, ACARSProcessorPrefix + "UnixTimestamp": "soon", "D.Timestamp": nil}
	got := decodeDiscord(t, sentToDiscord(t, DiscordReceiver{FormatTimestamps: true}, m)).Content
	for _, want := range []string{"**" + acars + "**: <t:5:R>", "**" + vdlm2 + "**: <t:6:R>", "UnixTimestamp**: soon"} {
		if !strings.Contains(got, want) {
			t.Errorf("content lacks %q: %s", want, got)
		}
	}
}

func TestDiscordDefaultsNameRealFields(t *testing.T) {
	d := reflect.TypeOf(DiscordReceiver{})
	for field, want := range map[string]string{
		"EmbedColorFacetFields":   "[" + ACARSProcessorPrefix + "TailCode]",
		"EmbedColorGradientField": ACARSProcessorPrefix + "AircraftDistanceNm",
	} {
		f, _ := d.FieldByName(field)
		if got := f.Tag.Get("default"); got != want {
			t.Errorf("%s default = %q, want %q", field, got, want)
		}
	}
}

// useDiscordClock records the waits instead of sleeping.
func useDiscordClock(t *testing.T) *[]time.Duration {
	t.Helper()
	old := discordWait
	waits := &[]time.Duration{}
	discordWait = func(d time.Duration, _ <-chan struct{}) error {
		*waits = append(*waits, d)
		return nil
	}
	t.Cleanup(func() { discordWait = old })
	return waits
}

func discordServer(t *testing.T, status int, headers map[string]string) (*fakeServer, DiscordReceiver) {
	t.Helper()
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}
	return f, DiscordReceiver{URL: f.URL}
}

func TestDiscordWaitsBeforeItIsLimited(t *testing.T) {
	waits := useDiscordClock(t)
	f, d := discordServer(t, http.StatusNoContent, map[string]string{
		"X-RateLimit-Remaining":   "0",
		"X-RateLimit-Reset-After": "1.5",
	})
	state := newStore()
	for range 2 {
		if err := send(d, state, receivedMessage()); err != nil {
			t.Fatal(err) // 204 is success
		}
	}
	if len(*waits) != 1 || (*waits)[0] <= time.Second || (*waits)[0] > 1500*time.Millisecond {
		t.Errorf("waits = %v, want one of about 1.5s", *waits)
	}
	if n := len(f.all()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestDiscordDoesNotWaitWithRequestsLeft(t *testing.T) {
	waits := useDiscordClock(t)
	_, d := discordServer(t, http.StatusNoContent, map[string]string{
		"X-RateLimit-Remaining":   "4",
		"X-RateLimit-Reset-After": "1.5",
	})
	state := newStore()
	for range 2 {
		if err := send(d, state, receivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	if len(*waits) != 0 {
		t.Errorf("waits = %v, want none", *waits)
	}
}

// A 429 is returned with the time to wait, and a long wait is not slept through.
func TestDiscordRateLimited(t *testing.T) {
	waits := useDiscordClock(t)
	f, d := discordServer(t, http.StatusTooManyRequests, map[string]string{"Retry-After": "3600"})
	state := newStore()
	for range 2 {
		err := send(d, state, receivedMessage())
		var retriable *RetriableError
		if !errors.As(err, &retriable) || retriable.RetryAfter < 59*time.Minute {
			t.Fatalf("error = %v, want a RetriableError of an hour", err)
		}
	}
	if n := len(f.all()); n != 1 || len(*waits) != 0 {
		t.Errorf("%d requests and waits %v, want one request and no wait", n, *waits)
	}
}

// The title takes the sender from ACARSProcessor.From, not the flight number.
func TestDiscordTitleSender(t *testing.T) {
	for _, tc := range []struct {
		from, flight, want string
	}{
		{"Tower", "XX0001", "ACARS Message from Tower"},
		{"Aircraft", "", "ACARS Message from Aircraft"},
		{"", "XX0001", "ACARS Message"},
	} {
		m := textMessage("x")
		m[ACARSProcessorPrefix+"FlightNumber"] = tc.flight
		m["VDLM2Message.VDL2.AVLC.ACARS.FlightNumber"] = tc.flight
		if tc.from != "" {
			m[ACARSProcessorPrefix+"From"] = tc.from
		}
		got := decodeDiscord(t, sentToDiscord(t, DiscordReceiver{Embed: true}, m))
		if title := got.Embeds[0].Title; title != tc.want {
			t.Errorf("From %q, flight %q: title %q, want %q", tc.from, tc.flight, title, tc.want)
		}
	}
}

// A CPDLC message with long decoded JSON, and no SelectedFields or template,
// fits the embed limits without losing the short fields.
func TestDiscordLongDecodedFields(t *testing.T) {
	useConfig(t, Config{})
	long := `{"made_up":"` + strings.Repeat("A", 5000) + `"}`
	v := decodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"addr":"ABC001","type":"Aircraft"},"x25":{"cpdlc":`+long+`},"xid":`+long+
		`,"acars":{"reg":"N00001","msg_text":"MADE UP MESSAGE","arinc622":`+long+`}}}}`)
	a := decodeACARS(t, `{"tail":"N00001","text":"MADE UP MESSAGE","libacars":{"arinc622":`+long+`}}`)
	for name, m := range map[string]APMessage{"vdlm2": v.Prepare(), "acars": a.Prepare()} {
		for _, d := range []DiscordReceiver{{Embed: true, FormatText: true}, {FormatText: true}} {
			got := decodeDiscord(t, sentToDiscord(t, d, m))
			text, limit := got.Content, 2000
			if d.Embed {
				e := got.Embeds[0]
				text, limit = e.Description, 4096
				if len(e.Fields) != 0 || utf16Count(e.Title)+utf16Count(e.Description) > 6000 {
					t.Errorf("%s: %d fields, %d characters", name, len(e.Fields), utf16Count(e.Title)+utf16Count(e.Description))
				}
			}
			if n := utf16Count(text); n > limit {
				t.Errorf("%s, embed %v: %d characters, limit %d", name, d.Embed, n, limit)
			}
			for _, want := range []string{"MADE UP MESSAGE", "TailCode**: N00001"} {
				if !strings.Contains(text, want) {
					t.Errorf("%s, embed %v: %q was cut off", name, d.Embed, want)
				}
			}
		}
	}
}

// A post Discord took, with a reply that breaks off, is not posted again.
func TestDiscordUnreadableReplyIsAPost(t *testing.T) {
	noRetryWait(t)
	useConfig(t, Config{})
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		// Fewer bytes than announced, then the connection closes.
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{"id":`)
	}
	d := DiscordReceiver{URL: f.URL}
	if err := sendTo(newStore(), &d, Delivery{Message: receivedMessage(), Step: 1}); err != nil {
		t.Error(err)
	}
	if n := len(f.all()); n != 1 {
		t.Errorf("%d posts, want 1", n)
	}
}
