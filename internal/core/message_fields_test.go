package core_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func common(t *testing.T, m core.APMessage, want map[string]any) {
	t.Helper()
	for key, value := range want {
		if got, ok := m[core.ACARSProcessorPrefix+key]; !ok || got != value {
			t.Errorf("%s = %#v, want %#v", key, got, value)
		}
	}
}

// The decoder's fields are kept, under the names fixed in issue #8 (D2, E6).
func TestACARSKeepsDecoderFields(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeACARS(t, `{"label":"H1","block_id":"3","msgno":"M01A","assstat":"complete","more":true,
		"sublabel":"DF","mfi":"B6","depa":"KAAA","dsta":"KBBB","eta":"1200","gtout":"0900","wloff":"0910",
		"wlin":"1150","gtin":"1200","icao":11259375,"app":{"ver":"9"},
		"libacars": {"arinc622": {"msg_type": "made up"}}}`)
	if m.App.Version != "9" || !m.More || !m.HasACARS {
		t.Errorf("version %q, more %t, has ACARS %t", m.App.Version, m.More, m.HasACARS)
	}
	got := m.Prepare()
	common(t, got, map[string]any{
		"Kind": "ACARS", "From": "Aircraft", "ICAO": "ABCDEF", "Partial": false,
		"BlockID": "3", "MessageNumber": "M01A", "Sublabel": "DF", "MFI": "B6",
		"DepartureAirport": "KAAA", "DestinationAirport": "KBBB", "ETA": "1200", "GateOutTime": "0900",
		"WheelsOffTime": "0910", "WheelsOnTime": "1150", "GateInTime": "1200",
		"Libacars": `{"arinc622":{"msg_type":"made up"}}`, "ARINC622": `{"msg_type":"made up"}`,
	})
	for _, key := range []string{"HasACARS", "Kind", "From", "ICAO", "Partial", "Sublabel", "MFI", "More",
		"Departure", "Destination", "ETA", "GateOut", "WheelsOff", "WheelsOn", "GateIn", "Libacars"} {
		if _, ok := got["ACARSMessage."+key]; !ok {
			t.Errorf("no ACARSMessage.%s", key)
		}
	}
	common(t, testutil.DecodeACARS(t, `{"label":"H1","level":-20.5,"noise":-48.5}`).Prepare(), map[string]any{"SignalLeveldB": -20.5, "NoiseLevel": -48.5})
	common(t, testutil.DecodeACARS(t, `{"label":"H1","icao":"abc001"}`).Prepare(), map[string]any{"ICAO": "ABC001", "ARINC622": "", "Libacars": ""})
	common(t, testutil.DecodeACARS(t, `{"label":"H1","icao":"nonsense"}`).Prepare(), map[string]any{"ICAO": ""})
}

func TestVDLM2KeepsDecoderFields(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	m := testutil.DecodeVDLM2(t, `{"vdl2":{"noise_level":-48.5,"avlc":{"src":{"addr":"abc001","type":"Aircraft"},
		"dst":{"addr":"def002","type":"Ground station"},
		"acars":{"blk_id":"3","msg_num":"M01","msg_num_seq":"A","sublabel":"DF","mfi":"B6",
		"reassembly":"complete","arinc622": {"msg_type": "made up"}}}}}`)
	got := m.Prepare()
	common(t, got, map[string]any{
		"Kind": "ACARS", "From": "Aircraft", "ICAO": "ABC001", "Partial": false, "BlockID": "3",
		"MessageNumber": "M01A", "Sublabel": "DF", "MFI": "B6", "ARINC622": `{"msg_type":"made up"}`,
		"NoiseLevel": -48.5, "XID": "", "X25": "",
	})
	for _, key := range []string{"HasACARS", "Kind", "From", "ICAO", "Partial", "VDL2.AVLC.ACARS.Sublabel",
		"VDL2.AVLC.ACARS.MFI", "VDL2.AVLC.ACARS.ReassemblyStatus", "VDL2.AVLC.ACARS.ARINC622",
		"VDL2.AVLC.XID", "VDL2.AVLC.X25"} {
		if _, ok := got["VDLM2Message."+key]; !ok {
			t.Errorf("no VDLM2Message.%s", key)
		}
	}
	// An uplink: the aircraft is the destination.
	got = testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"addr":"def002","type":"Ground station"},
		"dst":{"addr":"abc001","type":"Aircraft"},"xid": {"type": "made up"}}}}`).Prepare()
	common(t, got, map[string]any{"Kind": "XID", "From": "Ground station", "ICAO": "ABC001", "XID": `{"type":"made up"}`})
}

func TestMessageKind(t *testing.T) {
	for data, want := range map[string]string{
		`{"avlc":{"acars":{}}}`: "ACARS",
		`{"avlc":{"x25":{"clnp":{"cotp":{"cpdlc":{"err":false}}}}}}`: "CPDLC",
		`{"avlc":{"x25":{"clnp":[{"adsc_v2":{}}]}}}`:                 "ADS-C",
		`{"avlc":{"x25":{"clnp":{"cpdlc":{"err":true}}}}}`:           "X25",
		`{"avlc":{"xid":{}}}`:                                        "XID",
		`{"avlc":{"frame_type":"S"}}`:                                "",
		`{"avlc":{"acars":null}}`:                                    "",
	} {
		m := testutil.DecodeVDLM2(t, `{"vdl2":`+data+`}`)
		if m.Kind != want || m.HasACARS != (want == "ACARS") {
			t.Errorf("%s: kind %q, has ACARS %t, want %q", data, m.Kind, m.HasACARS, want)
		}
	}
}

// Direction comes from the frame or the block ID, not the flight number alone.
func TestMessageDirection(t *testing.T) {
	for data, want := range map[string]string{
		`{"label":"H1","block_id":"3"}`:                               "Aircraft",
		`{"label":"H1","block_id":"A","flight":"XX0001","msgno":"M"}`: "Ground station",
		`{"label":"H1","flight":"XX0001","msgno":"M01A"}`:             "Aircraft",
		`{"label":"H1","flight":"XX0001"}`:                            "Ground station",
		`{"label":"H1"}`:                                              "Ground station",
	} {
		if got := testutil.DecodeACARS(t, data).From; got != want {
			t.Errorf("%s: From %q, want %q", data, got, want)
		}
	}
	for data, want := range map[string]string{
		`{"src":{"type":"Ground station"},"acars":{"blk_id":"3"}}`: "Ground station",
		`{"src":{"type":"Aircraft"},"acars":{"blk_id":"A"}}`:       "Aircraft",
		`{"acars":{"blk_id":"A","flight":"XX0001"}}`:               "Ground station",
		`{"acars":{"blk_id":"7"}}`:                                 "Aircraft",
	} {
		if got := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":`+data+`}}`).From; got != want {
			t.Errorf("%s: From %q, want %q", data, got, want)
		}
	}
}

// The computed fields are stored, so a reloaded backlog row keeps them.
func TestComputedFieldsAreStored(t *testing.T) {
	testutil.NewTestDB(t)
	m := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"src":{"addr":"ABC001","type":"Aircraft"},"acars":{"more":true}}}}`)
	if err := core.DB.Create(&m).Error; err != nil {
		t.Fatal(err)
	}
	var got core.VDLM2Message
	if err := core.DB.First(&got, m.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !got.HasACARS || got.Kind != "ACARS" || got.From != "Aircraft" || got.ICAO != "ABC001" || !got.Partial {
		t.Errorf("read back has ACARS %t, kind %q, from %q, ICAO %q, partial %t", got.HasACARS, got.Kind, got.From, got.ICAO, got.Partial)
	}
}

func TestUnixTimestampMs(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	key := core.ACARSProcessorPrefix + "UnixTimestampMs"
	for name, tc := range map[string]struct {
		m    core.APMessage
		want int64
	}{
		"acars":       {testutil.DecodeACARS(t, `{"timestamp":1750000000.2569}`).Prepare(), 1750000000257},
		"vdlm2":       {testutil.DecodeVDLM2(t, `{"vdl2":{"t":{"sec":1750000000,"usec":256900}}}`).Prepare(), 1750000000256},
		"acars unset": {testutil.DecodeACARS(t, `{}`).Prepare(), 0},
	} {
		if got := tc.m[key]; got != tc.want {
			t.Errorf("%s: %v, want %d", name, got, tc.want)
		}
	}
}

func TestEachSourceSelectsItsOwnFields(t *testing.T) {
	p := core.ACARSProcessorPrefix
	var c config.Config
	c.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields = []string{p + "Label"}
	c.ACARSProcessorSettings.ACARSHub.VDLM2.SelectedFields = []string{p + "MessageText"}
	testutil.UseConfig(t, c)
	for name, tc := range map[string]struct {
		m    core.APMessage
		want string
	}{
		"acars": {testutil.DecodeACARS(t, `{}`).Prepare(), p + "Label"},
		"vdlm2": {testutil.DecodeVDLM2(t, `{}`).Prepare(), p + "MessageText"},
	} {
		if _, ok := tc.m[tc.want]; !ok || len(tc.m) != 1 {
			t.Errorf("%s: fields = %v, want only %s", name, tc.m, tc.want)
		}
	}
}

func TestMessageTextIsNormalised(t *testing.T) {
	const raw = `"  one\r\ntwo\rthree\u0000\u0007\u001b\u007f\u0085\tfour \n "`
	const want = "one\ntwo\nthree\tfour"
	if got := testutil.DecodeACARS(t, `{"text":`+raw+`}`).MessageText; got != want {
		t.Errorf("acars: %q", got)
	}
	if got := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"msg_text":`+raw+`}}}}`).VDL2.AVLC.ACARS.MessageText; got != want {
		t.Errorf("vdlm2: %q", got)
	}
}

// Both kinds drop all the periods that pad a tail code.
func TestTailCodePeriods(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	var v core.VDLM2Message
	v.VDL2.AVLC.ACARS.Registration = "...N00001"
	for kind, m := range map[string]core.APMessage{
		"acars": core.ACARSMessage{AircraftTailCode: "...N00001"}.Prepare(),
		"vdlm2": v.Prepare(),
	} {
		if got := m[core.ACARSProcessorPrefix+"TailCode"]; got != "N00001" {
			t.Errorf("%s: TailCode = %q", kind, got)
		}
	}
}

// A line is decoded into the struct that is also the database row, so every
// field says by its json tag whether a line may set it. One without a tag can be
// set by its Go name in any letter case, as the row's number once could.
func TestEveryFieldSaysWhetherALineMaySetIt(t *testing.T) {
	var walk func(path string, s reflect.Type)
	walk = func(path string, s reflect.Type) {
		for i := range s.NumField() {
			field := s.Field(i)
			if !field.IsExported() {
				continue
			}
			name := path + "." + field.Name
			tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			switch {
			case tag == "":
				t.Errorf("%s has no json tag: name the decoder's key, or use json:\"-\"", name)
			case tag != "-" && field.Type.Kind() == reflect.Struct:
				walk(name, field.Type)
			}
		}
	}
	walk("ACARSMessage", reflect.TypeFor[core.ACARSMessage]())
	walk("VDLM2Message", reflect.TypeFor[core.VDLM2Message]())
}

func TestALineCannotSetTheDatabaseColumns(t *testing.T) {
	const columns = `"id":7,"ID":8,"CreatedAt":"2020-01-01T00:00:00Z","updatedat":"2020-01-01T00:00:00Z",
		"DeletedAt":"2020-01-01T00:00:00Z","Processed":true,"processingstartedat":"2020-01-01T00:00:00Z",
		"ProcessingFinishedAt":"2020-01-01T00:00:00Z","SendAttempts":2,"SentTo":"x","RawLine":"x",`
	acars := testutil.DecodeACARS(t, `{`+columns+`"label":"H1","text":"MADE UP"}`)
	if want := testutil.DecodeACARS(t, `{"label":"H1","text":"MADE UP"}`); !reflect.DeepEqual(acars, want) {
		t.Errorf("decoded\n%+v\nwant\n%+v", acars, want)
	}
	vdlm2 := testutil.DecodeVDLM2(t, `{`+columns+`"vdl2":{"avlc":{"acars":{"msg_text":"MADE UP"}}}}`)
	if want := testutil.DecodeVDLM2(t, `{"vdl2":{"avlc":{"acars":{"msg_text":"MADE UP"}}}}`); !reflect.DeepEqual(vdlm2, want) {
		t.Errorf("decoded\n%+v\nwant\n%+v", vdlm2, want)
	}
}

// The time a message says it was received is unknown when it is none a year of
// four digits can say: it is stored and shown as JSON, which has no other.
func TestSummaryTime(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	at := time.Unix(1600000000, 0)
	for _, tc := range []struct {
		acars, vdlm2 string
		want         time.Time
	}{
		{"1600000000.25", `"sec":1600000000,"usec":250000`, at.Add(250 * time.Millisecond)},
		{"0", `"sec":0,"usec":0`, time.Time{}},
		{"-1600000000", `"sec":-1600000000`, time.Time{}},
		// Milliseconds and nanoseconds where seconds belong.
		{"1600000000000", `"sec":1600000000000`, time.Time{}},
		{"1600000000000000000", `"sec":1600000000000000000`, time.Time{}},
		{"1e300", `"sec":9223372036854775807,"usec":9223372036854775807`, time.Time{}},
		{"253402214400", `"sec":253402214400,"usec":999999`, time.Time{}},
	} {
		acars := testutil.DecodeACARS(t, `{"label":"H1","timestamp":`+tc.acars+`}`)
		vdlm2 := testutil.DecodeVDLM2(t, `{"vdl2":{"t":{`+tc.vdlm2+`},"avlc":{"acars":{"label":"H1"}}}}`)
		for kind, m := range map[string]core.Message{"ACARS": &acars, "VDLM2": &vdlm2} {
			got := m.Summary().At
			if !got.Equal(tc.want) {
				t.Errorf("%s at %s: %s, want %s", kind, tc.acars, got, tc.want)
			}
			if _, err := json.Marshal(got.UTC()); err != nil {
				t.Errorf("%s at %s: %v", kind, tc.acars, err)
			}
		}
	}
}
