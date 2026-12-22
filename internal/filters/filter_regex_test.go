package main

import (
	"regexp"
	"strings"
	"testing"
)

func regexSteps(any, all []string) Config {
	s := ProcessingStep{}
	s.Filter.Builtin.RequireRegexMatches.Terms = any
	s.Filter.Builtin.RequireAllRegexMatches = all
	return Config{Steps: []ProcessingStep{s}}
}

// A term repeated in one list, or shared between steps, must not stop the
// terms after it from being compiled.
func TestCompileRegexesSharedTerms(t *testing.T) {
	old := CompiledRegexes
	t.Cleanup(func() { CompiledRegexes = old })
	CompiledRegexes = PrecompiledRegex{}
	c := regexSteps([]string{"A", "A", "B"}, []string{"C"})
	c.Steps = append(c.Steps, regexSteps([]string{"B", "D"}, []string{"E"}).Steps...)

	if err := compileRegexes(c); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"A", "B", "C", "D", "E"} {
		if CompiledRegexes[term] == nil {
			t.Errorf("%q was not compiled", term)
		}
	}
}

func TestCompileRegexesBadTermNamesStepAndOption(t *testing.T) {
	old := CompiledRegexes
	t.Cleanup(func() { CompiledRegexes = old })
	for option, c := range map[string]Config{
		"RequireRegexMatches":    regexSteps([]string{"ok", "(bad"}, nil),
		"RequireAllRegexMatches": regexSteps(nil, []string{"ok", "(bad"}),
	} {
		CompiledRegexes = PrecompiledRegex{}
		err := compileRegexes(c)
		if err == nil {
			t.Errorf("%s: no error", option)
			continue
		}
		for _, want := range []string{"step 1", option, `"(bad"`} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q lacks %q", option, err, want)
			}
		}
	}
}

func TestRegexFilterOptions(t *testing.T) {
	old := CompiledRegexes
	t.Cleanup(func() { CompiledRegexes = old })
	CompiledRegexes = PrecompiledRegex{"LAV": regexp.MustCompile("LAV"), "COF+EE": regexp.MustCompile("COF+EE")}
	terms := []string{"LAV", "COF+EE"}
	one := BuiltinFilter{}
	one.RequireRegexMatches.Count = 1
	one.RequireRegexMatches.Terms = terms
	all := BuiltinFilter{RequireAllRegexMatches: terms}
	text := func(s string) APMessage { return APMessage{ACARSProcessorPrefix + "MessageText": s} }

	for name, test := range map[string]struct {
		filter BuiltinFilter
		m      APMessage
		want   bool
	}{
		"one regex matches": {one, text("COFFFEE"), false},
		"no regex matches":  {one, text("TEA"), true},
		"all match":         {all, text("LAV COFFEE"), false},
		"one does not":      {all, text("LAV"), true},
	} {
		got, reason, err := test.filter.Filter(nil, test.m)
		if err != nil || got != test.want {
			t.Errorf("%s: filtered = %t (%s, %v), want %t", name, got, reason, err, test.want)
		}
	}
}
