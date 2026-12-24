package core_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
)

const (
	fakeKeyID  = "AKIDEXAMPLE"
	fakeSecret = "CANARY-SECRET-KEY"
	haiku      = "us.anthropic.claude-haiku-4-5-20251001-v1:0"
)

// fakeAWS hides this machine's AWS settings and writes config, the contents of
// a config file, in their place.
func fakeAWS(t *testing.T, config string) {
	t.Helper()
	for _, entry := range os.Environ() {
		if name, _, _ := strings.Cut(entry, "="); strings.HasPrefix(name, "AWS_") {
			t.Setenv(name, "")
			_ = os.Unsetenv(name)
		}
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", path)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "none"))
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	core.TrustAWSLoopback(t)
}

const converseYes = `{"output":{"message":{"role":"assistant","content":[` +
	`{"reasoningContent":{"reasoningText":{"text":"{\"interesting\": false}"}}},` +
	`{"text":"{\"interesting\": true, \"score\": 80, \"category\": \"crew\", \"reason\": \"a person wrote it\"}"}]}},` +
	`"stopReason":"end_turn","usage":{"inputTokens":40,"outputTokens":60,"totalTokens":100}}`

// signedCorrectly signs what the server got once more, as AWS would, and
// compares.
func signedCorrectly(t *testing.T, r *http.Request, body []byte, creds aws.Credentials) {
	t.Helper()
	got := r.Header.Get("Authorization")
	at, err := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
	if err != nil {
		t.Errorf("X-Amz-Date: %v", err)
		return
	}
	again, err := http.NewRequest(r.Method, "http://"+r.Host+r.RequestURI, strings.NewReader(string(body)))
	if err != nil {
		t.Error(err)
		return
	}
	_, signed, _ := strings.Cut(got, "SignedHeaders=")
	signed, _, _ = strings.Cut(signed, ",")
	for _, name := range strings.Split(signed, ";") {
		if name != "host" && name != "content-length" {
			again.Header.Set(name, r.Header.Get(name))
		}
	}
	sum := sha256.Sum256(body)
	if err := v4.NewSigner().SignHTTP(context.Background(), creds, again, hex.EncodeToString(sum[:]), "bedrock", "eu-west-1", at); err != nil {
		t.Error(err)
		return
	}
	if want := again.Header.Get("Authorization"); got != want || !strings.Contains(got, "/eu-west-1/bedrock/aws4_request") {
		t.Errorf("Authorization %q, want %q", got, want)
	}
}

type seen struct {
	lock     sync.Mutex
	paths    []string
	headers  []http.Header
	bodies   []string
	requests int
}

// bedrockServer records what it gets and answers Converse with reply.
func bedrockServer(t *testing.T, reply string, check func(r *http.Request, body []byte)) (*testutil.FakeServer, *seen) {
	t.Helper()
	server, s := testutil.NewFakeServer(t), &seen{}
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		all := server.All()
		body := []byte(all[len(all)-1].Body)
		s.lock.Lock()
		defer s.lock.Unlock()
		s.paths = append(s.paths, r.URL.EscapedPath())
		s.headers = append(s.headers, r.Header.Clone())
		s.bodies = append(s.bodies, string(body))
		if check != nil {
			check(r, body)
		}
		_, _ = io.WriteString(w, reply)
	}
	return server, s
}

func bedrockFilter(url, model string) filters.LLMFilter {
	f := testutil.LLMFilter(url)
	f.Provider, f.URL, f.Model = "bedrock", url, model
	f.AWS.Region = "eu-west-1"
	return f
}

func ask(t *testing.T, f filters.LLMFilter) error {
	t.Helper()
	s := testutil.LLMEnv(t, core.LLMSettings{})
	_, _, err := f.Filter(s, testutil.ReceivedMessage())
	return err
}

func TestBedrockSigV4(t *testing.T) {
	fakeAWS(t, "")
	for name, tc := range map[string]struct{ model, path, token string }{
		"a model":   {haiku, "/model/us.anthropic.claude-haiku-4-5-20251001-v1%3A0/converse", ""},
		"an ARN":    {"arn:aws:bedrock:eu-west-1:111122223333:application-inference-profile/abc", "/model/arn%3Aaws%3Abedrock%3Aeu-west-1%3A111122223333%3Aapplication-inference-profile%2Fabc/converse", ""},
		"temporary": {haiku, "/model/us.anthropic.claude-haiku-4-5-20251001-v1%3A0/converse", "made-up-session"},
	} {
		t.Run(name, func(t *testing.T) {
			creds := aws.Credentials{AccessKeyID: fakeKeyID, SecretAccessKey: fakeSecret, SessionToken: tc.token}
			server, got := bedrockServer(t, converseYes, func(r *http.Request, body []byte) { signedCorrectly(t, r, body, creds) })
			f := bedrockFilter(server.URL, tc.model)
			f.AWS.AccessKeyID, f.AWS.SecretAccessKey, f.AWS.SessionToken = fakeKeyID, fakeSecret, tc.token
			if err := ask(t, f); err != nil {
				t.Fatal(err)
			}
			if len(got.paths) != 1 || got.paths[0] != tc.path || got.headers[0].Get("X-Amz-Security-Token") != tc.token {
				t.Errorf("paths %v, headers %v", got.paths, got.headers)
			}
		})
	}
}

// The chat completions API is signed the same way.
func TestBedrockSigV4ChatFromProfile(t *testing.T) {
	fakeAWS(t, "[profile made-up]\nregion = eu-west-1\naws_access_key_id = "+fakeKeyID+"\naws_secret_access_key = "+fakeSecret+"\n")
	creds := aws.Credentials{AccessKeyID: fakeKeyID, SecretAccessKey: fakeSecret}
	server, got := bedrockServer(t, testutil.ChatReply("<reasoning>{no}</reasoning>"+testutil.Yes, "stop", 100),
		func(r *http.Request, body []byte) { signedCorrectly(t, r, body, creds) })
	f := bedrockFilter(server.URL+"/openai/v1", "openai.gpt-oss-20b-1:0")
	f.AWS.Region, f.AWS.Profile = "", "made-up"
	// The profile wins over a key in the environment.
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "made-up-env-key")
	if err := ask(t, f); err != nil {
		t.Fatal(err)
	}
	if got.paths[0] != "/openai/v1/chat/completions" {
		t.Errorf("paths %v", got.paths)
	}
}

func TestBedrockAPIKey(t *testing.T) {
	fakeAWS(t, "")
	for name, tc := range map[string]struct{ setting, env, auth, want string }{
		"setting":            {"made-up-key", "made-up-env", "", "Bearer made-up-key"},
		"environment":        {"", "made-up-env", "", "Bearer made-up-env"},
		"apikey environment": {"", "made-up-env", "apikey", "Bearer made-up-env"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("AWS_BEARER_TOKEN_BEDROCK", tc.env)
			server, got := bedrockServer(t, converseYes, nil)
			f := bedrockFilter(server.URL, haiku)
			f.APIKey, f.Auth = tc.setting, tc.auth
			if err := ask(t, f); err != nil {
				t.Fatal(err)
			}
			if got.headers[0].Get("Authorization") != tc.want || got.headers[0].Get("X-Amz-Date") != "" {
				t.Errorf("headers %v", got.headers[0])
			}
		})
	}
	// apikey takes the key in the environment, whatever AWS settings there are.
	server, got := bedrockServer(t, converseYes, nil)
	f := bedrockFilter(server.URL, haiku)
	f.Auth, f.AWS.Profile = "apikey", "made-up"
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "made-up-env")
	if err := ask(t, f); err != nil || got.headers[0].Get("Authorization") != "Bearer made-up-env" {
		t.Errorf("%v, headers %v", err, got.headers)
	}
	err := core.TestLLMEndpoint(context.Background(), core.LLMEndpoint{Provider: "bedrock", Model: "made-up"})
	if err == nil || !strings.Contains(err.Error(), "AWS.Region") {
		t.Error(err)
	}
	// sigv4 signs, whatever the environment holds.
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "made-up-env")
	t.Setenv("AWS_ACCESS_KEY_ID", fakeKeyID)
	t.Setenv("AWS_SECRET_ACCESS_KEY", fakeSecret)
	server, got = bedrockServer(t, converseYes, nil)
	f = bedrockFilter(server.URL, haiku)
	f.Auth = "sigv4"
	if err := ask(t, f); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.headers[0].Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		t.Errorf("headers %v", got.headers[0])
	}
}

// Credentials of a container come over HTTP, with the guarded client.
func TestBedrockContainerCredentials(t *testing.T) {
	fakeAWS(t, "")
	metadata := testutil.NewFakeServer(t)
	metadata.Respond = func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{
			"AccessKeyId": fakeKeyID, "SecretAccessKey": fakeSecret, "Token": "made-up-container",
			"Expiration": time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		})
	}
	t.Setenv("AWS_CONTAINER_CREDENTIALS_FULL_URI", metadata.URL+"/credentials")
	server, got := bedrockServer(t, converseYes, nil)
	s := testutil.LLMEnv(t, core.LLMSettings{})
	f := bedrockFilter(server.URL, haiku)
	for _, text := range []string{"one", "two"} {
		m := testutil.ReceivedMessage()
		m[core.ACARSProcessorPrefix+"MessageText"] = text
		if _, _, err := f.Filter(s, m); err != nil {
			t.Fatal(err)
		}
	}
	// Fetched once and kept.
	if len(metadata.All()) != 1 || got.headers[1].Get("X-Amz-Security-Token") != "made-up-container" {
		t.Errorf("%d fetches, headers %v", len(metadata.All()), got.headers)
	}
}

func TestBedrockAssumeRole(t *testing.T) {
	fakeAWS(t, "")
	sts := testutil.NewFakeServer(t)
	sts.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials>`+
			`<AccessKeyId>ASIAROLE</AccessKeyId><SecretAccessKey>made-up-role-secret</SecretAccessKey><SessionToken>made-up-role-session</SessionToken>`+
			`<Expiration>`+time.Now().Add(time.Hour).UTC().Format(time.RFC3339)+`</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`)
	}
	t.Setenv("AWS_ENDPOINT_URL_STS", sts.URL)
	server, got := bedrockServer(t, converseYes, func(r *http.Request, body []byte) {
		signedCorrectly(t, r, body, aws.Credentials{AccessKeyID: "ASIAROLE", SecretAccessKey: "made-up-role-secret", SessionToken: "made-up-role-session"})
	})
	f := bedrockFilter(server.URL, haiku)
	f.AWS.AccessKeyID, f.AWS.SecretAccessKey = fakeKeyID, fakeSecret
	f.AWS.RoleARN, f.AWS.ExternalID = "arn:aws:iam::111122223333:role/made-up", "made-up-external"
	if err := ask(t, f); err != nil {
		t.Fatal(err)
	}
	if len(got.paths) != 1 || len(sts.All()) != 1 {
		t.Fatalf("%d and %d requests", len(got.paths), len(sts.All()))
	}
	asked := sts.All()[0]
	for _, want := range []string{"Action=AssumeRole", "ExternalId=made-up-external", "RoleSessionName=better-acars-processor", "role%2Fmade-up"} {
		if !strings.Contains(asked.Body, want) {
			t.Errorf("STS was not sent %s: %s", want, asked.Body)
		}
	}
	if !strings.Contains(asked.Header.Get("Authorization"), "Credential="+fakeKeyID+"/") {
		t.Errorf("STS was asked as %s", asked.Header.Get("Authorization"))
	}
}

// A clock that is off is corrected from the reply, and the request signed once
// more.
func TestBedrockClockSkew(t *testing.T) {
	fakeAWS(t, "")
	server := testutil.NewFakeServer(t)
	var dates []time.Time
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		at, _ := time.Parse("20060102T150405Z", r.Header.Get("X-Amz-Date"))
		dates = append(dates, at)
		later := time.Now().Add(20 * time.Minute)
		w.Header().Set("Date", later.UTC().Format(http.TimeFormat))
		if later.Sub(at) > 5*time.Minute {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, converseYes)
	}
	f := bedrockFilter(server.URL, haiku)
	f.AWS.AccessKeyID, f.AWS.SecretAccessKey = fakeKeyID, fakeSecret
	if err := ask(t, f); err != nil {
		t.Fatal(err)
	}
	if len(dates) != 2 || dates[1].Sub(dates[0]) < 19*time.Minute {
		t.Errorf("signed at %v", dates)
	}
}

func TestBedrockErrorsKeepSecrets(t *testing.T) {
	fakeAWS(t, "")
	sts := testutil.NewFakeServer(t)
	sts.Respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<ErrorResponse><Error><Code>AccessDenied</Code><Message>CANARY account 111122223333</Message></Error></ErrorResponse>`)
	}
	t.Setenv("AWS_ENDPOINT_URL_STS", sts.URL)
	for name, tc := range map[string]struct {
		change func(f *filters.LLMFilter)
		want   string
	}{
		"a refused role": {func(f *filters.LLMFilter) {
			f.AWS.AccessKeyID, f.AWS.SecretAccessKey, f.AWS.RoleARN = fakeKeyID, fakeSecret, "arn:aws:iam::111122223333:role/CANARY"
		}, "AccessDenied"},
		"a missing profile": {func(f *filters.LLMFilter) { f.AWS.Profile = "CANARY" }, "profile"},
		"no credentials":    {func(*filters.LLMFilter) {}, "no usable AWS credentials"},
	} {
		t.Run(name, func(t *testing.T) {
			server, got := bedrockServer(t, converseYes, nil)
			f := bedrockFilter(server.URL, haiku)
			tc.change(&f)
			err := ask(t, f)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") || len(got.paths) != 0 {
				t.Errorf("%d requests, %v", len(got.paths), err)
			}
		})
	}
}

func TestBedrockAPIChoice(t *testing.T) {
	fakeAWS(t, "")
	const arn = "arn:aws:bedrock:eu-west-1:111122223333:"
	for _, tc := range []struct {
		model, api, want string
	}{
		{"openai.gpt-oss-120b-1:0", "", "chat"},
		{"us.openai.gpt-5.5", "", "chat"},
		{"us-gov.openai.gpt-oss-120b-1:0", "", "chat"},
		{"qwen.qwen3-32b-v1:0", "", "chat"},
		{"deepseek.v3.2", "", "chat"},
		{"us.deepseek.r1-v1:0", "", "converse"},
		{"anthropic.claude-3-haiku-20240307-v1:0", "", "converse"},
		{"global.anthropic.claude-sonnet-4-6", "", "converse"},
		{"eu.amazon.nova-pro-v1:0", "", "converse"},
		{"us.meta.llama3-3-70b-instruct-v1:0", "", "converse"},
		{"mistral.mistral-large-2402-v1:0", "", "converse"},
		{"mistral.mistral-large-3-675b-instruct", "", "chat"},
		{arn + "inference-profile/us.anthropic.claude-sonnet-5", "", "converse"},
		{arn + "inference-profile/us.openai.gpt-5.5", "", "chat"},
		{"arn:aws:bedrock:eu-west-1::foundation-model/openai.gpt-oss-20b-1:0", "", "chat"},
		{arn + "application-inference-profile/openai.abc", "", "converse"},
		{"made.up-model", "", "converse"},
		{"made.up-model", "chat", "chat"},
		{"openai.gpt-oss-20b-1:0", "converse", "converse"},
	} {
		reply := converseYes
		if tc.want == "chat" {
			reply = testutil.ChatReply(testutil.Yes, "stop", 100)
		}
		server, got := bedrockServer(t, reply, nil)
		f := bedrockFilter(server.URL, tc.model)
		f.APIKey, f.API = "made-up", tc.api
		if err := ask(t, f); err != nil {
			t.Errorf("%s: %v", tc.model, err)
			continue
		}
		if chat := strings.HasSuffix(got.paths[0], "/chat/completions"); chat != (tc.want == "chat") {
			t.Errorf("%s %s: %s", tc.model, tc.api, got.paths[0])
		}
	}
}

// sentTo asks and returns the body that was sent, as JSON text.
func sentTo(t *testing.T, model string, change func(f *filters.LLMFilter)) map[string]any {
	t.Helper()
	reply := converseYes
	server, got := bedrockServer(t, "", nil)
	f := bedrockFilter(server.URL, model)
	f.APIKey = "made-up"
	change(&f)
	respond := server.Respond
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		respond(w, r)
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			reply = testutil.ChatReply(testutil.Yes, "stop", 100)
		}
		_, _ = io.WriteString(w, reply)
	}
	if err := ask(t, f); err != nil {
		t.Fatalf("%s: %v", model, err)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(got.bodies[0]), &body); err != nil {
		t.Fatal(err)
	}
	return body
}

func text(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestBedrockConverseBody(t *testing.T) {
	fakeAWS(t, "")
	body := sentTo(t, haiku, func(*filters.LLMFilter) {})
	output, _ := body["outputConfig"].(map[string]any)
	format, _ := output["textFormat"].(map[string]any)
	schema, _ := format["structure"].(map[string]any)["jsonSchema"].(map[string]any)["schema"].(string)
	if format["type"] != "json_schema" || !strings.Contains(schema, `"additionalProperties":false`) || output["effort"] != nil {
		t.Errorf("outputConfig %s", text(t, output))
	}
	if got := text(t, body["inferenceConfig"]); got != `{"maxTokens":512}` {
		t.Errorf("inferenceConfig %s", got)
	}
	if !strings.Contains(text(t, body["messages"]), "message_text") || strings.Contains(text(t, body["system"]), "additionalProperties") {
		t.Errorf("body %s", text(t, body))
	}

	// No structured output: the schema is in the instructions.
	body = sentTo(t, "us.amazon.nova-pro-v1:0", func(*filters.LLMFilter) {})
	if body["outputConfig"] != nil || !strings.Contains(text(t, body["system"]), "additionalProperties") ||
		text(t, body["inferenceConfig"]) != `{"maxTokens":512,"temperature":0}` {
		t.Errorf("nova %s", text(t, body))
	}
}

func TestBedrockModelQuirks(t *testing.T) {
	fakeAWS(t, "")
	for _, tc := range []struct {
		model, effort string
		temperature   *float64
		// What outputConfig.effort and additionalModelRequestFields, or
		// reasoning_effort, are.
		wantEffort, wantExtra string
		wantTemperature       any
	}{
		{model: "anthropic.claude-sonnet-4-6"},
		{model: "us.anthropic.claude-sonnet-5", wantExtra: `{"thinking":{"type":"disabled"}}`},
		{model: "us.anthropic.claude-haiku-5-5", effort: "none", wantExtra: `{"thinking":{"type":"disabled"}}`},
		{model: "us.anthropic.claude-sonnet-5-5", wantExtra: `{"thinking":{"type":"between_tools"}}`},
		{model: "us.anthropic.claude-sonnet-5-6", wantEffort: "low"},
		{model: "us.anthropic.claude-fable-5", wantEffort: "low"},
		{model: "us.anthropic.claude-sonnet-5-6", effort: "omit"},
		{model: "us.anthropic.claude-sonnet-5-6", effort: "high", wantEffort: "high"},
		{model: "us.anthropic.claude-sonnet-4-6", temperature: new(0.5), wantTemperature: 0.5},
		{model: "us.amazon.nova-2-lite-v1:0", effort: "low", wantTemperature: 0.0, wantExtra: `{"reasoningConfig":{"maxReasoningEffort":"low","type":"enabled"}}`},
		{model: "us.amazon.nova-2-lite-v1:0", temperature: new(float64(-1))},
		{model: "openai.gpt-oss-20b-1:0", wantEffort: "low", wantTemperature: 0.0},
		{model: "openai.gpt-oss-20b-1:0", effort: "none", wantTemperature: 0.0},
		{model: "us.openai.gpt-5.5", wantEffort: "none"},
		{model: "us.openai.gpt-5.5", effort: "high", wantEffort: "high"},
		{model: "xai.grok-4.7"},
		{model: "qwen.qwen3-32b-v1:0", wantTemperature: 0.0},
	} {
		body := sentTo(t, tc.model, func(f *filters.LLMFilter) { f.ReasoningEffort, f.Temperature = tc.effort, tc.temperature })
		effort, extra, temperature := "", "", body["temperature"]
		if inference, ok := body["inferenceConfig"].(map[string]any); ok {
			temperature = inference["temperature"]
			if output, ok := body["outputConfig"].(map[string]any); ok {
				effort, _ = output["effort"].(string)
			}
			if body["additionalModelRequestFields"] != nil {
				extra = text(t, body["additionalModelRequestFields"])
			}
		} else {
			effort, _ = body["reasoning_effort"].(string)
		}
		if effort != tc.wantEffort || extra != tc.wantExtra || temperature != tc.wantTemperature {
			t.Errorf("%s %q: effort %q, extra %s, temperature %v", tc.model, tc.effort, effort, extra, temperature)
		}
	}
}

func TestBedrockStopReasons(t *testing.T) {
	fakeAWS(t, "")
	// A verdict that is whole is not used where the model or its filter stopped.
	whole, err := json.Marshal(testutil.Yes)
	if err != nil {
		t.Fatal(err)
	}
	for stop, tc := range map[string]struct{ text, want string }{
		"max_tokens":                    {string(whole), "cut off"},
		"model_context_window_exceeded": {string(whole), "cut off"},
		"guardrail_intervened":          {string(whole), "refused to answer"},
		"content_filtered":              {string(whole), "refused to answer"},
		"malformed_model_output":        {`"CANARY"`, "not one JSON object"},
	} {
		reply := `{"output":{"message":{"content":[{"text":` + tc.text + `}]}},"stopReason":"` + stop + `","usage":{"totalTokens":7}}`
		server, _ := bedrockServer(t, reply, nil)
		f := bedrockFilter(server.URL, haiku)
		f.APIKey = "made-up"
		if err := ask(t, f); err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "CANARY") {
			t.Errorf("%s: %v", stop, err)
		}
		if u := usage(t); u.Tokens != 7 {
			t.Errorf("%s: usage %+v", stop, u)
		}
	}
	server, _ := bedrockServer(t, `{"message":"CANARY"}`, nil)
	f := bedrockFilter(server.URL, haiku)
	f.APIKey = "made-up"
	if err := ask(t, f); err == nil || !strings.Contains(err.Error(), "not a Converse reply") {
		t.Error(err)
	}
}

func TestBedrockAddressAndProblems(t *testing.T) {
	fakeAWS(t, "[default]\nregion = ap-south-1\n[profile made-up]\nregion = ca-central-1\n")
	endpoint := func(model string, change func(e *core.LLMEndpoint)) core.LLMEndpoint {
		e := core.LLMEndpoint{Provider: "bedrock", Model: model, UserPrompt: "x", MessageTextLeavesThisMachine: true, APIKey: "made-up", Timeout: 1}
		change(&e)
		return e
	}
	// The address shows in the error of a test with sending not allowed, so
	// nothing is sent to AWS.
	for name, tc := range map[string]struct {
		e    core.LLMEndpoint
		want string
	}{
		"setting":     {endpoint("m", func(e *core.LLMEndpoint) { e.AWS.Region = "eu-central-1" }), "eu-central-1"},
		"profile":     {endpoint("m", func(e *core.LLMEndpoint) { e.AWS.Profile, e.APIKey = "made-up", "" }), "ca-central-1"},
		"the default": {endpoint("m", func(*core.LLMEndpoint) {}), "ap-south-1"},
		"an ARN":      {endpoint("arn:aws:bedrock:sa-east-1:111122223333:application-inference-profile/a", func(*core.LLMEndpoint) {}), "sa-east-1"},
	} {
		if !tc.e.Set() {
			t.Errorf("%s is not set", name)
		}
		info := tc.e.EndpointInfo("LLM")
		if len(info.Problems) != 0 || slices.Contains(info.Required, "URL") {
			t.Errorf("%s: %v, required %v", name, info.Problems, info.Required)
		}
		// The address is known to be elsewhere without the setting.
		tc.e.MessageTextLeavesThisMachine = false
		if problems := errors.Join(tc.e.EndpointInfo("LLM").Problems...); problems == nil || !strings.Contains(problems.Error(), "MessageTextLeavesThisMachine") {
			t.Errorf("%s: %v", name, problems)
		}
	}

	fakeAWS(t, "")
	for name, tc := range map[string]struct {
		change func(e *core.LLMEndpoint)
		want   string
	}{
		"no region":     {func(*core.LLMEndpoint) {}, "AWS.Region"},
		"a bad region":  {func(e *core.LLMEndpoint) { e.AWS.Region = "evil.example/" }, "AWS.Region"},
		"half a key":    {func(e *core.LLMEndpoint) { e.AWS.AccessKeyID = "CANARY" }, "SecretAccessKey"},
		"a lone token":  {func(e *core.LLMEndpoint) { e.AWS.SessionToken = "CANARY" }, "SessionToken"},
		"external only": {func(e *core.LLMEndpoint) { e.AWS.ExternalID = "CANARY" }, "RoleARN"},
		"two ways":      {func(e *core.LLMEndpoint) { e.AWS.Profile = "p" }, "not both"},
		"sigv4 and key": {func(e *core.LLMEndpoint) { e.Auth, e.AWS.Region = "sigv4", "eu-west-1" }, "no APIKey"},
		"sigv4 elsewhere": {func(e *core.LLMEndpoint) {
			e.Provider, e.Auth, e.APIKey, e.URL = "openai", "sigv4", "", ""
		}, "Provider: bedrock"},
		"AWS elsewhere":        {func(e *core.LLMEndpoint) { e.Provider, e.AWS.Region = "openai", "eu-west-1" }, "Provider: bedrock"},
		"messages with no URL": {func(e *core.LLMEndpoint) { e.API, e.URL = "messages", "" }, "needs a URL"},
		"converse elsewhere":   {func(e *core.LLMEndpoint) { e.Provider, e.API = "openai", "converse" }, "Provider: bedrock"},
		"an unknown API":       {func(e *core.LLMEndpoint) { e.API = "CANARY" }, "API is not one of"},
		"no key":               {func(e *core.LLMEndpoint) { e.Auth, e.APIKey, e.AWS.Region = "apikey", "", "eu-west-1" }, "APIKey"},
	} {
		e := endpoint("m", tc.change)
		problems := errors.Join(e.EndpointInfo("LLM").Problems...)
		if problems == nil || !strings.Contains(problems.Error(), tc.want) || strings.Contains(problems.Error(), "CANARY") {
			t.Errorf("%s: %v", name, problems)
		}
	}
}

// Keys that are replaced in the credentials file are read after the old ones are
// refused.
func TestBedrockRotatedKeys(t *testing.T) {
	fakeAWS(t, "")
	path := filepath.Join(t.TempDir(), "credentials")
	write := func(id string) {
		content := "[default]\naws_access_key_id = " + id + "\naws_secret_access_key = " + fakeSecret + "\n"
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Error(err)
		}
	}
	write("AKIAOLD")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", path)
	server := testutil.NewFakeServer(t)
	var used []string
	server.Respond = func(w http.ResponseWriter, r *http.Request) {
		id, _, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="), "/")
		used = append(used, id)
		if id == "AKIAOLD" {
			write("AKIANEW")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, converseYes)
	}
	if err := ask(t, bedrockFilter(server.URL, haiku)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(used, []string{"AKIAOLD", "AKIANEW"}) {
		t.Errorf("signed with %v", used)
	}
}
