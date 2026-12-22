package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// hostileModel puts what names people and the aircraft in every text it is
// asked for, under either module.
func hostileModel(t *testing.T) *fakeServer {
	t.Helper()
	const echo = "ECHOED CAPT JONES EMP 123456 XY42 N123AB ABC123"
	verdict, err := json.Marshal(map[string]any{"interesting": true, "score": 9, "category": echo, "reason": echo})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := json.Marshal(map[string]any{
		"model_feedback": echo, "processed_number": 42, "processed_text": echo,
		"question_answer": true, "summary": echo, "explanation": echo, "translation": echo,
		"extracted": map[string]any{"origin": "KZZA", "destination": "KZZB", "runway": "27L", "gate": "B7", "estimated_arrival": "1830"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := newFakeServer(t)
	f.respond = func(w http.ResponseWriter, _ *http.Request) {
		content := string(answer)
		if strings.Contains(f.all()[len(f.all())-1].Body, `"name":"verdict"`) {
			content = string(verdict)
		}
		_, _ = io.WriteString(w, chatReply(content, "stop", 10))
	}
	return f
}

const llmFieldsTemplate = `{{ index . "ACARSProcessor.LLMSummary" }}|{{ index . "LLMAnnotator.Summary" }}|` +
	`{{ index . "ACARSProcessor.LLMProcessedText" }}|{{ index . "LLMAnnotator.ProcessedText" }}|` +
	`{{ index . "ACARSProcessor.LLMExtracted.Gate" }}|{{ index . "LLMAnnotator.Extracted.Origin" }}|` +
	`{{ index . "ACARSProcessor.MessageText" }}`

// No field a model wrote, under either name, is left for a public receiver
// after redaction, whichever step redacts.
func TestRedactionLeavesNothingAModelWrote(t *testing.T) {
	model := hostileModel(t)
	annotate := AnnotateStep{LLM: llmAnnotator(model.URL)}
	// Selecting them does not keep them.
	annotate.LLM.SelectedFields = []string{"ACARSProcessor.LLMSummary", "LLMAnnotator.Summary", "LLMAnnotator.Extracted.Origin"}
	on := RedactStep{Enabled: true}
	public := PublicPosting{Public: true}
	text := sensitiveMessage()[ACARSProcessorPrefix+"MessageText"].(string) + " KZZA KZZB RWY 27L GATE B7 ETA 1830"

	for name, layout := range map[string]func(send ReceiverStep) []ProcessingStep{
		"same step": func(send ReceiverStep) []ProcessingStep {
			return []ProcessingStep{{Filter: FilterStep{LLM: llmFilter(model.URL)}, Annotate: AnnotateStep{LLM: llmAnnotator(model.URL)}, Redact: on, Send: send}}
		},
		"a later step, with SelectedFields": func(send ReceiverStep) []ProcessingStep {
			return []ProcessingStep{{Annotate: annotate}, {Redact: on, Send: send}}
		},
		"before, between and after": func(send ReceiverStep) []ProcessingStep {
			return []ProcessingStep{{Redact: on}, {Annotate: annotate}, {Redact: on, Send: send}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := llmEnv(t, LLMSettings{})
			webhook, templated, discord := newFakeServer(t), newFakeServer(t), newFakeServer(t)
			broker := newFakeBroker(t)
			send := ReceiverStep{
				Webhook: WebHookReceiver{PublicPosting: public, URL: webhook.URL, Method: "POST",
					PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`},
				Discord: DiscordReceiver{PublicPosting: public, URL: discord.URL, MessageGoTemplate: llmFieldsTemplate},
				MQTT:    MQTTReceiver{PublicPosting: public, Broker: broker.address, TopicPrefix: "test", QoS: 1},
			}
			m := sensitiveMessage()
			m[ACARSProcessorPrefix+"MessageText"] = text
			newPipeline(layout(send), s).process(APMessageQeueueItem{APMessage: m})
			if err := sendTo(s, &WebHookReceiver{PublicPosting: public, URL: templated.URL, Method: "POST", PayloadGoTemplate: llmFieldsTemplate},
				Delivery{Message: (RedactStep{Enabled: true}).apply(m), redacted: true}); err != nil {
				t.Fatal(err)
			}
			broker.next(t, "test/status")
			for what, sent := range map[string]string{
				"webhook": onlyRequest(t, webhook).Body, "template": onlyRequest(t, templated).Body,
				"Discord": onlyRequest(t, discord).Body, "MQTT": string(broker.next(t, "test/message").Payload),
			} {
				assertNoSecrets(t, what, sent)
				for _, written := range []string{"ECHOED", "LLM", "Extracted"} {
					if strings.Contains(sent, written) {
						t.Errorf("%s has %q: %s", what, written, sent)
					}
				}
			}
		})
	}
}

// A model asked after redaction sees the redacted text only, and what it adds
// is not sent to a public receiver until it is redacted again.
func TestModelAfterRedaction(t *testing.T) {
	model := hostileModel(t)
	s := llmEnv(t, LLMSettings{})
	out := newFakeServer(t)
	send := ReceiverStep{Webhook: WebHookReceiver{PublicPosting: PublicPosting{Public: true}, URL: out.URL, Method: "POST", PayloadGoTemplate: "x"}}
	newPipeline([]ProcessingStep{
		{Redact: RedactStep{Enabled: true}},
		{Filter: FilterStep{LLM: llmFilter(model.URL)}, Annotate: AnnotateStep{LLM: llmAnnotator(model.URL)}, Send: send},
	}, s).process(APMessageQeueueItem{APMessage: sensitiveMessage()})
	if len(model.all()) != 2 {
		t.Fatalf("%d requests to the model", len(model.all()))
	}
	for _, request := range model.all() {
		assertNoSecrets(t, "the request to the model", sentChat(t, request).Messages[1].Content)
	}
	if len(out.all()) != 0 {
		t.Errorf("sent %v", out.all())
	}
}

// The cooldown counts only what the model keeps, and the model is not asked
// about what the cooldown would drop.
func TestLLMFilterRunsBeforeTheCooldown(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	server := newFakeServer(t)
	server.respond = func(w http.ResponseWriter, _ *http.Request) {
		content := yes
		if strings.Contains(server.all()[len(server.all())-1].Body, "ROUTINE") {
			content = no
		}
		_, _ = io.WriteString(w, chatReply(content, "stop", 10))
	}
	step := FilterStep{LLM: llmFilter(server.URL), Cooldown: CooldownFilter{Seconds: 600, memory: newCooldownMemory()}}
	for i, c := range []struct {
		text     string
		filtered bool
		asked    int
	}{{"ROUTINE", true, 1}, {"CREW", false, 2}, {"MORE", true, 2}} {
		m := receivedMessage()
		m[ACARSProcessorPrefix+"MessageText"] = c.text
		name, filtered, _ := step.Filter(s, m)
		if filtered != c.filtered || len(server.all()) != c.asked {
			t.Errorf("message %d: filtered %v by %q, %d requests", i+1, filtered, name, len(server.all()))
		}
	}
}

// SkipRemainingFilters skips only after a verdict, not for want of one. A
// filter in Shadow mode changes nothing, failing or not.
func TestLLMWithoutAVerdictDoesNotSkipLaterFilters(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	for name, c := range map[string]struct {
		url     string
		waited  time.Duration
		skipped bool
		// Beside another filter, the model's in Shadow mode.
		shadow bool
	}{
		"a verdict":         {fakeModel(t, yes).URL, 0, true, false},
		"no answer":         {downURL(t), 0, false, false},
		"not asked":         {fakeModel(t, yes).URL + "/other", time.Hour, false, false},
		"shadow, no answer": {downURL(t), 0, true, true},
	} {
		step := FilterStep{LLM: llmFilter(c.url), SkipRemainingFilters: true}
		if c.shadow {
			step.LLM.Shadow, step.Builtin.HasText = true, new(true)
		}
		if c.waited > 0 {
			step.LLM.received = time.Now().Add(-c.waited)
		}
		m := receivedMessage()
		m[ACARSProcessorPrefix+"MessageText"] = name
		_, filtered, sure, err := step.run(s, m, sighting{})
		// What went wrong in Shadow mode is still said.
		if filtered || sure != c.skipped || c.shadow && err == nil {
			t.Errorf("%s: filtered %v, sure %v", name, filtered, sure)
		}
		if errs := step.checkStep(); len(errs) != 0 {
			t.Errorf("%s: %v", name, errs)
		}
	}
}

// A block held for its longest copy has not waited for the workers.
func TestLLMAsksAboutAHeldBlock(t *testing.T) {
	s := llmEnv(t, LLMSettings{})
	config.ACARSProcessorSettings.ACARSHub.Intake.WaitForLongestSeconds = 2
	server := fakeModel(t, yes)
	f := llmFilter(server.URL)
	f.Timeout = 1
	q := newMessageQueue(1)
	ingest("test", "", []byte(`{"timestamp":1600000000,"label":"H1","msgno":"M01A","tail":"N00001","text":"MADE UP"}`), q, q.add)
	if len(q.messages) != 0 {
		t.Fatal("not held")
	}
	select {
	case item := <-q.messages:
		newPipeline([]ProcessingStep{{Filter: FilterStep{LLM: f}}}, s).process(item)
	case <-time.After(5 * time.Second):
		t.Fatal("never released")
	}
	if len(server.all()) != 1 {
		t.Errorf("%d requests", len(server.all()))
	}
}
