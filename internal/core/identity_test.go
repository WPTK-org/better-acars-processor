package main

import (
	"net/http"
	"testing"
)

// What an annotator knows about the aircraft is hidden in the text, also when
// SelectedFields took it out of the message again.
func TestRedactKnowsWhatAnnotatorsFound(t *testing.T) {
	adsb := newFakeServer(t)
	adsb.respond = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"aircraft":[{"hex":"abc123","r":"DQZZZ","flight":"BAW12K ","lat":1,"lon":1}]}`))
	}
	useConfig(t, Config{})
	annotate := ProcessingStep{Annotate: AnnotateStep{Tar1090: Tar1090Annotator{URL: adsb.URL, SelectedFields: []string{"Tar1090Annotator.AircraftHexCode"}}}}
	text := "SHIP DQZZZ AS BAW 12K AT GATE"
	sent := sentText(t, &ACARSMessage{ICAO: "ABC123", MessageText: text}, RedactStep{Enabled: true}, annotate)
	assertHidden(t, text, sent, "DQZZZ", "12K")
}
