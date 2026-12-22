package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// One received line through decoding, preparing and a filter chain. Run with
// `go test -run '^$' -bench . -benchmem`.
func BenchmarkDecodeAndFilter(b *testing.B) {
	useConfig(b, Config{})
	filter := BuiltinFilter{HasText: new(true), RequireAllRegexMatches: []string{"MADE|UP|[a-z]"}, DictionaryPhraseLengthMinimum: 2, DuplicateWindowSeconds: 1}
	filter.duplicates = newDuplicateMemory()
	old := CompiledRegexes
	b.Cleanup(func() { CompiledRegexes = old })
	CompiledRegexes = PrecompiledRegex{"MADE|UP|[a-z]": regexp.MustCompile("MADE|UP|[a-z]")}
	paths := samples(b, "acars")
	raw, err := os.ReadFile(paths[0])
	if err != nil {
		b.Fatal(err)
	}
	line := []byte(strings.TrimSpace(strings.ReplaceAll(string(raw), "\n", " ")))
	b.ReportAllocs()
	for b.Loop() {
		message, err := decodeLine(line)
		if err != nil {
			b.Fatal(err)
		}
		m := message.(*ACARSMessage)
		if _, _, err := filter.Filter(nil, m.Prepare()); err != nil {
			b.Log(err)
		}
	}
}
