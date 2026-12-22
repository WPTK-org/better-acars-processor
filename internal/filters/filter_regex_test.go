package filters_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
)

func regexSteps(any, all []string) config.Config {
	s := config.ProcessingStep{}
	s.Filter.Builtin.RequireRegexMatches.Terms = any
	s.Filter.Builtin.RequireAllRegexMatches = all
	return config.Config{Steps: []config.ProcessingStep{s}}
}

// A term repeated in one list, or shared between steps, must not stop the
// terms after it from being compiled.
func TestCompileRegexesSharedTerms(t *testing.T) {
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	core.CompiledRegexes = core.PrecompiledRegex{}
	c := regexSteps([]string{"A", "A", "B"}, []string{"C"})
	c.Steps = append(c.Steps, regexSteps([]string{"B", "D"}, []string{"E"}).Steps...)

	if err := config.CompileRegexes(c); err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"A", "B", "C", "D", "E"} {
		if core.CompiledRegexes[term] == nil {
			t.Errorf("%q was not compiled", term)
		}
	}
}

func TestCompileRegexesBadTermNamesStepAndOption(t *testing.T) {
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	for option, c := range map[string]config.Config{
		"RequireRegexMatches":    regexSteps([]string{"ok", "(bad"}, nil),
		"RequireAllRegexMatches": regexSteps(nil, []string{"ok", "(bad"}),
	} {
		core.CompiledRegexes = core.PrecompiledRegex{}
		err := config.CompileRegexes(c)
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
	old := core.CompiledRegexes
	t.Cleanup(func() { core.CompiledRegexes = old })
	core.CompiledRegexes = core.PrecompiledRegex{"LAV": regexp.MustCompile("LAV"), "COF+EE": regexp.MustCompile("COF+EE")}
	terms := []string{"LAV", "COF+EE"}
	one := filters.BuiltinFilter{}
	one.RequireRegexMatches.Count = 1
	one.RequireRegexMatches.Terms = terms
	all := filters.BuiltinFilter{RequireAllRegexMatches: terms}
	text := func(s string) core.APMessage { return core.APMessage{core.ACARSProcessorPrefix + "MessageText": s} }

	for name, test := range map[string]struct {
		filter filters.BuiltinFilter
		m      core.APMessage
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
