package main

import (
	"net/http"
	"testing"
)

// pointADSBAt sends ADS-B Exchange lookups to a fake server.
func pointADSBAt(t *testing.T, f *fakeServer) {
	t.Helper()
	old := adsbapiv2
	adsbapiv2 = f.URL + "/v2/%s"
	t.Cleanup(func() { adsbapiv2 = old })
}

func TestADSBExchangeHangUpIsAnError(t *testing.T) {
	f := newFakeServer(t)
	f.respond = func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }
	pointADSBAt(t, f)
	a := ADSBExchangeAnnotator{APIKey: "made-up"}
	if _, err := a.Annotate(receivedMessage()); err == nil {
		t.Error("no error when the server hangs up")
	}
}
