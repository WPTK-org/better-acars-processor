package main

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf16"
)

// sentToDiscord sends m and returns the request body.
func sentToDiscord(t *testing.T, d DiscordReceiver, m APMessage) string {
	t.Helper()
	f := newFakeServer(t)
	d.URL = f.URL
	if err := d.Send(m); err != nil {
		t.Fatal(err)
	}
	return onlyRequest(t, f).Body
}

func decodeDiscord(t *testing.T, body string) (m DiscordWebhookMessage) {
	t.Helper()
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
