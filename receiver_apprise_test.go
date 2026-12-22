package main

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestAppriseReceiver(t *testing.T) {
	m := receivedMessage()
	m[ACARSProcessorPrefix+"MessageText"] = `@everyone <b> "x"`
	for name, c := range map[string]struct {
		receiver AppriseReceiver
		path     string
		want     map[string]any
	}{
		"saved configuration": {
			AppriseReceiver{ConfigKey: "made-up", Tag: "planes", TitleGoTemplate: `{{ index . "ACARSProcessor.TailCode" }}`},
			"/notify/made-up/",
			map[string]any{"title": "N00001", "tag": "planes", "body": "N00001: @\u200beveryone <b> \"x\""},
		},
		"URLs": {
			AppriseReceiver{URLs: []string{"json://example.invalid"}, Type: "warning", Format: "html", BodyGoTemplate: `{{ index . "ACARSProcessor.MessageText" }}`},
			"/notify/",
			map[string]any{"urls": []any{"json://example.invalid"}, "type": "warning", "format": "html", "body": "@\u200beveryone &lt;b&gt; &#34;x&#34;"},
		},
	} {
		f := newFakeServer(t)
		a := c.receiver
		a.URL, a.Username, a.Password = f.URL, "made-up", "made-up"
		if err := send(a, newStore(), m); err != nil {
			t.Fatal(err)
		}
		r := onlyRequest(t, f)
		var got map[string]any
		if err := json.Unmarshal([]byte(r.Body), &got); err != nil {
			t.Fatal(err)
		}
		if r.Method != "POST" || r.Path != c.path || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %s %s %v, want %s %v", name, r.Method, r.Path, got, c.path, c.want)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Basic ") {
			t.Errorf("%s: no basic auth", name)
		}
	}
}

// A server that could not notify everyone is an error, and the key in the path
// stays out of it.
func TestAppriseReceiverError(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusFailedDependency) }
	err := send(AppriseReceiver{URL: f.URL, ConfigKey: "made-up-key"}, newStore(), receivedMessage())
	if err == nil || strings.Contains(err.Error(), "made-up-key") {
		t.Errorf("%v", err)
	}
}

func TestAppriseChecks(t *testing.T) {
	bad := AppriseReceiver{ConfigKey: "../x", URLs: []string{"a"}, Format: "rtf", Type: "loud"}
	if n := len(bad.info().problems); n != 4 {
		t.Errorf("%d problems, want 4: %v", n, bad.info().problems)
	}
}

// Radio text cannot write Markdown links or HTML.
func TestAppriseEscapesMarkdown(t *testing.T) {
	f := newFakeServer(t)
	m := receivedMessage()
	m[ACARSProcessorPrefix+"MessageText"] = `[click](http://example.invalid) **x** <img src=x> a\b`
	a := AppriseReceiver{URL: f.URL, Format: "markdown", BodyGoTemplate: `**{{ index . "ACARSProcessor.MessageText" }}**`}
	if err := send(a, newStore(), m); err != nil {
		t.Fatal(err)
	}
	var got struct{ Body string }
	if err := json.Unmarshal([]byte(onlyRequest(t, f).Body), &got); err != nil {
		t.Fatal(err)
	}
	const want = `**\[click\]\(http://example.invalid\) \*\*x\*\* &lt;img src=x&gt; a\\b**`
	if got.Body != want {
		t.Errorf("body = %s, want %s", got.Body, want)
	}
}

// Apprise API before 2.4 says 204 when it had nobody to notify.
func TestAppriseNothingNotified(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	if err := send(AppriseReceiver{URL: f.URL}, newStore(), receivedMessage()); err == nil {
		t.Error("no error")
	}
}
