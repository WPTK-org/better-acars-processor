package core_test

import (
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestTemplateFunctions(t *testing.T) {
	testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Timezone: "America/New_York"}})
	m := core.APMessage{"when": int64(1750000000), "text": "made up `text`", "empty": ""}
	for template, want := range map[string]string{
		`{{ trunc 5 (index . "text") }}`:                  "made…",
		`{{ trunc 50 (index . "text") }}`:                 "made up `text`",
		`{{ default "n/a" (index . "empty") }}`:           "n/a",
		`{{ default "n/a" (index . "absent") }}`:          "n/a",
		`{{ default "n/a" (index . "when") }}`:            "1750000000",
		`{{ code (index . "text") }}`:                     "`made up \u02cbtext\u02cb`",
		`{{ code (index . "absent") }}`:                   "",
		`{{ ts (index . "when") }}`:                       "<t:1750000000:R>",
		`{{ ts "F" (index . "when") }}`:                   "<t:1750000000:F>",
		`{{ ts (index . "absent") }}`:                     "",
		`{{ index . "when" | ts }}`:                       "<t:1750000000:R>",
		`{{ index . "when" | ts "F" }}`:                   "<t:1750000000:F>",
		`{{ formatTime "15:04 MST" (index . "when") }}`:   "11:06 EDT",
		`{{ formatTime "15:04 MST" (index . "absent") }}`: "",
		`{{ footer }}`:                                    core.Footer,
	} {
		got, err := core.RenderTemplate("test", template, m)
		if err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", template, got, err, want)
		}
	}
}

// The example templates render from either kind of message.
func TestDefaultTemplatesRender(t *testing.T) {
	testutil.UseConfig(t, config.Config{})
	tag := func(v any, field string) string {
		f, _ := reflect.TypeOf(v).FieldByName(field)
		return f.Tag.Get("default")
	}
	messages := map[string]core.APMessage{
		"acars": testutil.DecodeACARS(t, testutil.ReadFile(t, testutil.Repo("testdata/acars/full.json"))).Prepare(),
		"vdlm2": testutil.DecodeVDLM2(t, testutil.ReadFile(t, testutil.Repo("testdata/vdlm2/full.json"))).Prepare(),
	}
	for name, template := range map[string]string{
		"discord":  tag(receivers.DiscordReceiver{}, "MessageGoTemplate"),
		"mastodon": tag(receivers.MastodonReceiver{}, "PostGoTemplate"),
		"webhook":  tag(receivers.WebHookReceiver{}, "PayloadGoTemplate"),
	} {
		for kind, m := range messages {
			got, err := core.RenderTemplate(name, template, m)
			if err != nil || got == "" || strings.Contains(got, "<no value>") || strings.Contains(got, "null") {
				t.Errorf("%s from %s: %q, %v", name, kind, got, err)
			}
		}
	}
}

func TestReceivedAtISO8601(t *testing.T) {
	key := core.ACARSProcessorPrefix + "ReceivedAtISO8601"
	for zone, want := range map[string]string{"": "2025-06-15T15:06:40Z", "America/New_York": "2025-06-15T11:06:40-04:00"} {
		testutil.UseConfig(t, config.Config{ACARSProcessorSettings: core.ACARSProcessorSettings{Timezone: zone}})
		for kind, m := range map[string]core.APMessage{
			"acars": testutil.DecodeACARS(t, `{"timestamp":1750000000.25}`).Prepare(),
			"vdlm2": testutil.DecodeVDLM2(t, `{"vdl2":{"t":{"sec":1750000000,"usec":250000}}}`).Prepare(),
		} {
			if got := m[key]; got != want {
				t.Errorf("%q %s: %v, want %s", zone, kind, got, want)
			}
		}
	}
	if got := testutil.DecodeACARS(t, `{}`).Prepare()[key]; got != "" {
		t.Errorf("no timestamp: %v", got)
	}
}

func TestTimezoneAndTimestampStyleAreChecked(t *testing.T) {
	c := config.Config{
		ACARSProcessorSettings: core.ACARSProcessorSettings{Timezone: "Nowhere/Town"},
		Steps:                  []config.ProcessingStep{{Send: receivers.ReceiverStep{Discord: receivers.DiscordReceiver{TimestampStyle: "x"}}}},
	}
	err := config.CheckOptions(c)
	for _, want := range []string{"Timezone", "TimestampStyle"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error = %v, want one naming %s", err, want)
		}
	}
}

func TestDiscordTimestampStyle(t *testing.T) {
	m := testutil.DiscordPayloadOf(t, receivers.DiscordReceiver{FormatTimestamps: true, TimestampStyle: "f"},
		core.APMessage{core.ACARSProcessorPrefix + "UnixTimestamp": int64(1750000000)})
	if !strings.Contains(m.Content, "<t:1750000000:f>") {
		t.Errorf("content = %q", m.Content)
	}
}

// Named time zones work where the system has no time zone database.
func TestTimeZoneDataIsBuiltIn(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), testutil.Repo("main.go"), nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range file.Imports {
		if i.Path.Value == `"time/tzdata"` {
			return
		}
	}
	t.Error("main.go does not import time/tzdata")
}
