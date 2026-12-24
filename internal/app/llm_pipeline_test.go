package app_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// hostileModel puts what names people and the aircraft in every text it is
// asked for, under either module.
func hostileModel(t *testing.T) *testutil.FakeServer {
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
	f := testutil.NewFakeServer(t)
	f.Respond = func(w http.ResponseWriter, _ *http.Request) {
		content := string(answer)
		if strings.Contains(f.All()[len(f.All())-1].Body, `"name":"verdict"`) {
			content = string(verdict)
		}
		_, _ = io.WriteString(w, testutil.ChatReply(content, "stop", 10))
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
	annotate := annotators.AnnotateStep{LLM: testutil.MakeLLMAnnotator(model.URL)}
	// Selecting them does not keep them.
	annotate.LLM.SelectedFields = []string{"ACARSProcessor.LLMSummary", "LLMAnnotator.Summary", "LLMAnnotator.Extracted.Origin"}
	on := receivers.RedactStep{Enabled: true}
	public := core.PublicPosting{Public: true}
	text := testutil.SensitiveMessage()[core.ACARSProcessorPrefix+"MessageText"].(string) + " KZZA KZZB RWY 27L GATE B7 ETA 1830"

	for name, layout := range map[string]func(send receivers.ReceiverStep) []config.ProcessingStep{
		"same step": func(send receivers.ReceiverStep) []config.ProcessingStep {
			return []config.ProcessingStep{{Filter: filters.FilterStep{LLM: testutil.LLMFilter(model.URL)}, Annotate: annotators.AnnotateStep{LLM: testutil.MakeLLMAnnotator(model.URL)}, Redact: on, Send: send}}
		},
		"a later step, with SelectedFields": func(send receivers.ReceiverStep) []config.ProcessingStep {
			return []config.ProcessingStep{{Annotate: annotate}, {Redact: on, Send: send}}
		},
		"before, between and after": func(send receivers.ReceiverStep) []config.ProcessingStep {
			return []config.ProcessingStep{{Redact: on}, {Annotate: annotate}, {Redact: on, Send: send}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := testutil.LLMEnv(t, core.LLMSettings{})
			webhook, templated, discord := testutil.NewFakeServer(t), testutil.NewFakeServer(t), testutil.NewFakeServer(t)
			broker := testutil.NewFakeBroker(t)
			send := receivers.ReceiverStep{
				Webhook: receivers.WebHookReceiver{PublicPosting: public, URL: webhook.URL, Method: "POST",
					PayloadGoTemplate: `{{ range $k, $v := . }}{{ $k }}={{ $v }};{{ end }}`},
				Discord: receivers.DiscordReceiver{PublicPosting: public, URL: discord.URL, MessageGoTemplate: llmFieldsTemplate},
				MQTT:    receivers.MQTTReceiver{PublicPosting: public, Broker: broker.Address, TopicPrefix: "test", QoS: 1},
			}
			m := testutil.SensitiveMessage()
			m[core.ACARSProcessorPrefix+"MessageText"] = text
			app.NewPipeline(layout(send), s).Process(core.APMessageQeueueItem{APMessage: m})
			if err := receivers.SendTo(s, &receivers.WebHookReceiver{PublicPosting: public, URL: templated.URL, Method: "POST", PayloadGoTemplate: llmFieldsTemplate},
				core.Delivery{Message: (receivers.RedactStep{Enabled: true}).Apply(m), Redacted: true}); err != nil {
				t.Fatal(err)
			}
			broker.Next(t, "test/status")
			for what, sent := range map[string]string{
				"webhook": testutil.OnlyRequest(t, webhook).Body, "template": testutil.OnlyRequest(t, templated).Body,
				"Discord": testutil.OnlyRequest(t, discord).Body, "MQTT": string(broker.Next(t, "test/message").Payload),
			} {
				testutil.AssertNoSecrets(t, what, sent)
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
	s := testutil.LLMEnv(t, core.LLMSettings{})
	out := testutil.NewFakeServer(t)
	send := receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{PublicPosting: core.PublicPosting{Public: true}, URL: out.URL, Method: "POST", PayloadGoTemplate: "x"}}
	app.NewPipeline([]config.ProcessingStep{
		{Redact: receivers.RedactStep{Enabled: true}},
		{Filter: filters.FilterStep{LLM: testutil.LLMFilter(model.URL)}, Annotate: annotators.AnnotateStep{LLM: testutil.MakeLLMAnnotator(model.URL)}, Send: send},
	}, s).Process(core.APMessageQeueueItem{APMessage: testutil.SensitiveMessage()})
	if len(model.All()) != 2 {
		t.Fatalf("%d requests to the model", len(model.All()))
	}
	for _, request := range model.All() {
		testutil.AssertNoSecrets(t, "the request to the model", testutil.SentChat(t, request).Messages[1].Content)
	}
	if len(out.All()) != 0 {
		t.Errorf("sent %v", out.All())
	}
}

// The cooldown counts only what the model keeps, and the model is not asked
// about what the cooldown would drop.
func TestLLMFilterRunsBeforeTheCooldown(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		content := testutil.Yes
		if strings.Contains(server.All()[len(server.All())-1].Body, "ROUTINE") {
			content = testutil.No
		}
		_, _ = io.WriteString(w, testutil.ChatReply(content, "stop", 10))
	}
	step := filters.FilterStep{LLM: testutil.LLMFilter(server.URL), Cooldown: filters.CooldownFilter{Seconds: 600, Memory: filters.NewCooldownMemory()}}
	for i, c := range []struct {
		text     string
		filtered bool
		asked    int
	}{{"ROUTINE", true, 1}, {"CREW", false, 2}, {"MORE", true, 2}} {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = c.text
		name, filtered, _ := step.Filter(s, m)
		if filtered != c.filtered || len(server.All()) != c.asked {
			t.Errorf("message %d: filtered %v by %q, %d requests", i+1, filtered, name, len(server.All()))
		}
	}
}

// SkipRemainingFilters skips only after a verdict, not for want of one. A
// filter in Shadow mode changes nothing, failing or not.
func TestLLMWithoutAVerdictDoesNotSkipLaterFilters(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	for name, c := range map[string]struct {
		url     string
		waited  time.Duration
		skipped bool
		// Beside another filter, the model's in Shadow mode.
		shadow bool
	}{
		"a verdict":         {testutil.FakeModel(t, testutil.Yes).URL, 0, true, false},
		"no answer":         {testutil.DownURL(t), 0, false, false},
		"not asked":         {testutil.FakeModel(t, testutil.Yes).URL + "/other", time.Hour, false, false},
		"shadow, no answer": {testutil.DownURL(t), 0, true, true},
	} {
		step := filters.FilterStep{LLM: testutil.LLMFilter(c.url), SkipRemainingFilters: true}
		if c.shadow {
			step.LLM.Shadow, step.Builtin.HasText = true, new(true)
		}
		if c.waited > 0 {
			step.LLM.Received = time.Now().Add(-c.waited)
		}
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = name
		_, filtered, sure, err := step.Run(s, m, core.Sighting{})
		// What went wrong in Shadow mode is still said.
		if filtered || sure != c.skipped || c.shadow && err == nil {
			t.Errorf("%s: filtered %v, sure %v", name, filtered, sure)
		}
		if errs := step.CheckStep(); len(errs) != 0 {
			t.Errorf("%s: %v", name, errs)
		}
	}
}

// A block held for its longest copy has not waited for the workers.
func TestLLMAsksAboutAHeldBlock(t *testing.T) {
	// Out here, so a real server will do: it answers at once.
	server := testutil.FakeModel(t, testutil.Yes)
	testutil.Bubble(t, func(t *testing.T) { asksAboutAHeldBlock(t, server) })
}

func asksAboutAHeldBlock(t *testing.T, server *testutil.FakeServer) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	core.Settings.ACARSHub.Intake.WaitForLongestSeconds = 2
	f := testutil.LLMFilter(server.URL)
	f.Timeout = 1
	q := app.NewMessageQueue(1)
	app.Ingest("test", "", []byte(`{"timestamp":1600000000,"label":"H1","msgno":"M01A","tail":"N00001","text":"MADE UP"}`), q, q.Add)
	if len(q.Messages) != 0 {
		t.Fatal("not held")
	}
	app.NewPipeline([]config.ProcessingStep{{Filter: filters.FilterStep{LLM: f}}}, s).Process(testutil.Soon(t, q.Messages, "the held block"))
	if len(server.All()) != 1 {
		t.Errorf("%d requests", len(server.All()))
	}
}
