package app_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/app"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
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
