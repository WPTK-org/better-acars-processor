package app_test

import (
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// One received line through decoding, preparing and a filter chain. Run with
// `go test -run '^$' -bench . -benchmem`.
func BenchmarkDecodeAndFilter(b *testing.B) {
	testutil.UseConfig(b, config.Config{})
	filter := filters.BuiltinFilter{HasText: new(true), RequireAllRegexMatches: []string{"MADE|UP|[a-z]"}, DictionaryPhraseLengthMinimum: 2, DuplicateWindowSeconds: 1}
	step := filters.FilterStep{Builtin: filter}
	step.InitMemory()
	filter = step.Builtin
	old := core.CompiledRegexes
	b.Cleanup(func() { core.CompiledRegexes = old })
	core.CompiledRegexes = core.PrecompiledRegex{"MADE|UP|[a-z]": regexp.MustCompile("MADE|UP|[a-z]")}
	paths := testutil.Samples(b, "acars")
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		b.Fatal(err)
	}
	line := []byte(strings.TrimSpace(strings.ReplaceAll(string(raw), "\n", " ")))
	b.ReportAllocs()
	for b.Loop() {
		message, err := app.DecodeLine(line)
		if err != nil {
			b.Fatal(err)
		}
		m := message.(*core.ACARSMessage)
		if _, _, err := filter.Filter(nil, m.Prepare()); err != nil {
			b.Log(err)
		}
	}
}

// One message through two steps: filters, an annotator and a send that a dry
// run leaves out. Run with `go test -run '^$' -bench Process -benchmem`.
func BenchmarkProcess(b *testing.B) { benchmarkProcess(b, false) }

// BenchmarkProcessRecords is BenchmarkProcess with the record store the server
// keeps, so each message is also stored and counted.
func BenchmarkProcessRecords(b *testing.B) { benchmarkProcess(b, true) }

func benchmarkProcess(b *testing.B, records bool) {
	steps := []config.ProcessingStep{
		{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{HasText: new(true), MinTextLength: 3, Labels: []string{"H1"}}},
			Annotate: annotators.AnnotateStep{Label: annotators.LabelAnnotator{Enabled: true}}},
		{Send: receivers.ReceiverStep{Webhook: receivers.WebHookReceiver{URL: "http://example.invalid", PayloadGoTemplate: "x"}}},
	}
	testutil.UseConfig(b, config.Config{Steps: steps})
	state := core.NewStore()
	b.Cleanup(state.Close)
	p := app.NewPipeline(config.Active.Steps, state)
	p.NoSend = true
	if records {
		p.Records = app.NewRecordStore(time.Now())
	}
	line := []byte(`{"timestamp":1760000000,"label":"H1","tail":"N00001","text":"MADE UP ONE"}`)
	b.ReportAllocs()
	for b.Loop() {
		message, err := app.DecodeLine(line)
		if err != nil {
			b.Fatal(err)
		}
		p.Process(core.NewItem(message))
	}
}
