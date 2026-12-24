package receivers_test

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Each step's events go with its own key.
func TestNewRelicUsesEachKey(t *testing.T) {
	f := testutil.NewFakeServer(t)
	testutil.UseNewRelicAt(t, f.URL)
	for _, key := range []string{"made-up-first", "made-up-second", "made-up-first"} {
		if err := testutil.Send(receivers.NewRelicReceiver{APIKey: key}, core.NewStore(), testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
	}
	var keys []string
	for _, r := range f.All() {
		keys = append(keys, r.Header.Get("Api-Key"))
	}
	if got := strings.Join(keys, " "); got != "made-up-first made-up-second made-up-first" {
		t.Errorf("keys = %s", got)
	}
}

// New Relic drops an event that has a longer text than it takes, and answers
// that all is well.
func TestNewRelicCutsLongTexts(t *testing.T) {
	f := testutil.NewFakeServer(t)
	testutil.UseNewRelicAt(t, f.URL)
	logs := testutil.CaptureLogs(t)
	long := strings.Repeat("\u00e9", 5000)
	m := testutil.TextMessage(long)
	send := func() map[string]any {
		t.Helper()
		if err := testutil.Send(receivers.NewRelicReceiver{APIKey: "made-up"}, core.NewStore(), m); err != nil {
			t.Fatal(err)
		}
		all := f.All()
		unpacked, err := gzip.NewReader(strings.NewReader(all[len(all)-1].Body))
		if err != nil {
			t.Fatal(err)
		}
		var events []map[string]any
		if err := json.NewDecoder(unpacked).Decode(&events); err != nil || len(events) != 1 {
			t.Fatalf("%d events, error %v", len(events), err)
		}
		return events[0]
	}
	text, _ := send()[core.ACARSProcessorPrefix+"MessageText"].(string)
	if n := utf8.RuneCountInString(text); n != 4096 {
		t.Errorf("%d characters arrived, want 4096", n)
	}
	if m[core.ACARSProcessorPrefix+"MessageText"] != long {
		t.Error("the message itself was cut")
	}
	if strings.Contains(logs.String(), "253") {
		t.Errorf("logged: %s", logs.String())
	}
	for i := range 253 {
		m[fmt.Sprintf("MadeUp.Field%d", i)] = i
	}
	send()
	if !strings.Contains(logs.String(), "254 fields") {
		t.Errorf("the log does not say that there are too many fields: %s", logs.String())
	}
}

func TestNewRelicWithoutKey(t *testing.T) {
	err := testutil.Send(receivers.NewRelicReceiver{}, core.NewStore(), testutil.ReceivedMessage())
	if err == nil || strings.Contains(err.Error(), "%!") {
		t.Errorf("error = %v", err)
	}
}
