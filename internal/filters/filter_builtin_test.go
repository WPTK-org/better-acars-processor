package filters

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Signal, frequency, flags, direction, duplicates, similarity and missing data
// have their own filter_*_test.go files.

func TestBuiltinFilters(t *testing.T) {
	yes, no := true, false
	p := core.ACARSProcessorPrefix
	terms := BuiltinFilter{}
	terms.RequireTerms.Count = 2
	terms.RequireTerms.Terms = []string{"LAV", "COFFEE", "ICE"}

	for name, test := range map[string]struct {
		filter BuiltinFilter
		m      core.APMessage
		want   bool // true when the message is filtered out
	}{
		"has text":                  {BuiltinFilter{HasText: &yes}, core.APMessage{p + "MessageText": "made up"}, false},
		"only spaces":               {BuiltinFilter{HasText: &yes}, core.APMessage{p + "MessageText": "  "}, true},
		"no text":                   {BuiltinFilter{HasText: &yes}, core.APMessage{}, true},
		"tail matches":              {BuiltinFilter{TailCode: "N00001"}, core.APMessage{p + "TailCode": "N00001"}, false},
		"tail differs":              {BuiltinFilter{TailCode: "N00001"}, core.APMessage{p + "TailCode": "N00002"}, true},
		"flight matches":            {BuiltinFilter{FlightNumber: "XX0001"}, core.APMessage{p + "FlightNumber": "XX0001"}, false},
		"flight differs":            {BuiltinFilter{FlightNumber: "XX0001"}, core.APMessage{p + "FlightNumber": "XX0002"}, true},
		"station matches":           {BuiltinFilter{StationID: "TEST"}, core.APMessage{p + "StationId": "TEST"}, false},
		"station differs":           {BuiltinFilter{StationID: "TEST"}, core.APMessage{p + "StationId": "OTHER"}, true},
		"label listed":              {BuiltinFilter{Labels: []string{"Q0", "H1"}}, core.APMessage{p + "Label": "H1"}, false},
		"label not listed":          {BuiltinFilter{Labels: []string{"Q0", "H1"}}, core.APMessage{p + "Label": "_d"}, true},
		"from ground station":       {BuiltinFilter{FromGroundStation: &yes}, core.APMessage{p + "From": "Ground station"}, false},
		"not from ground station":   {BuiltinFilter{FromGroundStation: &yes}, core.APMessage{p + "From": "Aircraft"}, true},
		"ground station not wanted": {BuiltinFilter{FromGroundStation: &no}, core.APMessage{p + "From": "Ground station"}, true},
		"all terms":                 {BuiltinFilter{RequireAllTerms: []string{"LAV", "COFFEE"}}, core.APMessage{p + "MessageText": "COFFEE AND LAV"}, false},
		"a term missing":            {BuiltinFilter{RequireAllTerms: []string{"LAV", "COFFEE"}}, core.APMessage{p + "MessageText": "COFFEE"}, true},
		"enough terms":              {terms, core.APMessage{p + "MessageText": "ICE FOR THE COFFEE"}, false},
		"too few terms":             {terms, core.APMessage{p + "MessageText": "COFFEE"}, true},
		"freetext":                  {BuiltinFilter{FreetextTermPresent: &yes}, core.APMessage{p + "MessageText": "PAX ON BOARD"}, false},
		"not freetext":              {BuiltinFilter{FreetextTermPresent: &yes}, core.APMessage{p + "MessageText": "0000 1111"}, true},
		"close enough":              {BuiltinFilter{BelowDistanceMi: 100}, core.APMessage{p + "AircraftDistanceMi": 50.0}, false},
		"too far":                   {BuiltinFilter{BelowDistanceMi: 100}, core.APMessage{p + "AircraftDistanceMi": 150.0}, true},
		"far enough":                {BuiltinFilter{AboveDistanceMi: 100}, core.APMessage{p + "AircraftDistanceMi": 150.0}, false},
		"too close":                 {BuiltinFilter{AboveDistanceMi: 100}, core.APMessage{p + "AircraftDistanceMi": 50.0}, true},
		"enough words":              {BuiltinFilter{DictionaryPhraseLengthMinimum: 3}, core.APMessage{p + "MessageText": "cat dog bird"}, false},
		"too few words":             {BuiltinFilter{DictionaryPhraseLengthMinimum: 3}, core.APMessage{p + "MessageText": "cat zzzqx bird"}, true},
		"one of two fails":          {BuiltinFilter{TailCode: "N00001", FlightNumber: "XX0001"}, core.APMessage{p + "TailCode": "N00001"}, true},
		"nothing configured":        {BuiltinFilter{}, core.APMessage{}, false},
	} {
		got, reason, err := test.filter.Filter(nil, test.m)
		if err != nil {
			t.Errorf("%s: %s", name, err)
		}
		if got != test.want {
			t.Errorf("%s: filtered = %t (%s), want %t", name, got, reason, test.want)
		}
	}
}

func TestRegexMatches(t *testing.T) {
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	core.CompiledRegexes = core.PrecompiledRegex{}
	for _, s := range []string{"LAV", "COF+EE"} {
		core.CompiledRegexes[s] = regexp.MustCompile(s)
	}
	terms := []string{"LAV", "COF+EE"}

	n := func(s string, count int) bool {
		ok, err := RequireNRegexMatches(terms, s, count)
		if err != nil {
			t.Error(err)
		}
		return ok
	}
	all := func(s string) bool {
		ok, err := RequireAllRegexMatches(terms, s)
		if err != nil {
			t.Error(err)
		}
		return ok
	}
	if !n("COFFEE", 1) || n("COFFEE", 2) {
		t.Error("RequireNRegexMatches counted COFFEE wrongly")
	}
	if !all("COFFFEE LAV") || all("LAV") {
		t.Error("RequireAllRegexMatches matched wrongly")
	}
}

func TestLongestDictionaryWordPhraseLength(t *testing.T) {
	for text, want := range map[string]int64{
		"":                        0,
		"zzzqx":                   0,
		"cat dog bird":            3,
		"CAT,DOG.BIRD":            3,
		"zzzqx cat dog bird":      3,
		"cat dog zzzqx bird":      2,
		"cat zzzqx dog bird fish": 3,
	} {
		if got, reason := core.LongestDictionaryWordPhraseLength(text); got != want {
			t.Errorf("%q = %d (%s), want %d", text, got, reason, want)
		}
	}
}

func TestSplitOnCommonWordSeparators(t *testing.T) {
	got := strings.FieldsFunc("A B,C.D-E", core.SplitOnCommonWordSeparators)
	if want := []string{"A", "B", "C", "D-E"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
