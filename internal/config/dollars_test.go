package config_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
)

// A text with $ in it, sent by a page, is the text the program is given, and what
// the page is shown.
func TestDollarsInATextFromThePage(t *testing.T) {
	const running = "Steps:\n  - Send:\n      MQTT: {Broker: 'mqtt://b.invalid:1', Username: u, ClientID: x}\n"
	at := func(name, value string) config.Op {
		return config.Op{Op: "set", Path: []any{"Steps", 0, "Send", "MQTT", name}, Value: value}
	}
	for _, text := range []string{"$", "$$", "$$$", "$$$$", "ab$$cd", "ab$cd", "$$ab$$$", "$NAME", "$$NAME", "a$$b\nc$$$d", "$}$$"} {
		got, err := config.ApplyOps([]byte(running), nil, nil, []config.Op{at("Password", text), at("ClientID", text)}, t.TempDir())
		if err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		c, _, err := load(t, string(got.Data))
		if err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if m := c.Steps[0].Send.MQTT; m.Password != text || m.ClientID != text {
			t.Errorf("%q: the program is given %q and %q", text, m.Password, m.ClientID)
		}
		quoted, err := json.Marshal(text)
		if err != nil {
			t.Fatal(err)
		}
		if shown := fileOf(t, string(got.Data)); !strings.Contains(shown, `"ClientID":`+string(quoted)) {
			t.Errorf("%q: the page is shown %s", text, shown)
		}
		changes, err := json.Marshal(config.Changes([]byte(running), got.Data, got.Table))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(changes), `"to":`+string(quoted)) {
			t.Errorf("%q: the changes are %s", text, changes)
		}
	}
}

// Text with a reference in it is the file's own: it is shown and written as it is.
func TestDollarsBesideAReference(t *testing.T) {
	const name = "BAP_TEST_ID"
	t.Setenv(name, "made-up")
	ref := "${" + name + "}"
	for text, want := range map[string]string{"$" + ref: ref, "a$$b/" + ref: "a$b/made-up"} {
		const running = "Steps:\n  - Send:\n      MQTT: {Broker: 'mqtt://b.invalid:1', ClientID: x}\n"
		op := config.Op{Op: "set", Path: []any{"Steps", 0, "Send", "MQTT", "ClientID"}, Value: text}
		got, err := config.ApplyOpsConfirmed([]byte(running), nil, nil, []config.Op{op}, t.TempDir(), true)
		if err != nil {
			t.Fatal(err)
		}
		c, _, err := load(t, string(got.Data))
		if err != nil {
			t.Fatal(err)
		}
		if id := c.Steps[0].Send.MQTT.ClientID; id != want {
			t.Errorf("%q: the program is given %q, not %q", text, id, want)
		}
		if shown := fileOf(t, string(got.Data)); !strings.Contains(shown, `"ClientID":"`+text+`"`) {
			t.Errorf("%q: the page is shown %s", text, shown)
		}
	}
}
