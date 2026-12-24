package receivers_test

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWebhookContentType(t *testing.T) {
	for name, tc := range map[string]struct {
		headers []receivers.WebHookReceiverHeaders
		want    string
	}{
		"unset": {nil, "application/json"},
		"set":   {[]receivers.WebHookReceiverHeaders{{Name: "content-type", Value: "text/plain"}}, "text/plain"},
	} {
		f := testutil.NewFakeServer(t)
		w := receivers.WebHookReceiver{URL: f.URL, Method: "POST", Headers: tc.headers, PayloadGoTemplate: "{}"}
		if err := testutil.Send(w, core.NewStore(), testutil.ReceivedMessage()); err != nil {
			t.Fatal(err)
		}
		if got := testutil.OnlyRequest(t, f).Header.Values("Content-Type"); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: Content-Type = %q", name, got)
		}
	}
}

// A JSON template that puts radio text in without json is reported when the
// config loads.
func TestWarnsOfUnescapedJSONTemplate(t *testing.T) {
	for template, warned := range map[string]bool{
		`{"text": "{{ index . "ACARSProcessor.MessageText" }}"}`:      true,
		`{"text": {{ json (index . "ACARSProcessor.MessageText") }}}`: false,
		`Text: {{ index . "ACARSProcessor.MessageText" }}`:            false,
	} {
		c := config.Config{Steps: []config.ProcessingStep{{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{
			URL: "http://example.invalid", PayloadGoTemplate: template,
		}}}}}
		got := strings.Contains(strings.Join(config.StepWarnings(c), "\n"), "without json")
		if got != warned {
			t.Errorf("%s: warned = %v", template, got)
		}
	}
}

// Any field can show that a template leaves out json, and a number may be put
// in without it.
func TestWarnsOfUnescapedJSONWithAnyField(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for template, warned := range map[string]bool{
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}, "t": "{{ index . "ACARSProcessor.MessageText" }}"}`:    true,
		`{"text": "{{ index . "ACARSMessage.MessageText" }}"}`:                                                     true,
		`{"text": "{{ index . "VDLM2Message.VDL2.AVLC.ACARS.MessageText" }}"}`:                                     true,
		`{"reg": "{{ index . "Tar1090Annotator.Registration" }}"}`:                                                 true,
		`{"squawk": "{{ index . "ADSBExchangeAnnotator.Aircraft.[0].Squawk" }}"}`:                                  true,
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}}`:                                                       false,
		`{"f": {{ index . "ACARSProcessor.FrequencyMHz" }}, "t": {{ json (index . "ACARSMessage.MessageText") }}}`: false,
		`{"km": {{ index . "Tar1090Annotator.GsFIXME" }}, "at": {{ index . "ACARSProcessor.UnixTimestamp" }}}`:     false,
	} {
		if got := receivers.UnescapedJSON("test", template); got != warned {
			t.Errorf("%s: warned = %v", template, got)
		}
	}
}

// The check fills a template to see what it writes, so one that would not end, or
// would handle more text than the memory holds, is not filled: a config copied from
// somebody must not hang the check. It gets no warning, though each one here has a
// value without json. One that lists all fields gets it.
func TestTemplateThatWouldNotEnd(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	const (
		value = `{"a": "{{index . "ACARSProcessor.MessageText"}}"}`
		long  = `{{$a := printf "%1000000d" 1}}`
	)
	for name, c := range map[string]struct {
		template string
		warned   bool
	}{
		"all fields":              {`{ {{range $k, $v := .}}"{{$k}}": "{{$v}}", {{end}}"end": 1}`, true},
		"all fields, twice":       {`{"a": { {{range $k, $v := .}}"{{$k}}": "{{$v}}", {{end}}"end": 1}, "b": [{{range .}}"{{.}}", {{end}}1]}`, true},
		"a value, by with":        {`{"a": "{{with index . "ACARSProcessor.MessageText"}}{{.}}{{end}}"}`, true},
		"a block that is not run": {`{{define "a"}}{{range 5000000000}}{{end}}{{end}}` + value, true},
		"functions":               {`{{$a := printf "%1000d" 1}}{{range .}}{{$b := trunc 1 .}}{{end}}{{$b := js $a (json .)}}` + value, true},
		"a number":                {`{{range 5000000000}}{{end}}` + value, false},
		"a number, else":          {`{{if false}}{{else}}{{range 5000000000}}{{end}}{{end}}` + value, false},
		"a variable":              {`{{$n := 5000000000}}{{range $n}}{{end}}` + value, false},
		"the dot of a with":       {`{{with 5000000000}}{{range .}}{{end}}{{end}}` + value, false},
		"$ set again":             {`{{$ = 5000000000}}{{range $}}{{end}}` + value, false},
		"$ set in a with":         {`{{with $ = 5000000000}}{{range $}}{{end}}{{end}}` + value, false},
		"fields in fields":        {`{{range .}}{{range $}}{{range $}}{{range $}}{{range $}}{{end}}{{end}}{{end}}{{end}}{{end}}` + value, false},
		"definitions":             {`{{define "a"}}{{end}}` + nestedTemplates(40) + `{{template "t40"}}` + value, false},
		"text through functions":  {`{{$n := "\\" ` + strings.Repeat("| js ", 60) + `| len}}` + value, false},
		"text through a variable": {`{{$a := "0123456789"}}` + strings.Repeat(`{{$a = print $a $a}}`, 60) + value, false},
		"text by its width":       {`{{$n := printf "` + strings.Repeat("%1000000[1]d", 2) + `" 1 | len}}` + value, false},
		"text cut in a range":     {long + `{{range .}}` + strings.Repeat(`{{$b := trunc 1 $a}}`, 5) + `{{end}}` + value, false},
		"text as a time":          {long + `{{range .}}` + strings.Repeat(`{{$b := ts $a}}`, 5) + `{{end}}` + value, false},
		"the message in a range":  {`{{range .}}` + strings.Repeat(`{{$b := trunc 1 $}}`, 20) + `{{end}}` + value, false},
		"text many times":         {`{{$a := "0123456789"}}` + strings.Repeat(`{{$a = print $a $a}}`, 13) + `{{$b := js` + strings.Repeat(" $a", 300) + `}}` + value, false},
	} {
		t.Run(name, func(t *testing.T) {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			got := make(chan bool, 1)
			go func() { got <- receivers.UnescapedJSON("test", c.template) }()
			select {
			case warned := <-got:
				if warned != c.warned {
					t.Errorf("warned = %v", warned)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the check does not end")
			}
			runtime.ReadMemStats(&after)
			if megabytes := (after.TotalAlloc - before.TotalAlloc) >> 20; megabytes > 50 {
				t.Errorf("the check took %d MB of memory", megabytes)
			}
		})
	}
}

// nestedTemplates are n definitions that each call the one before twice.
func nestedTemplates(n int) string {
	var b strings.Builder
	b.WriteString(`{{define "t0"}}x{{end}}`)
	for i := range n {
		fmt.Fprintf(&b, `{{define "t%d"}}{{template "t%d"}}{{template "t%d"}}{{end}}`, i+1, i, i)
	}
	return b.String()
}

// Links and the ISO time are made by the program and cannot hold a quote or a
// line break, so a template may put them in without json.
func TestNoWarningForFieldsTheProgramMakes(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	for _, field := range []string{
		"TrackingLink", "PhotosLink", "ACARSDramaTailNumberLink", "TranslateLink",
		"ThumbnailLink", "ImageLink", "ReceivedAtISO8601",
	} {
		template := `{"v": "{{ index . "ACARSProcessor.` + field + `" }}"}`
		if receivers.UnescapedJSON("test", template) {
			t.Errorf("%s: warned", field)
		}
	}
}
