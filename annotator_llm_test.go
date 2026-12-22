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
	m, err := llmAnnotator(server.URL).Annotate(s, receivedMessage())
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
		"ACARSProcessor.MessageText":              "MADE UP MESSAGE",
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
	if code := replay(writeLines(t, `{"timestamp":1600000000,"label":"H1","tail":"N00001","text":"MADE UP"}`), &out); code != 0 {
		t.Fatalf("exit %d\n%s", code, out.String())
	}
	for _, want := range []string{`LLMSummary: "a made-up summary"`, `LLMExtracted.Runway: "28L"`, `message: "MADE UP"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "Annotators were skipped") {
		t.Errorf("output:\n%s", out.String())
	}
}
