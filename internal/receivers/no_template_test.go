package receivers_test

import (
	"encoding/json"
	"net/url"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

var untemplated = core.APMessage{core.ACARSProcessorPrefix + "TailCode": "N00001", core.ACARSProcessorPrefix + "MessageText": `made "up"`}

func TestMastodonWithoutATemplatePostsTheText(t *testing.T) {
	f := testutil.NewFakeServer(t)
	mr := receivers.MastodonReceiver{Server: f.URL, AccessToken: "made-up"}
	if err := testutil.Send(mr, core.NewStore(), untemplated); err != nil {
		t.Fatal(err)
	}
	form, err := url.ParseQuery(testutil.OnlyRequest(t, f).Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := form.Get("status"); got != `N00001: made "up"` {
		t.Errorf("status = %q", got)
	}
}

func TestWebhookWithoutATemplateSendsTheText(t *testing.T) {
	for method, sends := range map[string]bool{"": true, "POST": true, "PUT": true, "GET": false} {
		f := testutil.NewFakeServer(t)
		w := receivers.WebHookReceiver{URL: f.URL, Method: method}
		if err := testutil.Send(w, core.NewStore(), untemplated); err != nil {
			t.Fatal(err)
		}
		body := testutil.OnlyRequest(t, f).Body
		if !sends {
			if body != "" {
				t.Errorf("%s: %q", method, body)
			}
			continue
		}
		var got map[string]string
		if err := json.Unmarshal([]byte(body), &got); err != nil || got["tail_code"] != "N00001" || got["text"] != `made "up"` {
			t.Errorf("%q: %v %q", method, err, body)
		}
	}
}
