package receivers

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type WebHookReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// URL, including port and params, to the desired webhook.
	URL string `jsonschema:"required,example=https://webhook:8443/webhook/?enable_feature=yes" default:"https://webhook:8443/webhook/?enable_feature=yes" secret:"true" sendsto:"true"`
	// Method when calling webhook (GET,POST,PUT etc).
	Method string `jsonschema:"required,default=POST" default:"POST"`
	// Additional headers to send along with the request.
	Headers []WebHookReceiverHeaders
	// Go template for the post. Insert fields with index, and pass them through json, which adds the quotes and escaping: `{{ json (index . "ACARSProcessor.MessageText") }}`. Unset sends the tail code and the text as JSON, except with GET or HEAD, which then send no body.
	PayloadGoTemplate string `json:",omitempty" jsonschema:"example={\"tail_code\": {{ json (index . \"ACARSProcessor.TailCode\") }}}" default:"{\n \"tail_code\": {{ json (index . \"ACARSProcessor.TailCode\") }}\n}"`
}

// What a webhook without a template of its own is sent.
const defaultPayloadTemplate = `{"tail_code": {{ json (index . "ACARSProcessor.TailCode") }}, "text": {{ json (index . "ACARSProcessor.MessageText") }}}`

type WebHookReceiverHeaders struct {
	// Header name.
	Name string `jsonschema:"required"` // NOTE: defaults are set in the function in schema.go
	// Header value.
	Value string `jsonschema:"required" secret:"true"` // NOTE: defaults are set in the function in schema.go
}

// UnescapedJSON tells whether a template writes JSON that a quote or line break
// from the radio would break, which is what leaving out json does.
func UnescapedJSON(name, text string) bool {
	parsed, err := core.ParseTemplate(name, text)
	if err != nil {
		return false // reported as such
	}
	fields := annotators.SampleMessage()
	// Every text field that can come from outside gets value. The links and the
	// ISO time cannot hold a quote or line break: they are made here, or
	// webLink has checked them. Numbers are 1, which needs no escaping.
	render := func(value string) (string, bool) {
		m := core.APMessage{}
		for field, sample := range fields {
			switch sample.(type) {
			case string:
				m[field] = value
				if strings.HasSuffix(field, "Link") || field == core.ACARSProcessorPrefix+"ReceivedAtISO8601" {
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
		var out strings.Builder
		err := parsed.Execute(&out, m)
		return out.String(), err == nil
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

func (w WebHookReceiver) Info() core.ModuleInfo {
	return core.ModuleInfo{
		Block:     "Webhook",
		Required:  []string{"URL"},
		Addresses: []core.TextSetting{{Name: "URL", Value: w.URL}},
		Templates: []core.TemplateSetting{{TextSetting: core.TextSetting{Name: "PayloadGoTemplate", Value: w.PayloadGoTemplate}, JSON: true}},
	}
}

func (w *WebHookReceiver) Secrets() []core.SecretSetting {
	secrets := []core.SecretSetting{{Name: "URL", Value: &w.URL}}
	for i := range w.Headers {
		secrets = append(secrets, core.SecretSetting{Name: fmt.Sprintf("Headers[%d].Value", i), Value: &w.Headers[i].Value})
	}
	return secrets
}

func (w *WebHookReceiver) SetDefaults() {
	if w.URL != "" {
		core.SetIfUnset(&w.Method, "POST")
	}
}

func (f WebHookReceiver) Configured() bool {
	return f.URL != ""
}

func (w WebHookReceiver) Send(_ *core.Store, d core.Delivery) (string, error) {
	if w.URL == "" {
		return "", errors.New("no webhook URL specified")
	}
	payload := w.PayloadGoTemplate
	if method := strings.ToUpper(w.Method); payload == "" && method != http.MethodGet && method != http.MethodHead {
		payload = defaultPayloadTemplate
	}
	body, err := core.RenderTemplate(w.Name(), payload, d.Message)
	if err != nil {
		return "", fmt.Errorf("error executing template, err: %w", err)
	}

	h, err := core.NewRequestFor(d.Ref, w.Method, w.URL, strings.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("error preparing new webhook request: %w", err)
	}
	for _, header := range w.Headers {
		h.Header.Add(header.Name, header.Value)
	}
	if h.Header.Get("Content-Type") == "" {
		h.Header.Set("Content-Type", "application/json")
	}

	log.Debug(core.Content("%s: calling receiver", w.Name()))
	_, _, err = core.DoRequest(h, core.ReplyLimit)
	if err != nil {
		return "", fmt.Errorf("error making webhook request: %w", err)
	}
	return "", nil
}
