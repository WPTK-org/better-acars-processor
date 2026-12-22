package main

import (
	"encoding/json"
	"strings"
	"testing"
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
