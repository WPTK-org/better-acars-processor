package core

import (
	"fmt"
	"maps"
	"net/http"
	neturl "net/url"
	"slices"
	"testing"
)

// SetRestrictFile replaces what CreatePrivateFile does to restrict the file, and
// returns the function that puts it back.
func SetRestrictFile(f func(string) error) (restore func()) {
	old := restrictFile
	restrictFile = f
	return func() { restrictFile = old }
}

// TemplatesKept is how many parsed templates are kept.
func TemplatesKept() (n int) {
	usedTemplates.Range(func(any, any) bool { n++; return true })
	return n
}

// ErrNoPermissions is what a file system without permissions answers.
var ErrNoPermissions = errNoPermissions

// SetIdentityTransport sends the requests for Entra ID tokens through
// transport, and returns the function that puts the client back.
func SetIdentityTransport(transport http.RoundTripper) (restore func()) {
	old := newIdentityClient
	newIdentityClient = func(bool) *http.Client { return &http.Client{Transport: transport} }
	return func() { newIdentityClient = old }
}

// NewIdentityClient is the client that asks for Entra ID tokens, for a
// sign-in that may use the platform's own endpoint or not.
func NewIdentityClient(platform bool) *http.Client { return newIdentityClient(platform) }

// RecordIdentityClients calls record with what each identity client is made
// for, and returns the function that stops it.
func RecordIdentityClients(record func(platform bool)) (restore func()) {
	old := newIdentityClient
	newIdentityClient = func(platform bool) *http.Client {
		record(platform)
		return old(platform)
	}
	return func() { newIdentityClient = old }
}

// AzureTakesToken is whether an Entra ID token may be sent to u.
func AzureTakesToken(u *neturl.URL) bool { return azureTakesToken(u) }

// SetTokenHost lets Entra ID tokens go to host too, a made-up model service.
func SetTokenHost(host string) (restore func()) {
	old := azureTakesToken
	azureTakesToken = func(u *neturl.URL) bool { return u.Host == host || old(u) }
	return func() { azureTakesToken = old }
}

// BaseURL is the address an endpoint is asked at.
func (e LLMEndpoint) BaseURL() string { return e.baseURL() }

// SetProviderURL points a provider somewhere else, and returns the function that
// puts it back.
func SetProviderURL(name, url string) (restore func()) {
	old := llmProviders[name]
	changed := old
	changed.url = url
	llmProviders[name] = changed
	// A sign-in's made-up token may follow it there.
	host := signInTestHost
	if u, err := neturl.Parse(url); err == nil {
		signInTestHost = u.Host
	}
	return func() { llmProviders[name], signInTestHost = old, host }
}

// SignInSends signs a request to address as the endpoint's sign-in would.
func SignInSends(e LLMEndpoint, address string) (http.Header, error) {
	auth, err := newAuthorizer(e, newLLMClient(true))
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodPost, address, nil)
	if err != nil {
		return nil, err
	}
	err = auth.Authorize(req.Context(), req, nil)
	return req.Header, err
}

// ResponsesReply reads a streamed reply of the Responses API.
func ResponsesReply(stream string) (text string, tokens int64, cutOff, refused bool, err error) {
	reply, err := chatGPTResponses{}.parse([]byte(stream))
	return reply.text, reply.tokens, reply.cutOff, reply.refused, err
}

// UseClient asks every model through client.
func (st *llmState) UseClient(client *http.Client) {
	st.clients = map[bool]*http.Client{false: client, true: client}
}

// TrustAWSLoopback lets AWS credentials go to a test's own server.
func TrustAWSLoopback(t *testing.T) {
	old := awsTrustsLoopback
	awsTrustsLoopback = true
	t.Cleanup(func() { awsTrustsLoopback = old })
}

// FormFor is which of our own decoders' forms takes a message, or -1.
func FormFor(label, text string) int {
	for i, f := range labelForms {
		if len(f.labels) > 0 && !slices.Contains(f.labels, label) || !f.form.MatchString(text) {
			continue
		}
		return i
	}
	return -1
}

// Forms is how many forms our own decoders have.
func Forms() int { return len(labelForms) }

// OwnFields is what our own decoders put in a message's fields.
func OwnFields(label, text string) (APMessage, bool) {
	d, ok := ownDecoding(label, text)
	m := APMessage{}
	AddDecoding(m, d)
	return m, ok
}

// AirframesSays is what the Airframes decoder makes of a message, before any
// correction, as lines of a name and value.
func AirframesSays(label, text string) (decoder string, lines []string, err error) {
	r, err := decodeAirframes(label, text)
	for _, i := range r.Formatted.Items {
		lines = append(lines, fmt.Sprintf("%s: %v", i.Label, i.Value))
	}
	return r.Decoder.Name, lines, err
}

// AirframesCorrected are the parts of the Airframes decoder with a correction.
func AirframesCorrected() []string { return slices.Sorted(maps.Keys(airframesCorrections)) }
