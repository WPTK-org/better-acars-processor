package receivers_test

import (
	"strings"
	"testing"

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

func TestNewRelicWithoutKey(t *testing.T) {
	err := testutil.Send(receivers.NewRelicReceiver{}, core.NewStore(), testutil.ReceivedMessage())
	if err == nil || strings.Contains(err.Error(), "%!") {
		t.Errorf("error = %v", err)
	}
}
