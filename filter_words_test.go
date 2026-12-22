package main

import "testing"

func TestWordAlerts(t *testing.T) {
	p := ACARSProcessorPrefix
	msg := func(label, text string) APMessage { return APMessage{p + "Label": label, p + "MessageText": text} }
	words := func(w ...string) BuiltinFilter { return BuiltinFilter{WordAlerts: []WordAlert{{Words: w}}} }
	alert := func(a ...WordAlert) BuiltinFilter { return BuiltinFilter{WordAlerts: a} }
	compiledPattern(t, `7[0-9]{2}-800`)
	smoke := WordAlert{Words: []string{"smoke"}, ExcludePhrases: []string{"no smoking", "smoke detector"}}
	checkFilters(t, map[string]filterCase{
		"whole word":                  {words("fire"), msg("5Z", "THERE IS A FIRE."), false},
		"inside a word":               {words("fire"), msg("5Z", "FIREFLY BONFIRE"), true},
		"before a number":             {words("fire"), msg("5Z", "FIRE2"), true},
		"under a score":               {words("fire"), msg("5Z", "A_FIRE"), true},
		"later occurrence":            {words("fire"), msg("5Z", "FIRED NOW FIRE"), false},
		"slash in the word":           {words("a/c"), msg("5Z", "PLS CHECK A/C, THANKS"), false},
		"slash is not any character":  {words("a.c"), msg("5Z", "ABC"), true},
		"hyphen and digits":           {words("737-800"), msg("5Z", "SWAP TO 737-800"), false},
		"hyphen, longer":              {words("737-800"), msg("5Z", "737-8000"), true},
		"ends in punctuation":         {words("c++"), msg("5Z", "WRITE C++ PLS"), false},
		"two words over lines":        {words("pan pan"), msg("5Z", "PAN\r\nPAN"), false},
		"no word":                     {words("lol"), msg("5Z", "HELLO"), true},
		"no text":                     {words("lol"), APMessage{}, true},
		"skipped label":               {alert(WordAlert{Words: []string{"lol"}, SkipLabels: []string{"H1"}}), msg("H1", "LOL"), true},
		"other label":                 {alert(WordAlert{Words: []string{"lol"}, SkipLabels: []string{"H1"}}), msg("5Z", "LOL"), false},
		"excluded phrase":             {alert(smoke), msg("5Z", "NO  SMOKING SIGN, SMOKE DETECTOR INOP"), true},
		"the word outside the phrase": {alert(smoke), msg("5Z", "SMOKE DETECTOR OK BUT I SMELL SMOKE"), false},
		"another entry":               {alert(smoke, WordAlert{Words: []string{"thanks"}}), msg("5Z", "THANKS"), false},
		"raw regex":                   {alert(WordAlert{Regexes: []string{`7[0-9]{2}-800`}}), msg("5Z", "X737-800X"), false},
		"raw regex keeps case":        {alert(WordAlert{Regexes: []string{`7[0-9]{2}-800`}}), msg("5Z", "none"), true},
		"pack":                        {alert(WordAlert{Packs: []string{"medical"}}), msg("5Z", "PAX NEEDS A doctor"), false},
		"pack, not a whole word":      {alert(WordAlert{Packs: []string{"maintenance"}}), msg("5Z", "MELBOURNE"), true},
		"emergency pack":              {alert(WordAlert{Packs: []string{"emergency"}}), msg("5Z", "MAYDAY MAYDAY"), false},
		"diversion pack":              {alert(WordAlert{Packs: []string{"diversion"}}), msg("5Z", "WE ARE DIVERTING"), false},
	})
}

func TestWordAlertsAreChecked(t *testing.T) {
	for name, a := range map[string]WordAlert{
		"nothing to find": {SkipLabels: []string{"H1"}},
		"unknown pack":    {Packs: []string{"weather"}},
		"blank word":      {Words: []string{" "}},
		"blank phrase":    {Words: []string{"a"}, ExcludePhrases: []string{""}},
	} {
		if len(checkFilter(BuiltinFilter{WordAlerts: []WordAlert{a}})) == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestWordAlertRegexesAreCompiledWithTheConfig(t *testing.T) {
	const pattern = `made[0-9]up`
	for name, f := range map[string]FilterStep{
		"Builtin": {Builtin: BuiltinFilter{WordAlerts: []WordAlert{{Regexes: []string{pattern}}}}},
		"Unless":  {Unless: &BuiltinFilter{WordAlerts: []WordAlert{{Regexes: []string{pattern}}}}},
	} {
		delete(CompiledRegexes, pattern)
		if err := compileRegexes(Config{Steps: []ProcessingStep{{Filter: f}}}); err != nil || CompiledRegexes[pattern] == nil {
			t.Errorf("%s: not compiled: %v", name, err)
		}
		if compileRegexes(Config{Steps: []ProcessingStep{{Filter: FilterStep{Builtin: BuiltinFilter{WordAlerts: []WordAlert{{Regexes: []string{`(`}}}}}}}}) == nil {
			t.Errorf("%s: a bad regex was accepted", name)
		}
	}
	delete(CompiledRegexes, pattern)
}
