package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	log "github.com/sirupsen/logrus"
)

type WebHookReceiver struct {
	PublicPosting
	PublicationDelay
	// URL, including port and params, to the desired webhook.
	URL string `jsonschema:"required,example=https://webhook:8443/webhook/?enable_feature=yes" default:"https://webhook:8443/webhook/?enable_feature=yes"`
	// Method when calling webhook (GET,POST,PUT etc).
	Method string `jsonschema:"required,default=POST" default:"POST"`
	// Additional headers to send along with the request.
	Headers []WebHookReceiverHeaders
	// Go template for the post. Insert fields with index, and pass them through json, which adds the quotes and escaping: `{{ json (index . "ACARSProcessor.MessageText") }}`
	PayloadGoTemplate string `jsonschema:"required,example={\"tail_code\": {{ json (index . \"ACARSProcessor.TailCode\") }}}" default:"{\n \"tail_code\": {{ json (index . \"ACARSProcessor.TailCode\") }}\n}"`
}

type WebHookReceiverHeaders struct {
	// Header name.
	Name string `jsonschema:"required"` // NOTE: defaults are set in the function in schema.go
	// Header value.
	Value string `jsonschema:"required"` // NOTE: defaults are set in the function in schema.go
}

// unescapedJSON tells whether a template writes JSON that a quote or line break
// from the radio would break, which is what leaving out json does.
func unescapedJSON(name, text string) bool {
	fields := sampleMessage()
	// Every text field that can come from outside gets value. The links and the
	// ISO time cannot hold a quote or line break: they are made here, or
	// webLink has checked them. Numbers are 1, which needs no escaping.
	render := func(value string) (string, bool) {
		m := APMessage{}
		for field, sample := range fields {
			switch sample.(type) {
			case string:
				m[field] = value
				if strings.HasSuffix(field, "Link") || field == ACARSProcessorPrefix+"ReceivedAtISO8601" {
					m[field] = "x"
				}
			case bool:
				m[field] = true
			case float64:
				m[field] = 1.0
			default:
				m[field] = int64(1)
			}
		}
		out, err := renderTemplate(name, text, m)
		return out, err == nil
	}
	plain, ok := render("x")
	if !ok || !json.Valid([]byte(plain)) {
		return false // not a JSON template
	}
	hostile, ok := render("\"\n\\")
	return ok && !json.Valid([]byte(hostile))
}

// Must satisfy Receiver interface
func (w WebHookReceiver) Name() string {
	return reflect.TypeOf(w).Name()
}

func (w WebHookReceiver) info() moduleInfo {
	return moduleInfo{
		block:     "Webhook",
		required:  []string{"URL"},
		addresses: []textSetting{{"URL", w.URL}},
		templates: []templateSetting{{textSetting{"PayloadGoTemplate", w.PayloadGoTemplate}, true}},
	}
}

func (w *WebHookReceiver) secrets() []secretSetting {
	secrets := []secretSetting{{"URL", &w.URL}}
	for i := range w.Headers {
		secrets = append(secrets, secretSetting{fmt.Sprintf("Headers[%d].Value", i), &w.Headers[i].Value})
	}
	return secrets
}

func (w *WebHookReceiver) setDefaults() {
	if w.URL != "" {
		setIfUnset(&w.Method, "POST")
	}
}

func (f WebHookReceiver) Configured() bool {
	return f.URL != ""
}

func (w WebHookReceiver) Send(_ *store, d Delivery) (string, error) {
	if w.URL == "" {
		return "", errors.New("no webhook URL specified")
	}
	body, err := renderTemplate(w.Name(), w.PayloadGoTemplate, d.Message)
	if err != nil {
		return "", fmt.Errorf("error executing template, err: %w", err)
	}

	h, err := newRequest(w.Method, w.URL, strings.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("error preparing new webhook request: %w", err)
	}
	for _, header := range w.Headers {
		h.Header.Add(header.Name, header.Value)
	}
	if h.Header.Get("Content-Type") == "" {
		h.Header.Set("Content-Type", "application/json")
	}

	log.Debug(Content("%s: calling receiver", w.Name()))
	_, _, err = doRequest(h, replyLimit)
	if err != nil {
		return "", fmt.Errorf("error making webhook request: %w", err)
	}
	return "", nil
}
