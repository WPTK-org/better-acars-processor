package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// cpdlcResult is what the Airframes decoder says of a CPDLC message.
func cpdlcResult(t *testing.T, cpdlc string) *airframesResult {
	t.Helper()
	r := &airframesResult{Decoded: true}
	if err := json.Unmarshal([]byte(`{"cpdlc":`+cpdlc+`}`), &r.Raw); err != nil {
		t.Fatal(err)
	}
	return r
}

const ambiguousCPDLC = `{"kind":"message","direction":"downlink","crc_ok":true,"complete":true,"ambiguous":true,"mrn":7,
	"elements":[{"text":"WILCO"}],"alternative":{"direction":"uplink","mrn":7,"elements":[{"text":"UNABLE"}]}}`

func TestReadCPDLC(t *testing.T) {
	for _, c := range []struct {
		name, from, cpdlc, libacars string
		acknowledgement             bool
		want, not                   string
	}{
		{name: "from the aircraft", from: fromAircraft, cpdlc: ambiguousCPDLC, acknowledgement: true, want: "CPDLC from the aircraft\nIn reply to message 7\nWILCO", not: "UNABLE"},
		{name: "from the tower", from: fromTower, cpdlc: ambiguousCPDLC, want: "UNABLE", not: "WILCO"},
		{name: "sender unknown", cpdlc: ambiguousCPDLC, want: "or:", acknowledgement: false},
		{name: "with free text", from: fromAircraft, cpdlc: `{"kind":"message","direction":"downlink","crc_ok":true,"complete":true,"elements":[{"text":"WILCO"},{"text":"MADE UP WORDS"}]}`, want: "WILCO\nMADE UP WORDS"},
		{name: "damaged", from: fromAircraft, cpdlc: `{"kind":"message","direction":"downlink","crc_ok":false,"complete":true,"elements":[{"text":"ROGER"}]}`, want: "checksum"},
		{name: "disconnect", from: fromAircraft, cpdlc: `{"kind":"disconnect","direction":"downlink","crc_ok":true,"complete":true,"elements":[]}`, want: "CPDLC disconnect from the aircraft"},
		{name: "version", cpdlc: `{"kind":"message","crc_ok":true,"elements":[{"label":"[versionnumber]","text":"1"}]}`, want: "CPDLC version 1"},
		{name: "libacars", from: fromAircraft, libacars: `{"msg_type":"fans1a_cpdlc_msg","crc_ok":true,"cpdlc":{"atc_downlink_msg":{"header":{"msg_ref":3},"atc_downlink_msg_element_id":{"choice_label":"ROGER","data":{}}}}}`, acknowledgement: true, want: "In reply to message 3\nROGER"},
		{name: "libacars request", libacars: `{"crc_ok":true,"cpdlc":{"atc_downlink_msg":{"header":{"msg_ref":null},"atc_downlink_msg_element_id":{"choice_label":"REQUEST CLIMB TO [altitude]","data":{}}}}}`, want: "REQUEST CLIMB TO (altitude not shown)", not: "["},
		{name: "libacars two elements", libacars: `{"crc_ok":true,"cpdlc":{"atc_downlink_msg":{"atc_downlink_msg_element_id":{"choice_label":"WILCO","data":{}},"atc_downlink_msg_element_id_seq":[{"atc_downlink_msg_element_id":{"choice_label":"[freetext]","data":{"freetext":"MADE UP"}}}]}}}`, want: "WILCO\nMADE UP"},
	} {
		var result *airframesResult
		if c.cpdlc != "" {
			result = cpdlcResult(t, c.cpdlc)
		}
		got, ok := readATS(c.from, result, c.libacars)
		if !ok || got.kind != kindCPDLC {
			t.Errorf("%s: %v %+v", c.name, ok, got)
			continue
		}
		text := strings.Join(got.lines, "\n")
		if got.acknowledgement != c.acknowledgement || !strings.Contains(text, c.want) || c.not != "" && strings.Contains(text, c.not) {
			t.Errorf("%s: acknowledgement %v:\n%s", c.name, got.acknowledgement, text)
		}
	}
}

const madeUpADSC = `{"msg_type":"adsc_msg","crc_ok":true,"adsc":{"tags":[{"basic_report":{"alt":37000,"lat":40.5,"lon":-75.25,"ts_sec":100}},{"predicted_route":{"next_wpt":{"alt":1,"lat":1,"lon":1}}}]}}`

func TestReadADSC(t *testing.T) {
	got, ok := readATS(fromAircraft, nil, madeUpADSC)
	if !ok || got.kind != kindADSC || got.position == nil || got.position.Latitude != 40.5 || *got.position.AltitudeFeet != 37000 {
		t.Fatalf("%v %+v", ok, got)
	}
	if text := strings.Join(got.lines, "\n"); text != "ADS-C report from the aircraft\nPosition: 40.500, -75.250, 37000 feet" {
		t.Error(text)
	}
	damaged, _ := readATS(fromAircraft, nil, strings.Replace(madeUpADSC, `"crc_ok":true`, `"crc_ok":false`, 1))
	if damaged.position != nil {
		t.Error("position from a damaged report")
	}
	for _, other := range []string{"", "{}", `{"msg_type":"made up"}`, "nonsense"} {
		if _, ok := readATS("", nil, other); ok {
			t.Errorf("%q was read", other)
		}
	}
}

// Both feeds' libacars output reaches the fields.
func TestATSFields(t *testing.T) {
	useConfig(t, Config{})
	acars := decodeACARS(t, `{"label":"H1","block_id":"1","text":"made up","libacars":{"arinc622":`+madeUpADSC+`}}`).Prepare()
	vdlm2 := decodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"type":"Aircraft"},"acars":{"label":"H1","msg_text":"made up","arinc622":`+madeUpADSC+`}}}}`).Prepare()
	for _, m := range []APMessage{acars, vdlm2} {
		common(t, m, map[string]any{"Kind": kindADSC, "Translation": translationDone, "DecodedPositionSource": kindADSC, "DecodedLatitude": 40.5, "DecodedLongitude": -75.25, "DecodedAltitudeFeet": 37000})
	}
}

func TestCPDLCAcknowledgementDropped(t *testing.T) {
	useConfig(t, Config{})
	newTestDB(t)
	reply := func(label string) string {
		return `{"label":"H1","block_id":"1","text":"made up","libacars":{"arinc622":{"crc_ok":true,"cpdlc":{"atc_downlink_msg":{"atc_downlink_msg_element_id":{"choice_label":"` + label + `"}}}}}}`
	}
	for text, want := range map[string]bool{reply("WILCO"): true, reply("UNABLE"): false, `{"label":"80","text":"WILCO"}`: false} {
		m := decodeACARS(t, text)
		if got := m.acknowledgement(); got != want {
			t.Errorf("%s: %v", text, got)
		}
		q := newMessageQueue(10)
		ingest("test", "", []byte(text), q, q.add)
		if (len(q.messages) == 0) != want {
			t.Errorf("%s: queued %d", text, len(q.messages))
		}
		config.ACARSProcessorSettings.ACARSHub.Intake.KeepCPDLCAcknowledgments = true
		ingest("test", "", []byte(text), q, q.add)
		if len(q.messages) == 0 {
			t.Errorf("%s was dropped with KeepCPDLCAcknowledgments", text)
		}
		config.ACARSProcessorSettings.ACARSHub.Intake.KeepCPDLCAcknowledgments = false
	}
}

func TestKindsFilter(t *testing.T) {
	f := BuiltinFilter{Kinds: []string{"cpdlc", "ADS-C"}}
	for kind, filtered := range map[string]bool{kindCPDLC: false, kindADSC: false, kindACARS: true} {
		got, _, err := f.Filter(nil, APMessage{ACARSProcessorPrefix + "Kind": kind})
		if got != filtered || err != nil {
			t.Errorf("%s: %v %v", kind, got, err)
		}
	}
	if problems := checkFilter(BuiltinFilter{Kinds: []string{"made up"}}); len(problems) != 1 {
		t.Error(problems)
	}
}

// Only a reply read as going the way it was sent is dropped.
func TestAcknowledgementDirection(t *testing.T) {
	downlink := `{"kind":"message","direction":"downlink","crc_ok":true,"complete":true,"elements":[{"text":"WILCO"}]}`
	libacars := `{"crc_ok":true,"cpdlc":{"atc_downlink_msg":{"atc_downlink_msg_element_id":{"choice_label":"WILCO"}}}}`
	for from, want := range map[string]bool{fromAircraft: true, fromTower: false, "": false} {
		airframes, _ := readATS(from, cpdlcResult(t, downlink), "")
		other, _ := readATS(from, nil, libacars)
		if airframes.acknowledgement != want || other.acknowledgement != want {
			t.Errorf("from %q: %v and libacars %v, want %v", from, airframes.acknowledgement, other.acknowledgement, want)
		}
	}
}
