package annotators_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// airframesServer answers as the API does, about an invented aircraft.
func airframesServer(t *testing.T) *testutil.FakeServer {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600, day;q=50000;w=86400")
		w.Header().Set("RateLimit", "minute;a=199;w=60, hour;a=4999;w=1980, day;a=49949;w=41580")
		switch r.URL.Path {
		case "/v1/airframes/icao/ABC123", "/v1/airframes/tail/N00001":
			_, _ = io.WriteString(w, `{"icao":"ABC123","icaoType":"C680","manufacturer":"MADE UP WORKS","manufacturerModel":"JET 1","owner":"A MADE UP PERSON","airline":{"name":"Made Up Owner"}}`)
		case "/v1/messages":
			_, _ = io.WriteString(w, `[{"flight":null},
				{"flight":{"flight":"ZZ9","departingAirport":"KBOS","destinationAirport":"KSFO"}},
				{"flight":{"flight":"AAL42","flightIata":"AA42","departingAirport":"KJFK","destinationAirport":"KMIA","airline":{"name":"Made Up Air"}}}]`)
		}
	}
	return f
}

func airframesMessage(icao, tail, flight string) core.APMessage {
	m := refMessage(icao, tail)
	m[core.ACARSProcessorPrefix+"FlightNumber"] = flight
	return m
}

func TestAirframes(t *testing.T) {
	f := airframesServer(t)
	a := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
	for _, m := range []core.APMessage{airframesMessage("ABC123", "", "AA0042"), airframesMessage("", "N00001", "AAL42")} {
		got, err := a.Annotate(testutil.UnpacedStore(f.URL), m)
		if err != nil {
			t.Fatal(err)
		}
		for key, want := range map[string]any{
			"TypeCode": "C680", "Model": "JET 1", "Airline": "Made Up Owner", "FlightAirline": "Made Up Air", "Flight": "AAL42",
			"Origin": "KJFK", "Destination": "KMIA", "Credit": annotators.AirframesCredit,
		} {
			if got[a.Name()+"."+key] != want {
				t.Errorf("%s = %v, want %v", key, got[a.Name()+"."+key], want)
			}
		}
		for _, value := range got {
			if value == "A MADE UP PERSON" {
				t.Error("the owner came through")
			}
		}
	}
	if key := f.All()[0].Header.Get("X-API-Key"); key != "made-up" {
		t.Errorf("key %q", key)
	}
	// A flight that is not this message's has no route for it.
	got, _ := a.Annotate(testutil.UnpacedStore(f.URL), airframesMessage("ABC123", "", "UA1"))
	if _, ok := got[a.Name()+".Origin"]; ok {
		t.Errorf("another flight's route: %v", got)
	}
	// The credit stays with whatever is selected.
	a.SelectedFields = []string{a.Name() + ".TypeCode"}
	got, _ = a.Annotate(core.NewStore(), airframesMessage("ABC123", "", ""))
	if got[a.Name()+".Credit"] != annotators.AirframesCredit || got[a.Name()+".Model"] != nil {
		t.Error(got)
	}
}

func TestAirframesPacing(t *testing.T) {
	for name, tc := range map[string]struct {
		left           string
		interval, stop time.Duration
		ok             bool
	}{
		"plenty":   {"minute;a=199;w=60, hour;a=4999;w=1980, day;a=49949;w=41580", 300 * time.Millisecond, 0, true},
		"low":      {"minute;a=10;w=40, hour;a=4000;w=1980", 4 * time.Second, 0, true},
		"used up":  {"minute;a=199;w=60, hour;a=0;w=1200", 300 * time.Millisecond, 20 * time.Minute, true},
		"low day":  {"minute;a=199;w=60, day;a=100;w=1000", 10 * time.Second, 0, true},
		"no word":  {"", 0, 0, false},
		"nonsense": {"minute;a=x;w=y", 0, 0, false},
	} {
		h := http.Header{}
		h.Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600, day;q=50000;w=86400")
		h.Set("RateLimit", tc.left)
		interval, stop, ok := annotators.AirframesWait(h)
		if interval != tc.interval || stop != tc.stop || ok != tc.ok {
			t.Errorf("%s: %v %v %v", name, interval, stop, ok)
		}
	}
}

// A limit reported as used up stops the requests until its window starts again.
func TestAirframesStopsAtTheLimit(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit", "minute;a=0;w=30")
		_, _ = io.WriteString(w, `{}`)
	}
	a, s := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, core.NewStore()
	for _, icao := range []string{"000001", "000002"} {
		if _, err := a.Annotate(s, refMessage(icao, "")); err != nil {
			t.Error(err)
		}
	}
	if n := len(f.All()); n != 1 {
		t.Errorf("%d requests, want 1", n)
	}
}

// Nothing Airframes said reaches a public receiver unless that is allowed, and
// the route does not even then.
func TestAirframesIsNotRepostedPublicly(t *testing.T) {
	fields := []string{"TypeCode", "Flight", "FlightAirline", "Origin", "Destination", "Instruction"}
	for _, tc := range []struct {
		public, allow bool
		want          string
	}{
		{true, false, ""},
		{true, true, "TypeCode"},
		{false, false, "TypeCode Flight FlightAirline Origin Destination Instruction"},
		{false, true, "TypeCode Flight FlightAirline Origin Destination Instruction"},
	} {
		f := testutil.NewFakeServer(t)
		testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Annotate: annotators.AnnotateStep{Airframes: annotators.AirframesAnnotator{
			Enabled: true, APIKey: "made-up", AllowPublicRepost: tc.allow,
		}}}}})
		payload := `{{ index . "ACARSProcessor.TailCode" }}`
		m := refMessage("ABC123", "N00001")
		for _, field := range fields {
			payload += ` {{ index . "AirframesAnnotator.` + field + `" }}`
			m["AirframesAnnotator."+field] = "value-of-" + field
		}
		send := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
			PublicPosting: core.PublicPosting{Public: tc.public, AllowUnredactedPublic: true},
			URL:           f.URL, Method: http.MethodPost, PayloadGoTemplate: payload,
		}}
		if err := send.Send(core.NewStore(), core.Delivery{Message: m, Step: 1}); err != nil {
			t.Fatal(err)
		}
		body := f.All()[0].Body
		var got []string
		for _, field := range fields {
			if strings.Contains(body, "value-of-"+field) {
				got = append(got, field)
			}
		}
		if strings.Join(got, " ") != tc.want || !strings.Contains(body, "N00001") {
			t.Errorf("%+v: sent %q", tc, body)
		}
		if m["AirframesAnnotator.Origin"] != "value-of-Origin" {
			t.Error("the message itself was changed")
		}
	}
}

// A reply that names only a longer window says nothing against the pace.
func TestAirframesKeepsItsPace(t *testing.T) {
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("RateLimit-Policy", "minute;q=200;w=60, hour;q=5000;w=3600")
		w.Header().Set("RateLimit", "hour;a=4999;w=1980")
		_, _ = io.WriteString(w, `{}`)
	}
	a, s := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, core.NewStore()
	if _, err := a.Annotate(s, refMessage("ABC123", "")); err != nil {
		t.Fatal(err)
	}
	if got := s.Kept[annotators.AirframesKey{Base: f.URL}].(*annotators.AirframesPace).Interval; got != annotators.AirframesInterval {
		t.Errorf("interval %v, want %v", got, annotators.AirframesInterval)
	}
}

func TestAirframesKeepsTheURLsQuery(t *testing.T) {
	f := airframesServer(t)
	a := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL + "?mine=1"}
	if _, err := a.Annotate(core.NewStore(), airframesMessage("ABC123", "", "AA42")); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"mine=1", "mine=1&icao=ABC123&timeframe=last-6-hours&limit=10"} {
		if got := f.All()[i].Query; got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// Without a flight number the newest route may be the previous leg's.
func TestAirframesNeedsAFlightForARoute(t *testing.T) {
	f := airframesServer(t)
	a := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
	got, err := a.Annotate(core.NewStore(), airframesMessage("ABC123", "", ""))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range annotators.AirframesRouteFields {
		if value, ok := got[a.Name()+"."+field]; ok {
			t.Errorf("%s = %v", field, value)
		}
	}
	if n := len(f.All()); n != 1 {
		t.Errorf("%d requests, want only the aircraft's", n)
	}
}

// Weather for the airport of an adsbdb route gives the destination away.
func TestWithoutRouteHasNoRouteWeather(t *testing.T) {
	adsbdb := []config.ProcessingStep{{Annotate: annotators.AnnotateStep{ADSBdb: annotators.ADSBdbAnnotator{Enabled: true}}}}
	for name, tc := range map[string]struct {
		steps  []config.ProcessingStep
		source any
		shown  bool
	}{
		"from the route":            {adsbdb, "ADSBdb route", false},
		"from the message":          {adsbdb, "message", true},
		"source removed":            {adsbdb, nil, false},
		"source removed, no adsbdb": {nil, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.UseConfig(t, config.Config{Steps: tc.steps})
			m := core.APMessage{"WeatherAnnotator.Station": "KAAA", "WeatherAnnotator.METAR": "KAAA 1", "Other": "kept"}
			if tc.source != nil {
				m["WeatherAnnotator.Source"] = tc.source
			}
			got := fmt.Sprint(annotators.WithoutRoute(m))
			if strings.Contains(got, "KAAA") != tc.shown || !strings.Contains(got, "kept") {
				t.Error(got)
			}
			// The receivers that are private still get it.
			if m["WeatherAnnotator.METAR"] != "KAAA 1" {
				t.Error("the message was changed")
			}
		})
	}
}

// What the web interface and public receivers get has no looked-up route.
func TestWithoutRouteHasNoAirframesRoute(t *testing.T) {
	m := core.APMessage{"AirframesAnnotator.TypeCode": "kept-type", "AirframesAnnotator.Instruction": "route-clearance"}
	for _, field := range annotators.AirframesRouteFields {
		m["AirframesAnnotator."+field] = "route-" + field
	}
	got := annotators.WithoutRoute(m)
	if text := fmt.Sprint(got); strings.Contains(text, "route-") || !strings.Contains(text, "kept-type") {
		t.Error(text)
	}
	if m["AirframesAnnotator.Origin"] != "route-Origin" {
		t.Error("the message itself was changed")
	}
}

// A later step that selects Airframes fields gets the credit with them.
func TestFilterKeepsTheAirframesCredit(t *testing.T) {
	message := func() core.APMessage {
		return core.APMessage{"AirframesAnnotator.TypeCode": "C680", "AirframesAnnotator.Model": "JET 1",
			"AirframesAnnotator.Credit": annotators.AirframesCredit, core.ACARSProcessorPrefix + "TailCode": "N00001"}
	}
	for _, tc := range []struct {
		selected []string
		credit   bool
	}{
		{[]string{"AirframesAnnotator.TypeCode"}, true},
		{[]string{core.ACARSProcessorPrefix + "TailCode"}, false},
	} {
		m := message()
		if _, _, err := (filters.FilterStep{SelectedFields: tc.selected}).Filter(nil, m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["AirframesAnnotator.Credit"]; ok != tc.credit || m["AirframesAnnotator.Model"] != nil {
			t.Errorf("%v: %v", tc.selected, m)
		}
	}
}

// cpdlcText is a made-up FANS-1/A message with its checksum: number, the number
// it answers (none if negative) and elements that carry no value.
func cpdlcText(ground string, number, reference int, elements ...int) string {
	var bits []byte
	put := func(value, width int) {
		for i := width - 1; i >= 0; i-- {
			bits = append(bits, byte(value>>i&1))
		}
	}
	// An element is chosen with as many bits in either direction.
	const choice = 8
	more, referred := len(elements) > 1, reference >= 0
	flag := map[bool]int{true: 1}
	put(flag[more], 1)
	put(flag[referred], 1)
	put(0, 1) // no timestamp
	put(number, 6)
	if referred {
		put(reference, 6)
	}
	put(elements[0], choice)
	if more {
		put(len(elements)-2, 2)
		for _, element := range elements[1:] {
			put(element, choice)
		}
	}
	body := make([]byte, (len(bits)+7)/8)
	for i, bit := range bits {
		body[i/8] |= bit << (7 - i%8)
	}
	// The checksum reads one byte of each rune.
	checked := []rune("AT1.N00001")
	for _, b := range body {
		checked = append(checked, rune(b))
	}
	return fmt.Sprintf("/%s.AT1.N00001%X%04X", ground, body, core.CRCGenibus(string(checked)))
}

// Elements by their number.
const (
	downlinkWILCO, downlinkUNABLE = 0, 1
	uplinkUNABLE, uplinkSTANDBY   = 0, 1
)

const replyAt = 1750000000

type airframesUplink struct {
	Label     string `json:"label"`
	Text      string `json:"text"`
	Direction string `json:"linkDirection"`
	Timestamp string `json:"timestamp"`
}

// uplinkBefore was sent this long before the reply.
func uplinkBefore(age time.Duration, text string) airframesUplink {
	return airframesUplink{"AA", text + "\r\n", "uplink", time.Unix(replyAt, 0).Add(-age).UTC().Format(time.RFC3339Nano)}
}

// instructionServer has the made-up aircraft and these CPDLC messages of it.
func instructionServer(t *testing.T, sent ...airframesUplink) *testutil.FakeServer {
	f := airframesServer(t)
	known := f.Respond
	f.Respond = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("text") == "" {
			known(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(sent)
	}
	return f
}

func cpdlcReply(t *testing.T, icao, text string) core.APMessage {
	t.Helper()
	b, err := json.Marshal(map[string]any{"label": "BA", "block_id": "1", "tail": "N00001", "icao": icao, "text": text, "timestamp": replyAt})
	if err != nil {
		t.Fatal(err)
	}
	return testutil.DecodeACARS(t, string(b)).Prepare()
}

// instructionQueries are the requests for CPDLC messages.
func instructionQueries(f *testutil.FakeServer) (queries []string) {
	for _, r := range f.All() {
		if strings.Contains(r.Query, "text=") {
			queries = append(queries, r.Query)
		}
	}
	return queries
}

func TestAirframesInstruction(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const ground = "USADCXA"
	reply := cpdlcText(ground, 9, 5, downlinkWILCO)
	asked := cpdlcText(ground, 5, -1, uplinkSTANDBY)
	good := uplinkBefore(time.Minute, asked)
	downlink := good
	downlink.Direction = "downlink"
	damaged := good
	damaged.Text = asked[:len(asked)-4] + "0000"
	if strings.HasSuffix(asked, "0000") {
		t.Fatal("the checksum is already 0000")
	}
	for name, tc := range map[string]struct {
		sent []airframesUplink
		want any
	}{
		"match":            {[]airframesUplink{good}, "STANDBY"},
		"two elements":     {[]airframesUplink{uplinkBefore(time.Minute, cpdlcText(ground, 5, -1, uplinkSTANDBY, uplinkUNABLE))}, "STANDBY\nUNABLE"},
		"the latest":       {[]airframesUplink{uplinkBefore(3*time.Minute, cpdlcText(ground, 5, -1, uplinkUNABLE)), good, uplinkBefore(2*time.Minute, cpdlcText(ground, 5, -1, uplinkUNABLE))}, "STANDBY"},
		"clocks differ":    {[]airframesUplink{uplinkBefore(-3*time.Second, asked)}, "STANDBY"},
		"sent afterwards":  {[]airframesUplink{uplinkBefore(-time.Minute, asked)}, nil},
		"too old":          {[]airframesUplink{uplinkBefore(5*time.Minute+time.Second, asked)}, nil},
		"another number":   {[]airframesUplink{uplinkBefore(time.Minute, cpdlcText(ground, 6, -1, uplinkSTANDBY))}, nil},
		"another facility": {[]airframesUplink{uplinkBefore(time.Minute, cpdlcText("YQXE2YA", 5, -1, uplinkSTANDBY))}, nil},
		"a downlink":       {[]airframesUplink{downlink}, nil},
		"damaged":          {[]airframesUplink{damaged}, nil},
		"nothing heard":    {[]airframesUplink{}, nil},
	} {
		f := instructionServer(t, tc.sent...)
		a := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
		got, err := a.Annotate(testutil.UnpacedStore(f.URL), cpdlcReply(t, "ABC123", reply))
		if err != nil {
			t.Fatal(name, err)
		}
		if got[a.Name()+".Instruction"] != tc.want {
			t.Errorf("%s: %q, want %q", name, got[a.Name()+".Instruction"], tc.want)
		}
		if queries := instructionQueries(f); len(queries) != 1 || queries[0] != "icao=ABC123&timeframe=last-hour&limit=100&text=.AT1" {
			t.Errorf("%s: asked %q", name, queries)
		}
	}
}

// The address may come from the tail code, and an answer is never used again.
func TestAirframesInstructionIsAskedEveryTime(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	f := instructionServer(t, uplinkBefore(time.Minute, cpdlcText("USADCXA", 5, -1, uplinkSTANDBY)))
	a, s := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, core.NewStore()
	m := cpdlcReply(t, "", cpdlcText("USADCXA", 9, 5, downlinkUNABLE))
	for range 2 {
		got, err := a.Annotate(s, m)
		if err != nil || got[a.Name()+".Instruction"] != "STANDBY" || got[a.Name()+".Credit"] != annotators.AirframesCredit {
			t.Fatal(err, got)
		}
	}
	if n := len(instructionQueries(f)); n != 2 {
		t.Errorf("asked %d times, want 2", n)
	}
}

// A VDL2 reply the Airframes decoder cannot read is read from libacars.
func TestAirframesInstructionFromLibacars(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for facility, want := range map[string]any{"USADCXA": "STANDBY", "YQXE2YA": nil} {
		f := instructionServer(t, uplinkBefore(time.Minute, cpdlcText("USADCXA", 5, -1, uplinkSTANDBY)))
		a := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}
		m := testutil.DecodeVDLM2(t, fmt.Sprintf(`{"vdl2":{"t":{"sec":%d},"avlc":{"src":{"addr":"ABC123","type":"Aircraft"},"acars":{"label":"H1","msg_text":"made up","arinc622":{"crc_ok":true,"gs_addr":%q,"cpdlc":{"atc_downlink_msg":{"header":{"msg_id":9,"msg_ref":5},"atc_downlink_msg_element_id":{"choice_label":"UNABLE"}}}}}}}}`, replyAt, facility)).Prepare()
		got, err := a.Annotate(testutil.UnpacedStore(f.URL), m)
		if err != nil {
			t.Fatal(err)
		}
		if got[a.Name()+".Instruction"] != want {
			t.Errorf("%s: %v, want %v", facility, got[a.Name()+".Instruction"], want)
		}
	}
}

// Only an aircraft's reply has an instruction to look for.
func TestAirframesInstructionOnlyForReplies(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	f := instructionServer(t)
	a, s := annotators.AirframesAnnotator{Enabled: true, APIKey: "made-up", URL: f.URL}, core.NewStore()
	reply := cpdlcText("USADCXA", 9, 5, downlinkWILCO)
	request := cpdlcReply(t, "ABC123", cpdlcText("USADCXA", 9, -1, downlinkUNABLE))
	fromGround := cpdlcReply(t, "ABC123", reply)
	fromGround[core.ACARSProcessorPrefix+"From"] = core.FromGroundStation
	otherKind := cpdlcReply(t, "ABC123", reply)
	otherKind[core.ACARSProcessorPrefix+"Kind"] = core.KindACARS
	for _, m := range []core.APMessage{request, fromGround, otherKind} {
		if _, err := a.Annotate(s, m); err != nil {
			t.Fatal(err)
		}
	}
	if queries := instructionQueries(f); len(queries) != 0 {
		t.Errorf("asked %q", queries)
	}
}
