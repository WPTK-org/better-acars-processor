package main

import (
	"reflect"
	"testing"
)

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

// `ack` is false or a one-letter text, and must flatten and store as text (B38).
func TestAcknowledgeIsText(t *testing.T) {
	useConfig(t, Config{})
	for input, want := range map[string]Ack{`false`: "false", `true`: "true", `"A"`: "A", `"!"`: "!", `null`: "", `7`: "7"} {
		m := decodeACARS(t, `{"label":"H1","ack":`+input+`}`)
		if m.Acknowledge != want {
			t.Errorf("ack %s = %q, want %q", input, m.Acknowledge, want)
		}
		if got := m.Prepare()["ACARSMessage.Acknowledge"]; got != string(want) {
			t.Errorf("flattened ack %s = %v, want %q", input, got, want)
		}
		v := decodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"ack":`+input+`}}}}`)
		if got := v.Prepare()["VDLM2Message.VDL2.AVLC.ACARS.Acknowledge"]; got != string(want) {
			t.Errorf("flattened VDLM2 ack %s = %v, want %q", input, got, want)
		}
	}
}

// v2.0.3 stored true and false as numbers.
func TestAcknowledgeLoadsOldRows(t *testing.T) {
	openDB(t, copyFixtureDB(t))
	if err := db.AutoMigrate(ACARSMessage{}, VDLM2Message{}); err != nil {
		t.Fatal(err)
	}
	for value, want := range map[any]Ack{0: "false", 1: "true", "A": "A", nil: ""} {
		if err := db.Exec("UPDATE acars_messages SET acknowledge = ? WHERE id = 1", value).Error; err != nil {
			t.Fatal(err)
		}
		var m ACARSMessage
		if err := db.First(&m, 1).Error; err != nil {
			t.Fatal(err)
		}
		if m.Acknowledge != want {
			t.Errorf("stored %v read as %q, want %q", value, m.Acknowledge, want)
		}
	}
}

// Every kind of field flattens to a usable value.
func TestFlattenEveryKind(t *testing.T) {
	var nilAny struct {
		A any
		B any
		P *int
		I int32
		U uint8
		F float32
		Z complex64
	}
	nilAny.B, nilAny.I, nilAny.U, nilAny.F, nilAny.Z = true, 3, 4, 0.5, 1
	got := FormatAsAPMessage(nilAny, "x")
	want := APMessage{"x.B": true, "x.I": int64(3), "x.U": uint64(4), "x.F": 0.5, "x.Z": "(1+0i)"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %#v, want %#v", got, want)
	}
}
