package main

import "testing"

// Some decoders send numbers where others send text (B14).
func TestACARSTailAndMessageNumberMayBeNumbers(t *testing.T) {
	m := decodeACARS(t, `{"tail":12345,"msgno":7,"label":"H1"}`)
	if m.AircraftTailCode != "12345" || m.MessageNumber != "7" || m.Label != "H1" {
		t.Errorf("tail %q, msgno %q, label %q", m.AircraftTailCode, m.MessageNumber, m.Label)
	}
	m = decodeACARS(t, `{"tail":".N00001","msgno":"M01A"}`)
	if m.AircraftTailCode != ".N00001" || m.MessageNumber != "M01A" {
		t.Errorf("tail %q, msgno %q", m.AircraftTailCode, m.MessageNumber)
	}
}
