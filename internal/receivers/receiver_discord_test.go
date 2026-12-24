package receivers_test

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// sentToDiscord sends m and returns the request body.
func sentToDiscord(t *testing.T, d receivers.DiscordReceiver, m core.APMessage) string {
	t.Helper()
	f := testutil.NewFakeServer(t)
	d.URL = f.URL
	if err := testutil.Send(d, core.NewStore(), m); err != nil {
		t.Fatal(err)
	}
	return testutil.OnlyRequest(t, f).Body
}

// Radio text must not ping anyone.
func TestDiscordAllowsNoMentions(t *testing.T) {
	for name, d := range map[string]receivers.DiscordReceiver{"plain": {}, "embed": {Embed: true}} {
		body := sentToDiscord(t, d, testutil.TextMessage("@everyone @here <@&1>"))
		if !strings.Contains(body, `"allowed_mentions":{"parse":[]}`) {
			t.Errorf("%s: %s", name, body)
		}
	}
}

func TestDiscordTextCannotCloseTheFence(t *testing.T) {
	for _, text := range []string{"```x", "a````b", "`````"} {
		m := testutil.DecodeDiscord(t, sentToDiscord(t, receivers.DiscordReceiver{FormatText: true}, testutil.TextMessage(text)))
		if n := strings.Count(m.Content, "```"); n != 2 {
			t.Errorf("%q: %d fences, want 2: %q", text, n, m.Content)
		}
	}
}

// A link whose field has no other name is given as its address: one with no text
// cannot be seen.
func TestDiscordLinkWithoutAName(t *testing.T) {
	m := core.APMessage{"WatchlistAnnotator.Link": "https://example.invalid/a", core.ACARSProcessorPrefix + "TrackingLink": "https://example.invalid/b"}
	got := testutil.DecodeDiscord(t, sentToDiscord(t, receivers.DiscordReceiver{}, m)).Content
	for _, want := range []string{"**WatchlistAnnotator.Link**: https://example.invalid/a\n", "[Tracking](https://example.invalid/b)"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}

// Radio text must not become a link that hides its address. The program's own
// links and a user's template are left as they are.
func TestDiscordTextCannotMakeALink(t *testing.T) {
	const made = "SEE [WEATHER](https://elsewhere.invalid) [1] (2)"
	const link = "https://example.invalid/N00001"
	m := testutil.TextMessage(made)
	m["ACARSMessage.MessageText"] = made
	m[core.ACARSProcessorPrefix+"TrackingLink"] = link
	for name, d := range map[string]receivers.DiscordReceiver{"plain": {}, "embed": {Embed: true}, "code": {FormatText: true}} {
		got := testutil.DecodeDiscord(t, sentToDiscord(t, d, m))
		text := got.Content
		if d.Embed {
			text = got.Embeds[0].Description
		}
		if strings.Contains(text, "[WEATHER](") || strings.Count(text, "SEE [WEATHER]\u200b(https://elsewhere.invalid) [1] (2)") != 2 {
			t.Errorf("%s: %q", name, text)
		}
		if !strings.Contains(text, "[Tracking]("+link+")") {
			t.Errorf("%s: the program's own link is gone: %q", name, text)
		}
	}
	own := receivers.DiscordReceiver{MessageGoTemplate: `[A]({{ index . "ACARSProcessor.TrackingLink" }}) {{ index . "ACARSProcessor.MessageText" }}`}
	if got, want := testutil.DecodeDiscord(t, sentToDiscord(t, own, m)).Content, "# ACARS Message\n[A]("+link+") "+made; got != want {
		t.Errorf("template: %q, want %q", got, want)
	}
}

func utf16Count(s string) int { return len(utf16.Encode([]rune(s))) }

func TestDiscordLengthLimits(t *testing.T) {
	long := strings.Repeat("A\U0001F6E9", 4000)
	m := testutil.TextMessage(long)
	m[core.ACARSProcessorPrefix+"From"] = long
	for name, tc := range map[string]struct {
		d      receivers.DiscordReceiver
		footer bool
	}{
		"plain":          {receivers.DiscordReceiver{FormatText: true}, true},
		"embed":          {receivers.DiscordReceiver{Embed: true, FormatText: true}, true},
		"plain template": {receivers.DiscordReceiver{MessageGoTemplate: "{{ index . \"ACARSProcessor.MessageText\" }}"}, false},
		"embed template": {receivers.DiscordReceiver{Embed: true, MessageGoTemplate: "```{{ index . \"ACARSProcessor.MessageText\" }}```"}, false},
	} {
		got := testutil.DecodeDiscord(t, sentToDiscord(t, tc.d, m))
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
		if tc.footer && !strings.HasSuffix(text, core.Footer) {
			t.Errorf("%s: the footer is gone: %q", name, text[len(text)-80:])
		}
		if !strings.Contains(text, "…") {
			t.Errorf("%s: no ellipsis", name)
		}
	}
}

func TestDiscordPayloadShape(t *testing.T) {
	m := testutil.TextMessage("x")
	m[core.ACARSProcessorPrefix+"TailCode"] = "N00001"
	body := sentToDiscord(t, receivers.DiscordReceiver{Embed: true, EmbedColorFacetFields: []string{core.ACARSProcessorPrefix + "TailCode"}}, m)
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
	field := core.ACARSProcessorPrefix + "AircraftDistanceNm"
	colour := func(value any) int {
		m := testutil.TextMessage("x")
		if value != nil {
			m[field] = value
		}
		d := receivers.DiscordReceiver{Embed: true, EmbedColorGradientField: field}
		return testutil.DecodeDiscord(t, sentToDiscord(t, d, m)).Embeds[0].Color
	}
	for _, value := range []any{50.2, int64(50), 50, uint64(50), "50"} {
		if got, want := colour(value), core.RgbForInt(50, nil); got != want {
			t.Errorf("%T: colour %d, want %d", value, got, want)
		}
	}
	// 0 is a value, and out of range values are clamped.
	for value, clamped := range map[float64]int{0: 1, -12.5: 1, 1e300: 100} {
		if got, want := colour(value), core.RgbForInt(clamped, nil); got != want {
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
	m := core.APMessage{acars: int64(5), vdlm2: 6.0, core.ACARSProcessorPrefix + "UnixTimestamp": "soon", "D.Timestamp": nil}
	got := testutil.DecodeDiscord(t, sentToDiscord(t, receivers.DiscordReceiver{FormatTimestamps: true}, m)).Content
	for _, want := range []string{"**" + acars + "**: <t:5:R>", "**" + vdlm2 + "**: <t:6:R>", "UnixTimestamp**: soon"} {
		if !strings.Contains(got, want) {
			t.Errorf("content lacks %q: %s", want, got)
		}
	}
}

func TestDiscordDefaultsNameRealFields(t *testing.T) {
	d := reflect.TypeOf(receivers.DiscordReceiver{})
	for field, want := range map[string]string{
		"EmbedColorFacetFields":   "[" + core.ACARSProcessorPrefix + "TailCode]",
		"EmbedColorGradientField": core.ACARSProcessorPrefix + "AircraftDistanceNm",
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
	old := receivers.DiscordWait
	waits := &[]time.Duration{}
	receivers.DiscordWait = func(d time.Duration, _ <-chan struct{}) error {
		*waits = append(*waits, d)
		return nil
	}
	t.Cleanup(func() { receivers.DiscordWait = old })
	return waits
}

func discordServer(t *testing.T, status int, headers map[string]string) (*testutil.FakeServer, receivers.DiscordReceiver) {
	t.Helper()
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}
	return f, receivers.DiscordReceiver{URL: f.URL}
}

func TestDiscordWaitsBeforeItIsLimited(t *testing.T) {
	waits := useDiscordClock(t)
	f, d := discordServer(t, http.StatusNoContent, map[string]string{
		"X-RateLimit-Remaining":   "0",
		"X-RateLimit-Reset-After": "1.5",
	})
	state := core.NewStore()
	for range 2 {
		if err := testutil.Send(d, state, testutil.ReceivedMessage()); err != nil {
			t.Fatal(err) // 204 is success
		}
	}
	if len(*waits) != 1 || (*waits)[0] <= time.Second || (*waits)[0] > 1500*time.Millisecond {
		t.Errorf("waits = %v, want one of about 1.5s", *waits)
	}
	if n := len(f.All()); n != 2 {
		t.Errorf("%d requests, want 2", n)
	}
}

func TestDiscordDoesNotWaitWithRequestsLeft(t *testing.T) {
	waits := useDiscordClock(t)
	_, d := discordServer(t, http.StatusNoContent, map[string]string{
		"X-RateLimit-Remaining":   "4",
		"X-RateLimit-Reset-After": "1.5",
	})
	state := core.NewStore()
	for range 2 {
		if err := testutil.Send(d, state, testutil.ReceivedMessage()); err != nil {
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
	state := core.NewStore()
	for range 2 {
		err := testutil.Send(d, state, testutil.ReceivedMessage())
		var retriable *core.RetriableError
		if !errors.As(err, &retriable) || retriable.RetryAfter < 59*time.Minute {
			t.Fatalf("error = %v, want a RetriableError of an hour", err)
		}
	}
	if n := len(f.All()); n != 1 || len(*waits) != 0 {
		t.Errorf("%d requests and waits %v, want one request and no wait", n, *waits)
	}
}

// The title takes the sender from ACARSProcessor.From, not the flight number.
func TestDiscordTitleSender(t *testing.T) {
	for _, tc := range []struct {
		from, flight, want string
	}{
		{"Ground station", "XX0001", "ACARS Message from Ground station"},
		{"Aircraft", "", "ACARS Message from Aircraft"},
		{"", "XX0001", "ACARS Message"},
	} {
		m := testutil.TextMessage("x")
		m[core.ACARSProcessorPrefix+"FlightNumber"] = tc.flight
		m["VDLM2Message.VDL2.AVLC.ACARS.FlightNumber"] = tc.flight
		if tc.from != "" {
			m[core.ACARSProcessorPrefix+"From"] = tc.from
		}
		got := testutil.DecodeDiscord(t, sentToDiscord(t, receivers.DiscordReceiver{Embed: true}, m))
		if title := got.Embeds[0].Title; title != tc.want {
			t.Errorf("From %q, flight %q: title %q, want %q", tc.from, tc.flight, title, tc.want)
		}
	}
}

// A CPDLC message with long decoded JSON, and no SelectedFields or template,
// fits the embed limits without losing the short fields.
func TestDiscordLongDecodedFields(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	long := `{"made_up":"` + strings.Repeat("A", 5000) + `"}`
	v := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"addr":"ABC001","type":"Aircraft"},"x25":{"cpdlc":`+long+`},"xid":`+long+
		`,"acars":{"reg":"N00001","msg_text":"MADE UP MESSAGE","arinc622":`+long+`}}}}`)
	a := testutil.DecodeACARS(t, `{"tail":"N00001","text":"MADE UP MESSAGE","libacars":{"arinc622":`+long+`}}`)
	for name, m := range map[string]core.APMessage{"vdlm2": v.Prepare(), "acars": a.Prepare()} {
		for _, d := range []receivers.DiscordReceiver{{Embed: true, FormatText: true}, {FormatText: true}} {
			got := testutil.DecodeDiscord(t, sentToDiscord(t, d, m))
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
	testutil.NoRetryWait(t)
	testutil.UseConfig(t, config.Config{})
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		// Fewer bytes than announced, then the connection closes.
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, `{"id":`)
	}
	d := receivers.DiscordReceiver{URL: f.URL}
	if err := receivers.SendTo(core.NewStore(), &d, core.Delivery{Message: testutil.ReceivedMessage(), Step: 1}); err != nil {
		t.Error(err)
	}
	if n := len(f.All()); n != 1 {
		t.Errorf("%d posts, want 1", n)
	}
}
