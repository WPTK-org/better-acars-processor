package core_test

import (
	"net/http"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// What an annotator knows about the aircraft is hidden in the text, also when
// SelectedFields took it out of the message again.
func TestRedactKnowsWhatAnnotatorsFound(t *testing.T) {
	adsb := testutil.NewFakeServer(t)
	adsb.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"aircraft":[{"hex":"abc123","r":"DQZZZ","flight":"BAW12K ","lat":1,"lon":1}]}`))
	}
	testutil.UseConfig(t, config.Config{})
	annotate := config.ProcessingStep{Annotate: annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{URL: adsb.URL, SelectedFields: []string{"Tar1090Annotator.AircraftHexCode"}}}}
	text := "SHIP DQZZZ AS BAW 12K AT GATE"
	sent := testutil.SentText(t, &core.ACARSMessage{ICAO: "ABC123", MessageText: text}, receivers.RedactStep{Enabled: true}, annotate)
	testutil.AssertHidden(t, text, sent, "DQZZZ", "12K")
}
