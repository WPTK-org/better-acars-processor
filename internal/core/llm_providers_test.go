package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	log "github.com/sirupsen/logrus"
	logtest "github.com/sirupsen/logrus/hooks/test"
)

// verdictReply is a verdict in the shape of the API asked.
func verdictReply(path string) string {
	if strings.HasSuffix(path, "/messages") {
		return messagesReply(testutil.Yes, "end_turn")
	}
	return testutil.ChatReply(testutil.Yes, "stop", 100)
}

// sentBody asks the fake server as provider and returns what it was sent.
func sentBody(t *testing.T, change func(f *filters.LLMFilter)) (testutil.FakeRequest, map[string]any) {
	t.Helper()
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, verdictReply(r.URL.Path)) }
	f := testutil.LLMFilter(server.URL)
	f.APIKey = "made-up-key"
	change(&f)
	if _, _, err := f.Filter(s, testutil.ReceivedMessage()); err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(server.All()[0].Body), &body); err != nil {
		t.Fatal(err)
	}
	return server.All()[0], body
}

func TestLLMProviderRequests(t *testing.T) {
	// The keys of the body that a provider's own handling changes.
	keys := []string{"reasoning_effort", "temperature", "max_tokens", "max_completion_tokens", "provider"}
	const usual = "reasoning_effort temperature max_completion_tokens"
	for provider, want := range map[string]struct{ header, value, keys string }{
		"":           {"Authorization", "Bearer made-up-key", usual},
		"openai":     {"Authorization", "Bearer made-up-key", usual},
		"azure":      {"Api-Key", "made-up-key", usual},
		"vertex":     {"Authorization", "Bearer made-up-key", usual},
		"gemini":     {"Authorization", "Bearer made-up-key", usual},
		"bedrock":    {"Authorization", "Bearer made-up-key", usual},
		"anthropic":  {"X-Api-Key", "made-up-key", "max_tokens"},
		"openrouter": {"Authorization", "Bearer made-up-key", usual + " provider"},
		"xai":        {"Authorization", "Bearer made-up-key", "temperature max_completion_tokens"},
		"meta":       {"Authorization", "Bearer made-up-key", "temperature max_completion_tokens"},
		"deepseek":   {"Authorization", "Bearer made-up-key", "reasoning_effort temperature max_tokens"},
		"openclaw":   {"Authorization", "Bearer made-up-key", "temperature max_completion_tokens"},
	} {
		t.Run(provider, func(t *testing.T) {
			got, body := sentBody(t, func(f *filters.LLMFilter) {
				f.Provider = provider
				// The kind of model Bedrock serves through chat completions.
				if provider == "bedrock" {
					f.Model = "openai.gpt-oss-20b-1:0"
				}
			})
			path := "/v1/chat/completions"
			if provider == "anthropic" {
				path = "/v1/messages"
			}
			if got.Path != path || got.Header.Get(want.header) != want.value {
				t.Errorf("path %s, headers %v", got.Path, got.Header)
			}
			if want.header != "Authorization" && got.Header.Get("Authorization") != "" {
				t.Error("the key was sent twice")
			}
			var sent []string
			for _, key := range keys {
				if _, ok := body[key]; ok {
					sent = append(sent, key)
				}
			}
			for _, key := range keys {
				if strings.Contains(" "+want.keys+" ", " "+key+" ") != strings.Contains(" "+strings.Join(sent, " ")+" ", " "+key+" ") {
					t.Errorf("sent %v, want %s", sent, want.keys)
					break
				}
			}
			if provider == "anthropic" {
				return // TestMessagesRequest checks its body.
			}
			format, _ := body["response_format"].(map[string]any)
			system := body["messages"].([]any)[0].(map[string]any)["content"].(string)
			switch provider {
			case "deepseek":
				if format["type"] != "json_object" || !strings.Contains(system, `"additionalProperties":false`) {
					t.Errorf("format %v, system %s", format, system)
				}
			case "openclaw":
				if format["type"] != "json_schema" || !strings.Contains(system, `"additionalProperties":false`) {
					t.Errorf("format %v, system %s", format, system)
				}
			case "openrouter":
				require, _ := body["provider"].(map[string]any)
				if require["require_parameters"] != true || got.Header.Get("X-OpenRouter-Title") == "" {
					t.Errorf("provider %v, headers %v", require, got.Header)
				}
				fallthrough
			default:
				if format["type"] != "json_schema" || strings.Contains(system, "additionalProperties") {
					t.Errorf("format %v", format)
				}
			}
		})
	}
}

// What the user sets is sent, where the service takes it.
func TestLLMExplicitSettingsWin(t *testing.T) {
	for _, tc := range []struct {
		provider, effort string
		sent             any
	}{
		{"xai", "none", "none"}, {"meta", "low", "low"},
		// Meta has no none.
		{"meta", "none", nil},
	} {
		_, body := sentBody(t, func(f *filters.LLMFilter) {
			f.Provider, f.ReasoningEffort, f.Temperature = tc.provider, tc.effort, new(0.5)
		})
		if body["reasoning_effort"] != tc.sent || body["temperature"] != 0.5 {
			t.Errorf("%s %s: effort %v, temperature %v", tc.provider, tc.effort, body["reasoning_effort"], body["temperature"])
		}
	}
}

func TestLLMProviderWithoutURL(t *testing.T) {
	for provider, host := range map[string]string{
		"openai": "api.openai.com", "openrouter": "openrouter.ai", "xai": "api.grok.com", "meta": "api.meta.ai",
		"deepseek": "api.deepseek.com", "anthropic": "api.anthropic.com", "gemini": "generativelanguage.googleapis.com",
	} {
		e := core.LLMEndpoint{Provider: provider, Model: "m", UserPrompt: "x"}
		info := e.EndpointInfo("LLM")
		// Set, known to be elsewhere, and URL is not asked for.
		if !e.Set() || len(info.Problems) != 1 || strings.Join(info.Required, " ") != "Model UserPrompt" {
			t.Errorf("%s: set %v, %v, required %v", provider, e.Set(), info.Problems, info.Required)
		}
		// Without the setting nothing is connected to, whatever the model. The host is
		// looked up first, which no test can do (testutil.Main), so the error names it.
		s := testutil.LLMEnv(t, core.LLMSettings{})
		_, _, err := filters.LLMFilter{LLMEndpoint: e}.Filter(s, testutil.ReceivedMessage())
		if dns := (*net.DNSError)(nil); !errors.As(err, &dns) || dns.Name != host {
			t.Errorf("%s: %v, want a lookup of %s", provider, err, host)
		}
	}
	for name, e := range map[string]core.LLMEndpoint{
		"nothing":             {Model: "m", UserPrompt: "x"},
		"azure":               {Provider: "azure", Model: "m", UserPrompt: "x"},
		"only a provider":     {Provider: "openai"},
		"an unknown provider": {Provider: "nobody", Model: "m", UserPrompt: "x"},
	} {
		if e.Set() {
			t.Errorf("%s is set", name)
		}
	}
}

func TestLLMAuthProblems(t *testing.T) {
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"unknown provider":   {core.LLMEndpoint{Provider: "nobody"}, "Provider"},
		"unknown auth":       {core.LLMEndpoint{Auth: "magic"}, "Auth"},
		"apikey with none":   {core.LLMEndpoint{Auth: "apikey"}, "APIKey"},
		"tokenfile no file":  {core.LLMEndpoint{Auth: "tokenfile"}, "APIKeyFile"},
		"two keys":           {core.LLMEndpoint{APIKey: "CANARY", APIKeyFile: "k"}, "not both"},
		"tokenfile and key":  {core.LLMEndpoint{Auth: "tokenfile", APIKey: "CANARY", APIKeyFile: "k"}, "not both"},
		"apikey from a file": {core.LLMEndpoint{Auth: "apikey", APIKeyFile: "k"}, ""},
		"none":               {core.LLMEndpoint{Auth: "none", APIKey: "k"}, ""},
	} {
		tc.e.URL, tc.e.Model, tc.e.UserPrompt = "http://127.0.0.1:1/v1", "m", "x"
		problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...)
		switch {
		case tc.want == "" && problems != nil:
			t.Errorf("%s: %v", name, problems)
		case tc.want != "" && (problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY")):
			t.Errorf("%s: %v", name, problems)
		}
	}
}

func TestLLMTokenFileAndNone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("from-a-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ provider, auth, header, value string }{
		{"", "", "Authorization", "Bearer from-a-file"},
		{"azure", "", "Api-Key", "from-a-file"},
		{"azure", "tokenfile", "Authorization", "Bearer from-a-file"},
		{"", "none", "Authorization", ""},
	} {
		got, _ := sentBody(t, func(f *filters.LLMFilter) {
			f.Provider, f.Auth, f.APIKey, f.APIKeyFile = tc.provider, tc.auth, "", path
		})
		if got.Header.Get(tc.header) != tc.value {
			t.Errorf("%+v: headers %v", tc, got.Header)
		}
	}
}

// fakeAnswers answers with each status in turn, then with a verdict.
func fakeAnswers(t *testing.T, header http.Header, statuses ...int) *testutil.FakeServer {
	t.Helper()
	server := testutil.NewFakeServer(t)
	answerFirst(server, header, statuses...)
	return server
}

// answerFirst makes server refuse its first calls with statuses, and answer the others.
func answerFirst(server *testutil.FakeServer, header http.Header, statuses ...int) {
	var calls atomic.Int32
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		if n := int(calls.Add(1)); n <= len(statuses) {
			for key, values := range header {
				w.Header()[key] = values
			}
			w.WriteHeader(statuses[n-1])
			_, _ = io.WriteString(w, `[{"error":{"message":"CANARY-BODY"}}]`)
			return
		}
		_, _ = io.WriteString(w, verdictReply(r.URL.Path))
	}
}

func fastRetries(t *testing.T) {
	t.Helper()
	old := core.LLMRetryDelay
	core.LLMRetryDelay = time.Millisecond
	t.Cleanup(func() { core.LLMRetryDelay = old })
}

func usage(t *testing.T) core.LLMUsage {
	t.Helper()
	var u core.LLMUsage
	if err := core.DB.First(&u).Error; err != nil {
		t.Fatal(err)
	}
	return u
}

// Each request sent is counted against the day, a refused one with no tokens,
// and a call that gets through in the end is no failure.
func TestLLMRetries(t *testing.T) {
	fastRetries(t)
	for name, tc := range map[string]struct {
		statuses []int
		requests int
		ok       bool
	}{
		"429":              {[]int{429}, 2, true},
		"502 then 503":     {[]int{502, 503}, 3, true},
		"529":              {[]int{529}, 2, true},
		"gives up":         {[]int{503, 503, 503, 503}, 3, false},
		"500 is not":       {[]int{500}, 1, false},
		"504 is not":       {[]int{504}, 1, false},
		"400 is not":       {[]int{400}, 1, false},
		"401 same key":     {[]int{401}, 1, false},
		"403 same key":     {[]int{403}, 1, false},
		"429 then refused": {[]int{429, 401}, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := testutil.LLMEnv(t, core.LLMSettings{})
			server := fakeAnswers(t, nil, tc.statuses...)
			f := testutil.LLMFilter(server.URL)
			f.APIKey = "made-up"
			_, _, err := f.Filter(s, testutil.ReceivedMessage())
			if (err == nil) != tc.ok || len(server.All()) != tc.requests {
				t.Errorf("%d requests, %v", len(server.All()), err)
			}
			tokens := int64(0)
			if tc.ok {
				tokens = 100
			}
			if u := usage(t); u.Requests != int64(tc.requests) || u.Tokens != tokens {
				t.Errorf("usage %+v", u)
			}
		})
	}
}

// Retries end at the daily limit, with the service's own error.
func TestLLMRetriesStopAtTheDailyLimit(t *testing.T) {
	fastRetries(t)
	s := testutil.LLMEnv(t, core.LLMSettings{DailyRequestLimit: new(1)})
	server := fakeAnswers(t, nil, 503)
	_, _, err := testutil.LLMFilter(server.URL).Filter(s, testutil.ReceivedMessage())
	var status *core.StatusError
	if !errors.As(err, &status) || len(server.All()) != 1 {
		t.Errorf("%d requests, %v", len(server.All()), err)
	}
}

// A call is one failure to the breaker, however often it was tried.
func TestLLMRetriesCountOnceForTheBreaker(t *testing.T) {
	fastRetries(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
	f := testutil.LLMFilter(server.URL)
	for i := range core.BreakerFailures + 2 {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = strings.Repeat("r", i+1)
		_, _, _ = f.Filter(s, m)
	}
	if n := len(server.All()); n != 3*core.BreakerFailures {
		t.Errorf("%d requests", n)
	}
}

// The one call a minute to a service that keeps failing is one request.
func TestLLMTrialCallIsNotRetried(t *testing.T) {
	fastRetries(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	server.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(503) }
	f := testutil.LLMFilter(server.URL)
	ask := func(i int) {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = strings.Repeat("t", i+1)
		_, _, _ = f.Filter(s, m)
	}
	for i := range core.BreakerFailures {
		ask(i)
	}
	before := len(server.All())
	b := core.LLMStateOf(s).Breaker(f.URL + "\n" + f.Model)
	b.Now = func() time.Time { return time.Now().Add(core.BreakerPause) }
	ask(core.BreakerFailures)
	if n := len(server.All()) - before; n != 1 {
		t.Errorf("%d requests", n)
	}
}

func TestLLMRetryAfter(t *testing.T) {
	for name, tc := range map[string]struct {
		header   http.Header
		requests int
	}{
		"milliseconds":          {http.Header{"Retry-After-Ms": {"20"}, "Retry-After": {"600"}}, 2},
		"seconds":               {http.Header{"Retry-After": {"0.02"}}, 2},
		"longer than Timeout":   {http.Header{"Retry-After": {"600"}}, 1},
		"long, in milliseconds": {http.Header{"Retry-After-Ms": {"600000"}}, 1},
		"a date past Timeout":   {http.Header{"Retry-After": {time.Now().Add(time.Hour).UTC().Format(http.TimeFormat)}}, 1},
		"not a number, a delay": {http.Header{"Retry-After-Ms": {"soon"}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.Bubble(t, func(t *testing.T) {
				fastRetries(t)
				s := testutil.LLMEnv(t, core.LLMSettings{})
				server := testutil.NewBubbleServer(t)
				answerFirst(server, tc.header, http.StatusTooManyRequests)
				core.LLMStateOf(s).UseClient(server.Client())
				f := testutil.LLMFilter(server.URL)
				f.Timeout = 2
				start := time.Now()
				_, _, _ = f.Filter(s, testutil.ReceivedMessage())
				if len(server.All()) != tc.requests {
					t.Errorf("%d requests", len(server.All()))
				}
				if tc.requests > 1 {
					return
				}
				// The message is not held for a wait that is longer than the call may take.
				if held := time.Since(start); held != 0 {
					t.Errorf("held for %s", held)
				}
				// What was asked for holds for the calls that follow.
				if !core.LLMStateOf(s).Breaker(f.URL + "\n" + f.Model).Open() {
					t.Error("the breaker is closed")
				}
			})
		})
	}
}

func TestLLMRetriesADroppedConnection(t *testing.T) {
	fastRetries(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	server := testutil.NewFakeServer(t)
	var calls atomic.Int32
	server.Respond = func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			panic(http.ErrAbortHandler)
		}
		_, _ = io.WriteString(w, testutil.ChatReply(testutil.Yes, "stop", 100))
	}
	if _, _, err := testutil.LLMFilter(server.URL).Filter(s, testutil.ReceivedMessage()); err != nil || calls.Load() != 2 {
		t.Errorf("%d requests, %v", calls.Load(), err)
	}
	// The first may have been used, so its reservation stands.
	if u := usage(t); u.Requests != 2 || u.Tokens <= 100 {
		t.Errorf("usage %+v", u)
	}
}

// timesOut is a service whose connection times out long before the call's own time is
// up, so that there would be time to send again.
type timesOut struct{ tries atomic.Int32 }

func (s *timesOut) RoundTrip(*http.Request) (*http.Response, error) {
	s.tries.Add(1)
	return nil, &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
}

// The service may still be at work on a request that timed out: it is not sent again.
func TestLLMTimeoutIsNotRetried(t *testing.T) {
	fastRetries(t)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	service := &timesOut{}
	core.LLMStateOf(s).UseClient(&http.Client{Transport: service})
	_, _, err := testutil.LLMFilter("http://127.0.0.1:9").Filter(s, testutil.ReceivedMessage())
	if tries := service.tries.Load(); !errors.Is(err, os.ErrDeadlineExceeded) || tries != 1 {
		t.Errorf("%d tries, %v", tries, err)
	}
}

// A token that was replaced after the service refused the old one is tried at
// once, and only once.
func TestLLMNewTokenIsTriedOnce(t *testing.T) {
	for _, status := range []int{401, 403} {
		s := testutil.LLMEnv(t, core.LLMSettings{})
		path := filepath.Join(t.TempDir(), "token")
		write := func(token string) {
			if err := os.WriteFile(path, []byte(token), 0o600); err != nil {
				t.Error(err)
			}
		}
		write("old")
		var changes atomic.Int32
		server := testutil.NewFakeServer(t)
		server.Respond = func(w http.ResponseWriter, _ *http.Request) {
			write("new" + strings.Repeat("!", int(changes.Add(1))))
			w.WriteHeader(status)
		}
		f := testutil.LLMFilter(server.URL)
		f.APIKeyFile = path
		_, _, err := f.Filter(s, testutil.ReceivedMessage())
		all := server.All()
		if err == nil || len(all) != 2 || all[1].Header.Get("Authorization") != "Bearer new!" {
			t.Errorf("%d: %d requests, %v", status, len(all), err)
		}
	}
}

func TestLLMErrorHints(t *testing.T) {
	for _, tc := range []struct {
		provider string
		status   int
		want     string
	}{
		{"", 400, "ReasoningEffort"},
		{"openai", 400, "Temperature: -1"},
		{"azure", 400, "Temperature: -1"},
		{"azure", 404, "deployment"},
		{"anthropic", 400, "ReasoningEffort"},
		{"openrouter", 404, "ReasoningEffort: omit"},
		{"openrouter", 402, "credit"},
		{"openclaw", 400, "openclaw/"},
		{"openclaw", 401, "token"},
		{"openclaw", 404, "chatCompletions.enabled"},
		{"openclaw", 500, "OpenClaw's log"},
		{"", 401, "APIKey"},
		{"", 403, "APIKey"},
		{"", 404, "URL"},
		{"", 429, "limit"},
		{"", 503, "trouble"},
		{"", 418, ""},
	} {
		fastRetries(t)
		s := testutil.LLMEnv(t, core.LLMSettings{})
		server := fakeAnswers(t, nil, tc.status, tc.status, tc.status)
		f := testutil.LLMFilter(server.URL)
		f.Provider = tc.provider
		_, _, err := f.Filter(s, testutil.ReceivedMessage())
		var status *core.StatusError
		if !errors.As(err, &status) || status.Code != tc.status || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s %d: %v", tc.provider, tc.status, err)
		}
	}
}

func TestLLMRefusals(t *testing.T) {
	for name, reply := range map[string]string{
		// A verdict that is whole is not used either, when the filter stopped it.
		"content filter": testutil.ChatReply(testutil.Yes, "content_filter", 7),
		"refusal":        `{"choices":[{"finish_reason":"stop","message":{"content":null,"refusal":"CANARY"}}],"usage":{"total_tokens":7}}`,
	} {
		s := testutil.LLMEnv(t, core.LLMSettings{})
		server := testutil.NewFakeServer(t)
		server.Respond = func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, reply) }
		f := testutil.LLMFilter(server.URL)
		for i := range core.BreakerFailures + 2 {
			m := testutil.ReceivedMessage()
			m[core.ACARSProcessorPrefix+"MessageText"] = strings.Repeat("c", i+1)
			_, _, err := f.Filter(s, m)
			if err == nil || !strings.Contains(err.Error(), "refused to answer") || strings.Contains(err.Error(), "CANARY") {
				t.Errorf("%s: %v", name, err)
			}
		}
		// A message can bring it on, so the others are still asked.
		if n := len(server.All()); n != core.BreakerFailures+2 {
			t.Errorf("%s: %d requests", name, n)
		}
		if u := usage(t); u.Tokens != 7*(core.BreakerFailures+2) {
			t.Errorf("%s: usage %+v", name, u)
		}
	}
}

// Keys stay out of errors and logs, prompts logged or not.
func TestLLMKeysAreNeverShown(t *testing.T) {
	fastRetries(t)
	hook := logtest.NewGlobal()
	level := log.GetLevel()
	log.SetLevel(log.TraceLevel)
	t.Cleanup(func() { log.SetLevel(level); log.StandardLogger().ReplaceHooks(log.LevelHooks{}) })
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("CANARY-FILE"), 0o600); err != nil {
		t.Fatal(err)
	}
	var errs []error
	for _, status := range []int{401, 429, 500, 400} {
		s := testutil.LLMEnv(t, core.LLMSettings{LogPrompts: true})
		server := fakeAnswers(t, nil, status, status, status)
		key, file := testutil.LLMFilter(server.URL), testutil.LLMFilter(server.URL)
		key.APIKey, file.APIKeyFile = "CANARY-KEY", path
		for _, f := range []filters.LLMFilter{key, file} {
			_, _, err := f.Filter(s, testutil.ReceivedMessage())
			errs = append(errs, err, core.TestLLMEndpoint(context.Background(), f.LLMEndpoint))
		}
	}
	bad := testutil.LLMFilter("http://127.0.0.1:1")
	bad.APIKey = "CANARY\nKEY"
	errs = append(errs, core.TestLLMEndpoint(context.Background(), bad.LLMEndpoint))
	for _, err := range errs {
		if err != nil && strings.Contains(err.Error(), "CANARY") {
			t.Errorf("error %v", err)
		}
	}
	for _, entry := range hook.AllEntries() {
		if line, _ := entry.String(); strings.Contains(line, "CANARY") {
			t.Errorf("logged %s", line)
		}
	}
}

func TestTestLLMEndpoint(t *testing.T) {
	testutil.LLMEnv(t, core.LLMSettings{})
	ctx := context.Background()
	server := testutil.FakeModel(t, `{"ok": true}`)
	e := core.LLMEndpoint{URL: server.URL + "/v1", Model: "made-up", APIKey: "made-up-key"}
	if err := core.TestLLMEndpoint(ctx, e); err != nil {
		t.Fatal(err)
	}
	if got := server.All()[0]; got.Header.Get("Authorization") != "Bearer made-up-key" || !strings.Contains(got.Body, "CONNECTION TEST") {
		t.Errorf("sent %+v", got)
	}

	// It neither counts against the day nor against the service.
	broken := testutil.NewFakeServer(t)
	broken.Respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }
	e.URL = broken.URL
	for range core.BreakerFailures + 1 {
		if err := core.TestLLMEndpoint(ctx, e); err == nil {
			t.Fatal("no error")
		}
	}
	if len(broken.All()) != core.BreakerFailures+1 {
		t.Errorf("%d requests", len(broken.All()))
	}
	var count int64
	if err := core.DB.Model(&core.LLMUsage{}).Count(&count).Error; err != nil || count != 0 {
		t.Errorf("%d days counted, %v", count, err)
	}

	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"stays on this machine": {core.LLMEndpoint{URL: "http://192.0.2.1/v1", Model: "m"}, "MessageTextLeavesThisMachine"},
		"a cloud service":       {core.LLMEndpoint{Provider: "openai", Model: "m"}, "MessageTextLeavesThisMachine"},
		"no URL":                {core.LLMEndpoint{Provider: "azure", Model: "m"}, "URL"},
		"no model":              {core.LLMEndpoint{URL: server.URL}, "Model"},
		"not an address":        {core.LLMEndpoint{URL: "ftp://CANARY", Model: "m"}, "http"},
		"a bad reply":           {core.LLMEndpoint{URL: testutil.FakeModel(t, "CANARY says yes").URL, Model: "m"}, "refused"},
		"a missing key file":    {core.LLMEndpoint{URL: server.URL, Model: "m", APIKeyFile: "CANARY"}, "key file"},
	} {
		if err := core.TestLLMEndpoint(ctx, tc.e); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenClawDefaultURL(t *testing.T) {
	e := core.LLMEndpoint{Provider: "openclaw", Model: "openclaw/acars", UserPrompt: "x"}
	info := e.EndpointInfo("LLM")
	// On this machine unless URL says otherwise, so nothing is to be accepted.
	if !e.Set() || len(info.Problems) != 0 || strings.Join(info.Required, " ") != "Model UserPrompt" {
		t.Errorf("set %v, %v, required %v", e.Set(), info.Problems, info.Required)
	}
}

func TestOpenClawWarningIsInTheSchema(t *testing.T) {
	raw, err := os.ReadFile("../../schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	found := 0
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case map[string]any:
			if p, ok := v["Provider"].(map[string]any); ok {
				d, _ := p["description"].(string)
				if !strings.Contains(d, core.OpenClawWarning) {
					t.Errorf("Provider's description lacks core.OpenClawWarning: %q", d)
				}
				found++
			}
			for _, c := range v {
				walk(c)
			}
		case []any:
			for _, c := range v {
				walk(c)
			}
		}
	}
	walk(schema)
	if found == 0 {
		t.Error("no Provider field in the schema")
	}
}
