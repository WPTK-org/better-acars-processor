package core

import (
	"encoding/json"
	"net/http"
)

// SetTokenURLs sends identity tokens to a test server, and returns what puts
// the real addresses back.
func SetTokenURLs(url string) (restore func()) {
	anthropic, openai := anthropicTokenURL, openAITokenURL
	anthropicTokenURL, openAITokenURL = url+"/anthropic/token", url+"/openai/token"
	return func() { anthropicTokenURL, openAITokenURL = anthropic, openai }
}

// SetAPIOrigin lets a test server stand for both providers' APIs, and returns
// what puts the real ones back.
func SetAPIOrigin(url string) (restore func()) {
	real := tokenOrigins
	tokenOrigins = map[string][]string{"anthropic": {url}, "openai": {url}}
	return func() { tokenOrigins = real }
}

// CloudMessages is what a cloud that serves Claude its own way sends.
func CloudMessages(q LLMRequest, address, bodyVersion string) (string, http.Header, map[string]any, error) {
	wire := messagesWire{address: func(LLMEndpoint) string { return address }, bodyVersion: bodyVersion}
	header := http.Header{}
	wire.headers(q.Endpoint, header)
	raw, err := wire.body(q)
	if err != nil {
		return "", nil, nil, err
	}
	var body map[string]any
	err = json.Unmarshal(raw, &body)
	return wire.url(q.Endpoint), header, body, err
}
