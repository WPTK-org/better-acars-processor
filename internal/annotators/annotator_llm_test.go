package annotators_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestLLMAnnotatorFields(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.FakeModel(t, "<think>hmm</think>"+testutil.Annotation("a summary"))
	input := testutil.ReceivedMessage()
	input[core.ACARSProcessorPrefix+"MessageText"] = "MADE UP DA KATL AA KSFO 28L 1830"
	m, err := testutil.MakeLLMAnnotator(server.URL).Annotate(s, input)
	if err != nil {
		t.Fatal(err)
	}
	for field, want := range map[string]any{
		"ACARSProcessor.LLMModelFeedbackText":     "done",
		"ACARSProcessor.LLMProcessedNumber":       int64(100),
		"ACARSProcessor.LLMProcessedText":         "made up",
		"ACARSProcessor.LLMYesNoQuestionAnswer":   true,
		"ACARSProcessor.LLMSummary":               "a summary",
		"ACARSProcessor.LLMExplanation":           "why",
		"ACARSProcessor.LLMExtracted.Origin":      "KATL",
		"ACARSProcessor.LLMExtracted.Runway":      "28L",
		"LLMAnnotator.Extracted.EstimatedArrival": "1830",
		"ACARSProcessor.MessageText":              "MADE UP DA KATL AA KSFO 28L 1830",
	} {
		if m[field] != want {
			t.Errorf("%s = %#v, want %#v", field, m[field], want)
		}
	}
	// Nothing but the fields defined here.
	for field := range m {
		if strings.Contains(field, "LLM") && !strings.Contains(strings.Join(testutil.MakeLLMAnnotator("").GetDefaultFields(), " ")+" ", field+" ") {
			t.Errorf("unlisted field %s", field)
		}
	}
	if c := testutil.SentChat(t, server.All()[0]); c.MaxCompletionTokens != 1536 || len(c.Messages) != 2 {
		t.Errorf("request %+v", c)
	}
}

func TestLLMAnnotatorSelectedFields(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	a := testutil.MakeLLMAnnotator(testutil.FakeModel(t, testutil.Annotation("x")).URL)
	a.SelectedFields = []string{"ACARSProcessor.LLMSummary"}
	m, err := a.Annotate(s, testutil.ReceivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m["ACARSProcessor.LLMSummary"] != "x" || m["ACARSProcessor.LLMExplanation"] != nil || m["ACARSProcessor.MessageText"] == nil {
		t.Errorf("%v", m)
	}
}

// The annotator runs last, after the lookups.
func TestLLMAnnotatorRunsLast(t *testing.T) {
	var step annotators.AnnotateStep
	modules := step.Modules()
	if modules[len(modules)-1] != core.Annotator(&step.LLM) {
		t.Error("another annotator runs after the LLM")
	}
}

func TestDryRunReplayShowsTheFields(t *testing.T) {
	server := testutil.FakeModel(t, testutil.Annotation("a made-up summary"))
	testutil.UseConfig(t, config.Config{Steps: []config.ProcessingStep{{Annotate: annotators.AnnotateStep{LLM: testutil.MakeLLMAnnotator(server.URL)}}}})
	oldDB, oldPath, oldDry := core.DB, core.SqlitePath, core.DryRun
	t.Cleanup(func() {
		if sqlDB, err := core.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		core.DB, core.SqlitePath, core.DryRun = oldDB, oldPath, oldDry
	})
	testutil.ResetStats(t)
	core.DryRun = true
	var out strings.Builder
	if code := app.Replay(testutil.WriteLines(t, `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"MADE UP 28L"}`), &out); code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	for _, want := range []string{`LLMSummary: "a made-up summary"`, `LLMExtracted.Runway: "28L"`, `message: "MADE UP 28L"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Annotators were skipped") {
		t.Errorf("output:\n%s", out.String())
	}
}

// A small model puts machine data in these, so each must have its own shape and
// be in the message.
func TestLLMExtractedValuesAreChecked(t *testing.T) {
	const text = "MADE UP DA ZZZA ORG ZZB ZZ/99.9,-99.9 RWY 04L 36 37 GATE B12 T5 ETA 1830 0915 2575 FDQZZ0001 7"
	for _, tc := range []struct{ field, value, want string }{
		{"origin", "ZZZA", "ZZZA"},
		{"runway", " 04L ", "04L"},
		{"gate", "B12\n", "B12"},
		{"origin", "zzb", "ZZB"},
		{"origin", "FDQZZ0001", ""},
		{"destination", "99.9,-99.9", ""},
		{"destination", "ZZ", ""},
		{"destination", "QQQQ", ""}, // not in the message
		{"runway", "04L", "04L"},
		{"runway", "4L", "4L"},
		{"runway", "36", "36"},
		{"runway", "37", ""},
		{"runway", "2575", ""},
		{"runway", "22", ""},
		{"gate", "B12", "B12"},
		{"gate", "T5", "T5"},
		{"gate", "FDQZZ0001", ""},
		{"gate", "ZZZA", ""},
		{"estimated_arrival", "1830", "1830"},
		{"estimated_arrival", "09:15", "09:15"},
		{"estimated_arrival", "2575", ""},
		{"estimated_arrival", "99.9,-99.9", ""},
		{"estimated_arrival", "1200", ""},
	} {
		var reply map[string]any
		if err := json.Unmarshal([]byte(testutil.Annotation("kept")), &reply); err != nil {
			t.Fatal(err)
		}
		extracted := map[string]any{"origin": "", "destination": "", "runway": "", "gate": "", "estimated_arrival": ""}
		extracted[tc.field] = tc.value
		reply["extracted"] = extracted
		content, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		s := testutil.LLMEnv(t, core.LLMSettings{})
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = text
		m, err = testutil.MakeLLMAnnotator(testutil.FakeModel(t, string(content)).URL).Annotate(s, m)
		if err != nil {
			t.Fatal(err)
		}
		name := map[string]string{"origin": "Origin", "destination": "Destination", "runway": "Runway", "gate": "Gate", "estimated_arrival": "EstimatedArrival"}[tc.field]
		got, _ := m["ACARSProcessor.LLMExtracted."+name].(string)
		if got != tc.want || m["ACARSProcessor.LLMSummary"] != "kept" {
			t.Errorf("%s %q: %q, want %q", tc.field, tc.value, got, tc.want)
		}
	}
}

// A value must be a word of the message, not part of one.
func TestLLMExtractedValuesAreWords(t *testing.T) {
	for _, tc := range []struct {
		label, text, origin, destination, runway, gate, arrival string
		kept                                                    string
	}{
		{text: "FUEL 12750 LBS", runway: "27"},
		{text: "SEAT 21 PAX 31", gate: "1"},
		{text: "WEATHER THERE", origin: "THE"},
		{text: "SQ 118305 REF AB7", gate: "B7", arrival: "1830"},
		{text: "CLRD RW27L", runway: "27L", kept: "27L"},
		{text: "CLRD RWY27", runway: "27", kept: "27"},
		{text: "RWY 27L IN USE", runway: "27", kept: "27"},
		{text: "RW27 IN USE", runway: "27L"},
		// A runway in a report we can read, which writes it without a word for it.
		{label: "36", text: "12,C,01,01JAN26,020304,30.50,-81.75,35012,12345,KZZA,KZZB,KZZB,09/-,,,", destination: "KZZB", runway: "09", kept: "KZZB 09"},
		{label: "36", text: "12,C,01,01JAN26,020304,30.50,-81.75,35012,12345,KZZA,KZZB,KZZB,09/-,,,", runway: "35"},
		{label: "36", text: "12,C,01,01JAN26,020304,30.50,-81.75,35012,12345,KZZA,KZZB,KZZB,09/-,,,", runway: "9", kept: "09"},
		// A format whose lines end as they were sent.
		{label: "1L", text: "MADE UP\n/DEP KZZA/DES KZZB/ETA 170642\n/ALT 350", destination: "KZZB", arrival: "1706", kept: "KZZB 1706"},
		{text: "GATE B7", gate: "B7", kept: "B7"},
		{text: "GATE:B7", gate: "B7", kept: "B7"},
		{text: "GTB7", gate: "B7", kept: "B7"},
		{text: "ETA1830Z", arrival: "1830", kept: "1830"},
		{text: "ETA 18:30", arrival: "1830", kept: "1830"},
		// An airport counts only where the message says which end it is.
		{text: "DEST:KZZB", destination: "KZZB", kept: "KZZB"},
		{text: "RP:DA:KZZA:AA:KZZB:CR:X", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{label: "H1", text: "PRG/TS235045,121526/DTKZZB,28R,113,004645,1D", destination: "KZZB", arrival: "0046", kept: "KZZB 0046"},
		{label: "H1", text: "PRG/FNZZZ1/DTKZZB,22O,104,170642,2E", arrival: "1706", kept: "1706"},
		{label: "21", text: "POSN 30.100W 82.100, 209,151548,34964,269, 161,-46,170642,KZZB", destination: "KZZB", arrival: "17:06", kept: "KZZB 17:06"},
		{text: "DIVERTING TO KZZB", destination: "KZZB", kept: "KZZB"},
		{text: "DEPARTED FROM KZZA", origin: "KZZA", kept: "KZZA"},
		// Headers, addresses and ground stations are neither.
		{text: "151245 KZZA KZZB6", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "OS KZZA /FTM", destination: "KZZA", kept: "KZZA"},
		{text: "/FB 0112/AD KZZB/N30.1", destination: "KZZB", kept: "KZZB"},
		{text: "ZZAZZB", origin: "ZZA", destination: "ZZB"},
		{text: "151245 KZZA KZZB6", destination: "KZZB"},
		{text: "3J01 DSPTCH 0535/20 KZZA/KZZB .N1", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "REP291,00,4/\r\nTRP KZZA KZZB  8 8", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "151245 KZZA KZZB6", origin: "KZZB", destination: "KZZA"},
		// Spaced or slashed apart only as the known headers write them.
		{text: "01 WXRQ   0863/14 KZZA/KZZB .N1", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "/C4 DISP MSG       / KZZA KZZB 14 055419", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "PLF 1 15DEC26 0609 N1 ZZA2795 KZZA/KZZB BCG59", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "15224H KZZA KZZB7", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "REQ METAR 1830 KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "DEST ALTN\r\nKZZA KZZB 1830", origin: "KZZA", destination: "KZZB"},
		{text: "ALTNS KZZA KZZB 2", origin: "KZZA", destination: "KZZB"},
		{text: "DIV 1830 KZZA/KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "1830 KZZC KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "PLS SEND 2 KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "METAR KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "1830 MAY DIVERT KZZA/KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "REQ WX 1830 KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "1830 ONE\r\nTWO\r\nTHREE\r\n1830 KZZA KZZB", origin: "KZZA", destination: "KZZB"},
		// Letters and a number run into the pair.
		{text: "CRZN39463KZZAKZZB1712", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "HYDN76528171226KZZAKZZB3880", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		// A route pair in an automatic report counts.
		{text: "ABS001  KZZAKZZB215", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "KZZAKZZB", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "++865,N1,WN1,KZZA,KZZB,1945", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "WN1,KZZA,KZZB", origin: "KZZB", destination: "KZZA"},
		{text: "MAY DIVERT TO KZZB", destination: "KZZB"},
		{text: "HOWS KZZB WX", destination: "KZZB"},
		{text: "DA:KZZA", destination: "KZZA"},
		// Column headings do not say which code is which.
		{text: "ORIG DEST\r\nKZZA KZZB", destination: "KZZA"},
		{text: "ORIG/DEST KZZA/KZZB", origin: "KZZB", destination: "KZZA"},
		// Diverting from somewhere to somewhere.
		{text: "DIVERTING FROM KZZA TO KZZB", origin: "KZZA", destination: "KZZB", kept: "KZZB"},
		// Possible diversions and alternates.
		{text: "IF WE END UP DIVERTING TO KZZB", destination: "KZZB"},
		{text: "ALTERNATE DEST KZZB", destination: "KZZB"},
		{text: "ALTN DEST KZZB", destination: "KZZB"},
		// A route pair heads a report; further down it may be a list of airports.
		{text: "151245 XX\r\nCOULD DIVERT\r\nOR RETURN\r\nKZZA,KZZB", origin: "KZZA", destination: "KZZB"},
		{text: "76401\r\n02E15KZZAKZZB\r\nN1", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "76401\r\n\r\nC1,.N1,KZZA,KZZB,X", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "SEE /DTKZZB", destination: "KZZB"},
		{label: "H1", text: "PRG/TS123456,010126/DTKZZB,35L,122,,1D", destination: "KZZB", kept: "KZZB"},
		{text: "151042/INRANG/DS KZZB/ETA 0635", destination: "KZZB", arrival: "0635", kept: "KZZB 0635"},
		{text: "OS KZZB /IR KZZB1711", destination: "KZZB", arrival: "1711", kept: "KZZB"},
		{text: "SEE OS KZZB /FTM", destination: "KZZB"},
		{text: "AD KZZB", destination: "KZZB"},
		// Position reports of label 14, the UPS header and the Delta one.
		{label: "14", text: "3,,,Y,N,Y,KZZB,082906,6393,,,", destination: "KZZB", arrival: "0829", kept: "KZZB 0829"},
		{label: "3F", text: "150521 15ZZA ZZB 0623N", origin: "ZZA", destination: "ZZB", arrival: "0623", kept: "ZZA ZZB 0623"},
		{label: "3F", text: "151212 15ZZA ZZB", origin: "ZZA", destination: "ZZB", kept: "ZZA ZZB"},
		{label: "3F", text: "151027 15ZZA ZZB 1107NJ", arrival: "1107", kept: "1107"},
		// A latitude after the route is no arrival time.
		{label: "3F", text: "150521 15ZZA ZZB 2119N15755W 350", arrival: "2119"},
		{label: "3F", text: "151212 15ZZA ZZB 1826N 06600W", arrival: "1826"},
		{label: "3F", text: "151212 15ZZA ZZB", origin: "ZZB", destination: "ZZA"},
		{text: "/WX02EN15KZZAKZZB", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		// A time with seconds counts only in the two formats that hold an arrival time.
		{text: "SENT 170642", arrival: "1706"},
		{text: "DAY TIME 191130", arrival: "1911"},
		{label: "21", text: "POSN 30.100W 82.100, 209,151548,34964,269, 161,-46,170642,KZZB", arrival: "1515"},
		{text: "EON1201", arrival: "1201", kept: "1201"},
	} {
		a := annotators.LLMAnswer{Extracted: annotators.LLMExtracted{Origin: tc.origin, Destination: tc.destination, Runway: tc.runway, Gate: tc.gate, EstimatedArrival: tc.arrival}}
		text := tc.text
		if tc.label == "H1" {
			// These reports end in a checksum.
			text += fmt.Sprintf("%04X", core.CRCGenibus(text))
		}
		a.Clean(tc.label, text)
		e := a.Extracted
		got := strings.Join(strings.Fields(strings.Join([]string{e.Origin, e.Destination, e.Runway, e.Gate, e.EstimatedArrival}, " ")), " ")
		if got != tc.kept {
			t.Errorf("%q: kept %q, want %q", tc.text, got, tc.kept)
		}
	}
}
