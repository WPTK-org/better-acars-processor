package core

import (
	"cmp"
	"context"
	"crypto/sha256"
	_ "embed" // the prompts
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth"
	"github.com/WPTK-org/better-acars-processor/v3/internal/llmauth/signin"
	log "github.com/sirupsen/logrus"
)

// One client for the language model services, shared by the LLM filter and
// annotator. What a service is sent and how its reply is read is in llm_wire.go,
// what differs between services in llm_providers.go, how a request is signed in
// llm_auth.go and how it is sent in llm_send.go. Neither the radio text sent to
// the model nor its reply is trusted.

// LLMEndpoint is the model a filter or annotator asks, and how.
type LLMEndpoint struct {
	// Who serves the model, so that what it needs is sent. Unset is any OpenAI-compatible service, such as Ollama. openai, anthropic, gemini, openrouter, xai, meta, deepseek and openclaw need no URL. openclaw is not recommended: radio messages are untrusted and anyone can transmit one, so a message can be written to trick an agent that has tools, and OpenClaw's endpoint gives its caller operator-level control of the gateway. If the agent's model is hosted elsewhere, message text leaves this machine, and the program cannot see that. Point URL at the model server itself instead, with Provider unset: see docs/ai-openclaw.md.
	Provider string `json:",omitempty" jsonschema:"enum=,enum=openai,enum=azure,enum=vertex,enum=gemini,enum=bedrock,enum=anthropic,enum=openrouter,enum=xai,enum=meta,enum=deepseek,enum=openclaw" default:"" sendsto:"true"`
	// Base address of an OpenAI-compatible API, ending before /chat/completions. For Ollama on this machine, http://127.0.0.1:11434/v1. Unset means the Provider's own, where it has one.
	URL string `json:",omitempty" jsonschema:"example=http://127.0.0.1:11434/v1" default:"http://127.0.0.1:11434/v1" secret:"true" sendsto:"true"`
	// Model to use, by the service's name for it. A small, fast model such as Claude Haiku or its equivalent from other providers is enough to filter and annotate: docs/llm.md has accuracy and cost measured with Claude and one local model; other providers' equivalents are expected to do as well, not measured.
	Model string `json:",omitempty" jsonschema:"required,example=qwen3:8b" default:"qwen3:8b"`
	// How to sign in. Unset sends APIKey, or what is in APIKeyFile, if either is set. apikey needs one of them. tokenfile sends what is in APIKeyFile as a bearer token. none sends nothing. adc signs in to vertex or gemini with Google application default credentials; unset does so for vertex with no key. anthropicfederation and antcli sign in to Anthropic, openaifederation to OpenAI. The azure- ones sign in to Microsoft Entra ID with the Azure settings, for Provider azure. signin uses a sign-in made with -llm-signin, for openrouter, openai (ChatGPT) and gemini. For bedrock, unset also takes AWS_BEARER_TOKEN_BEDROCK, else signs with AWS credentials (sigv4).
	Auth string `json:",omitempty" jsonschema:"enum=,enum=apikey,enum=tokenfile,enum=none,enum=adc,enum=anthropicfederation,enum=antcli,enum=openaifederation,enum=azure-secret,enum=azure-certificate,enum=azure-managed-identity,enum=azure-workload-identity,enum=azure-default,enum=signin,enum=sigv4" default:"" sendsto:"true"`
	// The API spoken: chat is OpenAI's /chat/completions, messages Anthropic's /messages, converse Amazon Bedrock's Converse. Unset means messages for Provider anthropic and for a Model named claude-... on azure or vertex, generateContent for gemini with Auth: adc, whichever the Model takes for bedrock, else chat.
	API string `json:",omitempty" jsonschema:"enum=,enum=chat,enum=messages,enum=converse" default:""`
	// Sign-in settings for Anthropic.
	Anthropic LLMAnthropic `json:",omitempty"`
	// Sign-in settings for OpenAI.
	OpenAI LLMOpenAI `json:",omitempty"`
	// API key, if the service wants one.
	APIKey string `json:",omitempty" default:"" secret:"true"`
	// A file that holds the key or token, in place of APIKey. It is read for every request, so another program can replace it. A relative path starts at the config file's folder, which must then be on this machine, not on a network share.
	APIKeyFile string `json:",omitempty" default:"" path:"true" readsfile:"true"`
	// Settings of Provider azure.
	Azure LLMAzure `json:",omitzero"`
	// What Auth: signin needs.
	SignIn LLMSignIn `json:",omitzero"`
	// Your criteria or instructions for the model. More detail is better.
	UserPrompt string `json:",omitempty" jsonschema:"required" default:"Does this message talk about coffee makers or lavatories (shorthand LAV is sometimes used)?"`
	// Replaces the built-in opening instructions, which are in the prompts folder of the source. The rules about the reply and about not trusting the message are always added.
	SystemPrompt string `json:",omitempty" default:""`
	// Seconds a message may wait for its answer, waiting for a turn included, before it goes on without one. A live message that has already waited longer than this since it arrived is not sent to the model. Unset means 10.
	Timeout int `json:",omitempty" jsonschema:"default=10,minimum=0" default:"10"`
	// Needed for a model that is not on this machine or a private network: accept that message text is sent there.
	MessageTextLeavesThisMachine bool `json:",omitempty" jsonschema:"default=false" default:"false"`
	// Sent as reasoning_effort. Unset means none, which switches thinking off where the service allows it. Use low for a model that cannot switch it off, or omit to send nothing. Unset sends nothing to anthropic, xai and meta, and to bedrock what the model takes. The Messages API takes it as the effort, and none sends nothing there.
	ReasoningEffort string `json:",omitempty" jsonschema:"default=none,example=none,example=low,example=omit" default:"none"`
	// Unset means 0, the most repeatable. -1 sends none, for models that only take their own, such as reasoning models. Unset sends none to anthropic, and to bedrock what the model takes. The Messages API takes none at all.
	Temperature *float64 `json:",omitempty" default:"0"`
	// Message text, and what the decoders read in it, is cut to this many characters. Unset means 4000.
	MaxInputChars int `json:",omitempty" jsonschema:"default=4000,minimum=0" default:"4000"`
	// Most tokens a reply may take, thinking included. Unset means 512 for a filter and 1536 for an annotator.
	MaxOutputTokens int `json:",omitempty" jsonschema:"default=0,minimum=0" default:"0"`

	// Settings for vertex and gemini.
	Google LLMGoogle `json:",omitempty"`
	// The AWS identity and Region, for Provider: bedrock.
	AWS LLMAWS `json:",omitempty"`

	// The since of the message in hand, which the pipeline sets.
	Received time.Time `json:"-" yaml:"-" ap:"-"`
}

const (
	llmTimeout       = 10 * time.Second
	LLMMaxInputChars = 4000
	// Largest reply read from a model.
	LLMReplyLimit = 256 << 10
)

// baseURL is URL, or else the Provider's own.
func (e LLMEndpoint) baseURL() string {
	p := llmProviders[e.Provider]
	if p.base != nil {
		return p.base(e)
	}
	if e.URL == "" && p.derive != nil {
		return p.derive(e, false)
	}
	if e.URL == "" && p.deriveURL != nil {
		return p.deriveURL(e)
	}
	return cmp.Or(e.URL, p.url)
}

// Set tells whether the endpoint and its prompt are set.
func (e LLMEndpoint) Set() bool { return e.baseURL() != "" && e.Model != "" && e.UserPrompt != "" }

// ResolvePaths makes the relative paths of the ...File settings start at dir,
// the config file's folder.
func (e *LLMEndpoint) ResolvePaths(dir string) {
	for _, path := range []*string{&e.APIKeyFile, &e.Anthropic.IdentityTokenFile, &e.OpenAI.SubjectTokenFile, &e.Google.CredentialsFile} {
		if *path != "" && !filepath.IsAbs(*path) {
			*path = filepath.Join(dir, *path)
		}
	}
	e.Azure.resolvePaths(dir)
}

// EndpointInfo describes the endpoint settings of the module block.
func (e LLMEndpoint) EndpointInfo(block string) ModuleInfo {
	info := ModuleInfo{
		Block:     block,
		Required:  []string{"URL", "Model", "UserPrompt"},
		Addresses: []TextSetting{{"URL", e.URL}},
	}
	// The Provider or its settings may give the address.
	if p := llmProviders[e.Provider]; p.url != "" || p.derive != nil || p.deriveURL != nil || e.URL == "" && e.baseURL() != "" {
		info.Required = info.Required[1:]
	}
	problem := func(format string, args ...any) {
		info.Problems = append(info.Problems, fmt.Errorf(block+": "+format, args...))
	}
	for _, number := range []struct {
		name  string
		value int
	}{{"Timeout", e.Timeout}, {"MaxInputChars", e.MaxInputChars}, {"MaxOutputTokens", e.MaxOutputTokens}} {
		if number.value < 0 {
			problem("%s: %d is negative", number.name, number.value)
		}
	}
	// The values are not repeated: a key may be in the wrong setting.
	if _, ok := llmProviders[e.Provider]; !ok {
		problem("Provider is not one of %s", namesOf(llmProviders))
	}
	if check := llmProviders[e.Provider].check; check != nil {
		if err := check(e); err != nil {
			problem("%w", err)
		}
	}
	if _, ok := llmAPIs[e.API]; !ok && e.API != "" {
		problem("API is not one of %s", namesOf(llmAPIs))
	}
	if method, ok := llmAuthMethods[e.Auth]; !ok {
		problem("Auth is not one of %s", namesOf(llmAuthMethods))
	} else if e.Set() {
		if err := method.check(e); err != nil {
			problem("%w", err)
		}
	}
	for _, err := range e.azureProblems() {
		problem("%w", err)
	}
	for _, err := range e.checkAWS() {
		problem("%w", err)
	}
	if e.Set() && !e.MessageTextLeavesThisMachine && leavesMachine(e.baseURL(), e.Model) {
		problem("this model is not on this machine or network: set MessageTextLeavesThisMachine: true to accept that message text is sent to it")
	}
	return info
}

// namesOf lists the values a setting takes, for a message.
func namesOf[T any](values map[string]T) string {
	names := slices.DeleteFunc(slices.Sorted(maps.Keys(values)), func(n string) bool { return n == "" })
	return strings.Join(names, ", ")
}

// Services anyone would know to be elsewhere. The connection is checked too,
// which catches every other address.
var cloudHosts = []string{
	"api.anthropic.com", "api.deepseek.com", "api.grok.com", "api.groq.com", "api.meta.ai", "api.mistral.ai",
	"api.openai.com", "api.together.xyz", "api.x.ai", "generativelanguage.googleapis.com", "ollama.com", "openrouter.ai",
}

// leavesMachine tells whether an address or model name is plainly elsewhere.
func leavesMachine(address, model string) bool {
	// Ollama runs these on its own servers, though it is asked here.
	if strings.HasSuffix(model, ":cloud") || strings.HasSuffix(model, "-cloud") {
		return true
	}
	u, err := url.Parse(address)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		return !localAddress(ip)
	}
	return slices.Contains(cloudHosts, host) || isAzureHost(host) || bedrockHost(host) || strings.HasSuffix(host, azureGatewayDomain) ||
		strings.HasSuffix(host, ".googleapis.com") ||
		// OpenAI's regional hosts, such as eu.api.openai.com.
		strings.HasSuffix(host, ".api.openai.com")
}

// localAddress is this machine or a private network.
func localAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()
}

var ErrLeavesMachine = errors.New("the address is not on this machine or a private network; set MessageTextLeavesThisMachine: true to send message text there")

// newLLMClient makes the client that calls models. Without leaves it connects
// only to local addresses, whatever a name leads to, and through no proxy.
func newLLMClient(leaves bool) *http.Client {
	dialer := net.Dialer{Timeout: DialTimeout, KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext:     guardedDial(dialer),
		Proxy:           http.ProxyFromEnvironment,
		IdleConnTimeout: 90 * time.Second,
		// A request that is given up does not end the handshake.
		TLSHandshakeTimeout: DialTimeout,
	}
	if !leaves {
		transport.Proxy = nil
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, _, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			checked := dialer
			checked.Control = func(_, resolved string, _ syscall.RawConn) error {
				to, err := netip.ParseAddrPort(resolved)
				if err != nil || !localAddress(to.Addr()) {
					return ErrLeavesMachine
				}
				// A local address is not public, so this goes by the lists alone.
				if r := currentDialRules(); r.block && !AllowedHost(host, r.allowed) && !allowedIP(to.Addr(), r.allowed) {
					return ErrBlockedAddress
				}
				return nil
			}
			return checked.DialContext(ctx, network, address)
		}
	}
	// A redirect is never followed: it would move the message text elsewhere.
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// llmState is what the LLM modules keep for a run.
type llmState struct {
	// Set for a replay, which asks no model without -dry-run.
	Off bool
	// Set for a replay, to show what the models said.
	Report func(line string)
	// A place for each call in progress.
	Slots   chan struct{}
	clients map[bool]*http.Client
	cache   *replyCache
	lock    sync.Mutex
	// By address and model.
	breakers map[string]*LLMBreaker
	// By the settings, so that a token is kept from one call to the next.
	auths map[[sha256.Size]byte]llmauth.Authorizer
}

type llmKey struct{}

func LLMStateOf(s *Store) *llmState {
	return Keep(s, llmKey{}, func() *llmState {
		return &llmState{
			Slots:    make(chan struct{}, max(Settings.LLM.MaxConcurrentCalls, 1)),
			clients:  map[bool]*http.Client{false: newLLMClient(false), true: newLLMClient(true)},
			cache:    NewReplyCache(replyCacheSize),
			breakers: map[string]*LLMBreaker{},
			auths:    map[[sha256.Size]byte]llmauth.Authorizer{},
		}
	})
}

// CloseLimit is a little more than Close waits for a renewal of a sign-in: a stop that
// leaves one behind loses the sign-in, as the refresh token it spends works once.
func (st *llmState) CloseLimit() time.Duration { return signin.RenewalTime + CancelGrace }

func (st *llmState) Close() error {
	st.lock.Lock()
	auths := slices.Collect(maps.Values(st.auths))
	st.lock.Unlock()
	waitForSignIns(auths...)
	for _, c := range st.clients {
		c.CloseIdleConnections()
	}
	return nil
}

func (st *llmState) Breaker(key string) *LLMBreaker {
	st.lock.Lock()
	defer st.lock.Unlock()
	b, ok := st.breakers[key]
	if !ok {
		b = &LLMBreaker{Now: time.Now}
		st.breakers[key] = b
	}
	return b
}

// Say shows what a model said: to a replay's output, else in the log, where
// only a dry run or shadow mode shows it at the usual level.
func (st *llmState) Say(shown bool, message, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	switch {
	case st.Report != nil:
		st.Report(fmt.Sprintf("%s\n  message: %q", line, message))
	case shown || DryRun:
		log.Info(Content("%s", line), Aside(" for the message ending in %q", Last20Characters(message)))
	default:
		log.Debug(Aside("%s for the message ending in %q", line, Last20Characters(message)))
	}
}

// LLMSchema is the reply a module asks for: an object whose keys are all
// required, each a type name or a nested object.
type LLMSchema map[string]any

// json is the schema in JSON Schema, using only what strict mode takes
// everywhere.
func (s LLMSchema) json() map[string]any {
	properties := map[string]any{}
	keys := []string{}
	for key, kind := range s {
		keys = append(keys, key)
		if nested, ok := kind.(LLMSchema); ok {
			properties[key] = nested.json()
		} else {
			properties[key] = map[string]any{"type": kind}
		}
	}
	slices.Sort(keys)
	return map[string]any{"type": "object", "properties": properties, "required": keys, "additionalProperties": false}
}

// check refuses a reply with other keys than the schema's, or a null. The
// types are checked when it is decoded.
func (s LLMSchema) check(reply []byte) error {
	var object map[string]json.RawMessage
	if err := json.Unmarshal(reply, &object); err != nil {
		return errors.New("it is not one JSON object")
	}
	if len(object) != len(s) {
		return fmt.Errorf("it has %d keys, not %d", len(object), len(s))
	}
	for key, kind := range s {
		value, ok := object[key]
		if !ok || string(value) == "null" {
			return fmt.Errorf("it lacks %q", key)
		}
		if nested, ok := kind.(LLMSchema); ok {
			if err := nested.check(value); err != nil {
				return err
			}
		}
	}
	return nil
}

var thinkBlock = regexp.MustCompile(`(?s)^<(think|thinking|reasoning)>.*?</(think|thinking|reasoning)>`)

// stripThinking returns the answer of a reply that may show the model's
// thinking first, or wrap the answer in a code fence.
func stripThinking(reply string) string {
	reply = strings.TrimSpace(reply)
	for thinkBlock.MatchString(reply) {
		reply = strings.TrimSpace(thinkBlock.ReplaceAllString(reply, ""))
	}
	// Some templates open the block in the prompt, so only its end is seen.
	// An answer starts with { or a fence, and may quote the tag.
	if !strings.HasPrefix(reply, "{") && !strings.HasPrefix(reply, "```") {
		for _, tag := range []string{"</think>", "</thinking>", "</reasoning>"} {
			if i := strings.LastIndex(reply, tag); i >= 0 {
				reply = strings.TrimSpace(reply[i+len(tag):])
			}
		}
	}
	if inner, ok := strings.CutPrefix(reply, "```"); ok {
		if inner, ok = strings.CutSuffix(inner, "```"); ok {
			reply = strings.TrimSpace(strings.TrimPrefix(inner, "json"))
		}
	}
	return reply
}

// decodeReply reads a model's reply into out, if it is exactly what was asked
// for.
func decodeReply(reply string, schema LLMSchema, out any) error {
	answer := []byte(stripThinking(reply))
	err := schema.check(answer)
	if err == nil && json.Unmarshal(answer, out) != nil {
		err = errors.New("a value has the wrong type")
	}
	if err != nil {
		return fmt.Errorf("the model's reply was refused: %w", err)
	}
	return nil
}

// Characters that change how the text around them is shown.
func isBidiControl(r rune) bool { return r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 }

// What a model wrote must not mention anyone or make a link: a message can tell
// it to.
var defuse = strings.NewReplacer("@", "\uff20", "<", "\u2039", "://", ": //")

// CleanReply makes text from a model safe to pass on, cut to most characters.
// Without lines it is put on one line.
func CleanReply(s string, most int, lines bool) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			if lines {
				return r
			}
			return ' '
		case unicode.IsControl(r) || isBidiControl(r):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return Trunc(most, strings.TrimSpace(defuse.Replace(s)))
}

// clipText cuts text to most characters.
func clipText(s string, most int) string {
	if utf8.RuneCountInString(s) <= most {
		return s
	}
	return string([]rune(s)[:most])
}

// LLMRequest is one question to a model.
type LLMRequest struct {
	Endpoint LLMEndpoint
	// The one system message.
	System string
	// The radio message, and its label.
	Label, Text string
	// What our decoders make of the text, if anything.
	Decoded string
	// The schema's name.
	Name      string
	Schema    LLMSchema
	MaxTokens int
}

// ErrNotAsked is why a model was not asked, which the limits have already said.
var ErrNotAsked = errors.New("not asked")

// Ask puts a question to the model and decodes the answer into out. The answer
// is from the cache when the same was asked before.
func (st *llmState) Ask(q LLMRequest, out any) error {
	wire := q.Endpoint.wire()
	body, err := wire.body(q)
	if err != nil {
		return err
	}
	// The body holds the model, the prompts, the settings and the message.
	sum := sha256.Sum256(append([]byte(wire.url(q.Endpoint)+"\n"), body...))
	key := hex.EncodeToString(sum[:])
	if reply, ok := st.cache.Get(key); ok {
		LLMCacheHits.Add(1)
		return decodeReply(reply, q.Schema, out)
	}
	reply, err := st.Call(q.Endpoint, body, cmp.Or(q.Endpoint.MaxOutputTokens, q.MaxTokens))
	if err == nil {
		err = decodeReply(reply, q.Schema, out)
	}
	switch {
	case err == nil:
		st.cache.Put(key, reply)
	case errors.Is(err, ErrNotAsked):
		LLMSkipped.Add(1)
	default:
		LLMFailures.Add(1)
	}
	return err
}

// Call sends body and returns the text of the reply, within the limits.
func (st *llmState) Call(e LLMEndpoint, body []byte, maxTokens int) (string, error) {
	timeout := llmTimeout
	if e.Timeout > 0 {
		timeout = time.Duration(e.Timeout) * time.Second
	}
	// Calls are made in the message workers: without this a slow model lets the
	// queue back up until it drops messages.
	if !e.Received.IsZero() && time.Since(e.Received) > timeout {
		return "", fmt.Errorf("%w: the message has waited more than %s since it arrived", ErrNotAsked, timeout)
	}
	// Covers the wait for a turn too.
	ctx, cancel := context.WithTimeout(Shutdown(), timeout)
	defer cancel()

	key := e.baseURL() + "\n" + e.Model
	// The address of Vertex AI does not yet hold the file's project.
	if e.Google.CredentialsFile != "" {
		key += "\n" + e.Google.CredentialsFile
	}
	breaker := st.Breaker(key)
	// Before the wait for a turn, which would be for nothing. allow, which
	// claims the trial call, comes after it.
	if breaker.Open() {
		return "", fmt.Errorf("%w: the service keeps failing", ErrNotAsked)
	}
	select {
	case st.Slots <- struct{}{}:
		defer func() { <-st.Slots }()
	case <-ctx.Done():
		return "", fmt.Errorf("%w: no turn within %s, as many calls as LLM.MaxConcurrentCalls allows were in progress", ErrNotAsked, timeout)
	}
	if !breaker.Allow() {
		return "", fmt.Errorf("%w: the service keeps failing", ErrNotAsked)
	}
	auth, err := st.authorizer(e)
	if err != nil {
		// Also ends the trial call that Allow may have claimed.
		breaker.Failed(0)
		return "", err
	}
	logged := Settings.LLM.LogPrompts
	// Each request sent is counted on its own, a retry too. capped is why one
	// was not.
	var capped error
	count := func() (func(int64, error), error) {
		// A token is at least one byte, so this is the most the call can use.
		reserved, err := ReserveLLM(int64(len(body) + maxTokens))
		if errors.Is(err, ErrLLMCap) {
			err = fmt.Errorf("%w: %w", ErrNotAsked, err)
		}
		if err != nil {
			capped = err
			return nil, err
		}
		LLMRequests.Add(1)
		if logged {
			log.Info(Aside("LLM request: %s", body))
		}
		return reserved.settle, nil
	}
	// The one call a minute to a service that keeps failing is one request.
	again := func() bool { return !breaker.Failing() }
	reply, err := exchange(ctx, st.clients[e.MessageTextLeavesThisMachine], auth, e, body, logged, count, again)
	var status *StatusError
	var retryAfter time.Duration
	if errors.As(err, &status) {
		retryAfter = status.RetryAfter
	}
	switch {
	case err == nil:
		breaker.Succeeded()
	// Nothing was sent, which says nothing about the service.
	case capped != nil && errors.Is(err, capped):
	// A message can bring these on by itself, so hostile ones must not stop
	// the calls for the others.
	case contentCaused(err):
	case Shutdown().Err() == nil:
		breaker.Failed(retryAfter)
	}
	return reply, err
}

var (
	errCutOff  = errors.New("the reply was cut off: raise MaxOutputTokens or switch thinking off")
	errRefused = errors.New("the model refused to answer, or the service's content filter stopped the reply")
)

// contentCaused tells whether a failed call may be down to what was asked: a
// cut-off or refused reply, or a refused request.
func contentCaused(err error) bool {
	var status *StatusError
	if errors.As(err, &status) {
		switch status.Code {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			return true
		}
	}
	return errors.Is(err, errCutOff) || errors.Is(err, errRefused) || errors.Is(err, errSchema)
}

// LLMSystem is the one system message: the opening instructions, the user's,
// and the rules that always apply.
func LLMSystem(e LLMEndpoint, opening, rules string) string {
	return strings.TrimSpace(cmp.Or(e.SystemPrompt, opening)) +
		"\n\nThe operator's instructions:\n" + strings.TrimSpace(e.UserPrompt) +
		"\n\n" + strings.TrimSpace(rules)
}
