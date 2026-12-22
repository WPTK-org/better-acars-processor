package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// annotation is a full reply, with the given summary.
func annotation(summary string) string {
	b, err := json.Marshal(map[string]any{
		"model_feedback": "done", "processed_number": 250, "processed_text": "made up",
		"question_answer": true, "summary": summary, "explanation": "why", "translation": "",
		"extracted": map[string]any{"origin": "KATL", "destination": "KSFO", "runway": "28L", "gate": "", "estimated_arrival": "1830"},
	})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func llmAnnotator(url string) LLMAnnotator {
	return LLMAnnotator{LLMEndpoint: LLMEndpoint{URL: url + "/v1", Model: "made-up", UserPrompt: "Explain it."}}
}

func TestLLMAnnotatorFields(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	server := fakeModel(t, "<think>hmm</think>"+annotation("a summary"))
	input := receivedMessage()
	input[ACARSProcessorPrefix+"MessageText"] = "MADE UP KATL KSFO 28L 1830"
	m, err := llmAnnotator(server.URL).Annotate(s, input)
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
		"ACARSProcessor.MessageText":              "MADE UP KATL KSFO 28L 1830",
	} {
		if m[field] != want {
			t.Errorf("%s = %#v, want %#v", field, m[field], want)
		}
	}
	// Nothing but the fields defined here.
	for field := range m {
		if strings.Contains(field, "LLM") && !strings.Contains(strings.Join(llmAnnotator("").GetDefaultFields(), " ")+" ", field+" ") {
			t.Errorf("unlisted field %s", field)
		}
	}
	if c := sentChat(t, server.all()[0]); c.MaxCompletionTokens != 1536 || len(c.Messages) != 2 {
		t.Errorf("request %+v", c)
	}
}

func TestLLMAnnotatorSelectedFields(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	a := llmAnnotator(fakeModel(t, annotation("x")).URL)
	a.SelectedFields = []string{"ACARSProcessor.LLMSummary"}
	m, err := a.Annotate(s, receivedMessage())
	if err != nil {
		t.Fatal(err)
	}
	if m["ACARSProcessor.LLMSummary"] != "x" || m["ACARSProcessor.LLMExplanation"] != nil || m["ACARSProcessor.MessageText"] == nil {
		t.Errorf("%v", m)
	}
}

// The annotator runs last, after the lookups.
func TestLLMAnnotatorRunsLast(t *testing.T) {
	var step AnnotateStep
	modules := step.modules()
	if modules[len(modules)-1] != Annotator(&step.LLM) {
		t.Error("another annotator runs after the LLM")
	}
}

func TestDryRunReplayShowsTheFields(t *testing.T) {
	server := fakeModel(t, annotation("a made-up summary"))
	useConfig(t, Config{Steps: []ProcessingStep{{Annotate: AnnotateStep{LLM: llmAnnotator(server.URL)}}}})
	oldDB, oldPath, oldDry := db, sqlitePath, dryRun
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
		db, sqlitePath, dryRun = oldDB, oldPath, oldDry
	})
	resetStats(t)
	dryRun = true
	var out strings.Builder
	if code := replay(writeLines(t, `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"MADE UP 28L"}`), &out); code != 0 {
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
	const text = "MADE UP ZZZA ZZB ZZ/99.9,-99.9 RWY 04L 36 37 GATE B12 T5 ETA 1830 0915 2575 FDQZZ0001 7"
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
		if err := json.Unmarshal([]byte(annotation("kept")), &reply); err != nil {
			t.Fatal(err)
		}
		extracted := map[string]any{"origin": "", "destination": "", "runway": "", "gate": "", "estimated_arrival": ""}
		extracted[tc.field] = tc.value
		reply["extracted"] = extracted
		content, err := json.Marshal(reply)
		if err != nil {
			t.Fatal(err)
		}
		s := llmEnv(t, LLMSettings{})
		m := receivedMessage()
		m[ACARSProcessorPrefix+"MessageText"] = text
		m, err = llmAnnotator(fakeModel(t, string(content)).URL).Annotate(s, m)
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
		text, origin, destination, runway, gate, arrival string
		kept                                             string
	}{
		{text: "FUEL 12750 LBS", runway: "27"},
		{text: "SEAT 21 PAX 31", gate: "1"},
		{text: "WEATHER THERE", origin: "THE"},
		{text: "SQ 118305 REF AB7", gate: "B7", arrival: "1830"},
		{text: "CLRD RW27L", runway: "27L", kept: "27L"},
		{text: "CLRD RWY27", runway: "27", kept: "27"},
		{text: "RWY 27L IN USE", runway: "27", kept: "27"},
		{text: "RW27 IN USE", runway: "27L"},
		{text: "GATE B7", gate: "B7", kept: "B7"},
		{text: "GATE:B7", gate: "B7", kept: "B7"},
		{text: "GTB7", gate: "B7", kept: "B7"},
		{text: "ETA1830Z", arrival: "1830", kept: "1830"},
		{text: "ETA 18:30", arrival: "1830", kept: "1830"},
		{text: "DEST:KZZB", destination: "KZZB", kept: "KZZB"},
		// Two codes written together count when both are read from the word.
		{text: "KZZAKZZB", origin: "KZZA", destination: "KZZB", kept: "KZZA KZZB"},
		{text: "ZZAZZB", origin: "ZZA", destination: "ZZB", kept: "ZZA ZZB"},
		{text: "KZZAKZZB", origin: "KZZA"},
		{text: "KZZAKZZB", origin: "KZZB", destination: "KZZA"},
	} {
		a := llmAnswer{Extracted: llmExtracted{tc.origin, tc.destination, tc.runway, tc.gate, tc.arrival}}
		a.clean(tc.text)
		e := a.Extracted
		got := strings.Join(strings.Fields(strings.Join([]string{e.Origin, e.Destination, e.Runway, e.Gate, e.EstimatedArrival}, " ")), " ")
		if got != tc.kept {
			t.Errorf("%q: kept %q, want %q", tc.text, got, tc.kept)
		}
	}
}
