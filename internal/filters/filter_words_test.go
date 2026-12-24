package filters_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestWordAlerts(t *testing.T) {
	p := core.ACARSProcessorPrefix
	msg := func(label, text string) core.APMessage {
		return core.APMessage{p + "Label": label, p + "MessageText": text}
	}
	words := func(w ...string) filters.BuiltinFilter {
		return filters.BuiltinFilter{WordAlerts: []filters.WordAlert{{Words: w}}}
	}
	alert := func(a ...filters.WordAlert) filters.BuiltinFilter { return filters.BuiltinFilter{WordAlerts: a} }
	testutil.CompiledPattern(t, `7[0-9]{2}-800`)
	smoke := filters.WordAlert{Words: []string{"smoke"}, ExcludePhrases: []string{"no smoking", "smoke detector"}}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"whole word":                  {Filter: words("fire"), M: msg("5Z", "THERE IS A FIRE."), Want: false},
		"inside a word":               {Filter: words("fire"), M: msg("5Z", "FIREFLY BONFIRE"), Want: true},
		"before a number":             {Filter: words("fire"), M: msg("5Z", "FIRE2"), Want: true},
		"under a score":               {Filter: words("fire"), M: msg("5Z", "A_FIRE"), Want: true},
		"later occurrence":            {Filter: words("fire"), M: msg("5Z", "FIRED NOW FIRE"), Want: false},
		"slash in the word":           {Filter: words("a/c"), M: msg("5Z", "PLS CHECK A/C, THANKS"), Want: false},
		"slash is not any character":  {Filter: words("a.c"), M: msg("5Z", "ABC"), Want: true},
		"hyphen and digits":           {Filter: words("737-800"), M: msg("5Z", "SWAP TO 737-800"), Want: false},
		"hyphen, longer":              {Filter: words("737-800"), M: msg("5Z", "737-8000"), Want: true},
		"ends in punctuation":         {Filter: words("c++"), M: msg("5Z", "WRITE C++ PLS"), Want: false},
		"two words over lines":        {Filter: words("pan pan"), M: msg("5Z", "PAN\r\nPAN"), Want: false},
		"no word":                     {Filter: words("lol"), M: msg("5Z", "HELLO"), Want: true},
		"no text":                     {Filter: words("lol"), M: core.APMessage{}, Want: true},
		"skipped label":               {Filter: alert(filters.WordAlert{Words: []string{"lol"}, SkipLabels: []string{"H1"}}), M: msg("H1", "LOL"), Want: true},
		"other label":                 {Filter: alert(filters.WordAlert{Words: []string{"lol"}, SkipLabels: []string{"H1"}}), M: msg("5Z", "LOL"), Want: false},
		"excluded phrase":             {Filter: alert(smoke), M: msg("5Z", "NO  SMOKING SIGN, SMOKE DETECTOR INOP"), Want: true},
		"the word outside the phrase": {Filter: alert(smoke), M: msg("5Z", "SMOKE DETECTOR OK BUT I SMELL SMOKE"), Want: false},
		"another entry":               {Filter: alert(smoke, filters.WordAlert{Words: []string{"thanks"}}), M: msg("5Z", "THANKS"), Want: false},
		"raw regex":                   {Filter: alert(filters.WordAlert{Regexes: []string{`7[0-9]{2}-800`}}), M: msg("5Z", "X737-800X"), Want: false},
		"raw regex keeps case":        {Filter: alert(filters.WordAlert{Regexes: []string{`7[0-9]{2}-800`}}), M: msg("5Z", "none"), Want: true},
		"pack":                        {Filter: alert(filters.WordAlert{Packs: []string{"medical"}}), M: msg("5Z", "PAX NEEDS A doctor"), Want: false},
		"pack, not a whole word":      {Filter: alert(filters.WordAlert{Packs: []string{"maintenance"}}), M: msg("5Z", "MELBOURNE"), Want: true},
		"emergency pack":              {Filter: alert(filters.WordAlert{Packs: []string{"emergency"}}), M: msg("5Z", "MAYDAY MAYDAY"), Want: false},
		"diversion pack":              {Filter: alert(filters.WordAlert{Packs: []string{"diversion"}}), M: msg("5Z", "WE ARE DIVERTING"), Want: false},
	})
}

func TestWordAlertsAreChecked(t *testing.T) {
	for name, a := range map[string]filters.WordAlert{
		"nothing to find": {SkipLabels: []string{"H1"}},
		"unknown pack":    {Packs: []string{"weather"}},
		"blank word":      {Words: []string{" "}},
		"blank phrase":    {Words: []string{"a"}, ExcludePhrases: []string{""}},
	} {
		if len(filters.CheckFilter(filters.BuiltinFilter{WordAlerts: []filters.WordAlert{a}})) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWordAlertRegexesAreCompiledWithTheConfig(t *testing.T) {
	const pattern = `made[0-9]up`
	for name, f := range map[string]filters.FilterStep{
		"Builtin": {Builtin: filters.BuiltinFilter{WordAlerts: []filters.WordAlert{{Regexes: []string{pattern}}}}},
		"Unless":  {Unless: &filters.BuiltinFilter{WordAlerts: []filters.WordAlert{{Regexes: []string{pattern}}}}},
	} {
		delete(core.CompiledRegexes, pattern)
		if err := config.CompileRegexes(config.Config{Steps: []config.ProcessingStep{{Filter: f}}}); err != nil || core.CompiledRegexes[pattern] == nil {
			t.Errorf("%s: not compiled: %v", name, err)
		}
		if config.CompileRegexes(config.Config{Steps: []config.ProcessingStep{{Filter: filters.FilterStep{Builtin: filters.BuiltinFilter{WordAlerts: []filters.WordAlert{{Regexes: []string{`(`}}}}}}}}) == nil {
			t.Errorf("%s: a bad regex was accepted", name)
		}
	}
	delete(core.CompiledRegexes, pattern)
}

// A phrase that comes up thousands of times must not have the whole text copied
// once for each: one long line would hold the worker for most of a minute.
func TestExcludePhrasesCopiesTheTextOnce(t *testing.T) {
	alert := filters.WordAlert{Words: []string{"smoke"}, ExcludePhrases: []string{"no smoking"}}
	allocated := func(phrases int) uint64 {
		text := strings.Repeat("NO SMOKING ", phrases)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if found, err := alert.Match("5Z", text); found != "" || err != nil {
			t.Errorf("found %q (%v)", found, err)
		}
		runtime.ReadMemStats(&after)
		return after.TotalAlloc - before.TotalAlloc
	}
	allocated(1) // compiles the terms
	// Four times the text takes four times the memory, not sixteen times.
	if short, long := allocated(1500), allocated(6000); long > 8*short {
		t.Errorf("%d bytes allocated for 1500 phrases and %d for 6000", short, long)
	}
}
