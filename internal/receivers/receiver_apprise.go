package receivers

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

type AppriseReceiver struct {
	core.PublicPosting
	core.PublicationDelay
	// Address of your Apprise API server (https://github.com/caronc/apprise-api). It asks for no password unless you set one up, so keep it on an internal network.
	URL string `jsonschema:"required,example=http://apprise:8000" default:"http://apprise:8000" secret:"true" sendsto:"true"`
	// Name of a configuration saved on the server. Set this or URLs, not both.
	ConfigKey string `json:",omitempty" jsonschema:"example=acars" default:"acars" secret:"true"`
	// Apprise URLs to notify, when the server holds no configuration for them. See https://appriseit.com
	URLs []string `json:",omitempty" secret:"true" sendsto:"true"`
	// Only notify the entries of the saved configuration that have these tags.
	Tag string `json:",omitempty"`
	// Format of the body. With html or markdown, the text of the message is escaped.
	Format string `json:",omitempty" jsonschema:"default=text,enum=text,enum=markdown,enum=html" default:"text"`
	// Kind of notification.
	Type string `json:",omitempty" jsonschema:"default=info,enum=info,enum=success,enum=warning,enum=failure" default:"info"`
	// User name, if the server or a proxy in front of it asks for one.
	Username string `json:",omitempty"`
	// Password that goes with Username.
	Password string `json:",omitempty" secret:"true"`
	// Go template for the title. Unset sends none.
	TitleGoTemplate string `json:",omitempty" default:"ACARS message"`
	// Go template for the message. Insert fields like this: `{{ index . "ACARSProcessor.TailCode" }}`. Unset sends the tail code and the text.
	BodyGoTemplate string `json:",omitempty" default:"New message from aircraft! Message is: {{ index . \"ACARSProcessor.MessageText\" }}"`
}

var (
	appriseFormats = []string{"text", "markdown", "html"}
	appriseTypes   = []string{"info", "success", "warning", "failure"}
	// Characters that start a link, emphasis, code, a heading or a table.
	markdownEscapes = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`,
		"[", `\[`, "]", `\]`, "(", `\(`, ")", `\)`, "#", `\#`, "|", `\|`)
	// What the server takes as a configuration's name.
	appriseKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

// shortcut: one fixed cap for every service behind Apprise, which splits or
// cuts to each service's own limit.
const appriseMaxBody, appriseMaxTitle = 8000, 250

func (a AppriseReceiver) Name() string {
	return reflect.TypeOf(a).Name()
}

func (a AppriseReceiver) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Apprise",
		Required:  []string{"URL"},
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Templates: []core.TemplateSetting{
			{TextSetting: core.TextSetting{Name: "TitleGoTemplate", Value: a.TitleGoTemplate}},
			{TextSetting: core.TextSetting{Name: "BodyGoTemplate", Value: a.BodyGoTemplate}},
		},
	}
	problem := func(format string, args ...any) {
		info.Problems = append(info.Problems, fmt.Errorf(info.Block+": "+format, args...))
	}
	// The key is not repeated: whoever knows it can notify through it.
	if a.ConfigKey != "" && !appriseKey.MatchString(a.ConfigKey) {
		problem("ConfigKey may hold only letters, digits, _ and -")
	}
	if a.ConfigKey != "" && len(a.URLs) > 0 {
		problem("set ConfigKey or URLs, not both")
	}
	if v := a.Format; v != "" && !slices.Contains(appriseFormats, v) {
		problem("Format %q is not one of %s", v, strings.Join(appriseFormats, ", "))
	}
	if v := a.Type; v != "" && !slices.Contains(appriseTypes, v) {
		problem("Type %q is not one of %s", v, strings.Join(appriseTypes, ", "))
	}
	return info
}

func (a *AppriseReceiver) Secrets() []core.SecretSetting {
	secrets := []core.SecretSetting{{Name: "URL", Value: &a.URL}, {Name: "ConfigKey", Value: &a.ConfigKey}, {Name: "Password", Value: &a.Password}}
	for i := range a.URLs {
		secrets = append(secrets, core.SecretSetting{Name: fmt.Sprintf("URLs[%d]", i), Value: &a.URLs[i]})
	}
	return secrets
}

func (a *AppriseReceiver) SetDefaults() {
	if a.URL != "" {
		core.SetIfUnset(&a.BodyGoTemplate, core.DefaultTextTemplate)
	}
}

func (a AppriseReceiver) Configured() bool {
	return a.URL != ""
}

func (a AppriseReceiver) Send(_ *core.Store, d core.Delivery) (string, error) {
	// The services behind Apprise may act on a mention.
	message := withoutMentions(d.Message)
	switch a.Format {
	case "html":
		message = core.MapText(message, html.EscapeString)
	case "markdown":
		// Markdown passes HTML through, so both are escaped. Markdown first:
		// the entities hold characters it would escape.
		message = core.MapText(message, func(text string) string { return html.EscapeString(markdownEscapes.Replace(text)) })
	}
	var title string
	if a.TitleGoTemplate != "" {
		var err error
		if title, err = core.RenderTemplate(a.Name(), a.TitleGoTemplate, message); err != nil {
			return "", err
		}
	}
	text, err := core.RenderTemplate(a.Name(), cmp.Or(a.BodyGoTemplate, core.DefaultTextTemplate), message)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(struct {
		URLs   []string `json:"urls,omitempty"`
		Title  string   `json:"title,omitempty"`
		Body   string   `json:"body"`
		Tag    string   `json:"tag,omitempty"`
		Type   string   `json:"type,omitempty"`
		Format string   `json:"format,omitempty"`
	}{a.URLs, core.Trunc(appriseMaxTitle, title), core.Trunc(appriseMaxBody, text), a.Tag, a.Type, a.Format}); err != nil {
		return "", err
	}
	address, err := url.Parse(a.URL)
	if err != nil {
		return "", fmt.Errorf("invalid URL")
	}
	// The server's paths end in a slash.
	address = address.JoinPath("notify", a.ConfigKey, "/") // #nosec G125 -- loading the config checks ConfigKey against appriseKey
	req, err := core.NewRequestFor(d.Ref, "POST", address.String(), &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.Username != "" || a.Password != "" {
		req.SetBasicAuth(a.Username, a.Password)
	}
	log.Debug(core.Content("%s: calling receiver", a.Name()))
	_, _, status, err := core.DoRequestStatus(req, core.ReplyLimit)
	// What Apprise API before 2.4 says when nothing was notified.
	if err == nil && status == http.StatusNoContent {
		err = errors.New("the Apprise server notified nothing (status 204): check ConfigKey, Tag and URLs")
	}
	return "", err
}
