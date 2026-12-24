package filters_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

// Each module that ran has a row with its result and time.
func TestFilterRowsPerModule(t *testing.T) {
	step := filters.FilterStep{
		Builtin:  filters.BuiltinFilter{MinTextLength: 3},
		Cooldown: filters.CooldownFilter{Seconds: 60},
	}
	step.InitMemory()
	m := core.APMessage{p + "MessageText": "MADE UP", p + "TailCode": "N00001"}
	var rows []core.TraceRow
	if _, filtered, _, _ := step.RunTraced(nil, m, core.Sighting{}, &rows); filtered {
		t.Fatal("the first message was filtered")
	}
	if len(rows) != 2 || rows[0].Module != "BuiltinFilter" || rows[1].Module != "CooldownFilter" {
		t.Fatalf("rows %+v", rows)
	}
	for _, row := range rows {
		if row.Kind != core.KindFilter || row.Result != core.ResultPassed || row.Ms == nil {
			t.Errorf("row %+v", row)
		}
	}
	// The second is dropped by the cooldown, which says what it counted.
	rows = nil
	name, filtered, _, _ := step.RunTraced(nil, m, core.Sighting{}, &rows)
	if !filtered || len(rows) != 2 || rows[1].Result != core.ResultFiltered || !strings.EqualFold(rows[1].Detail, "N00001") {
		t.Fatalf("filtered %v, rows %+v", filtered, rows)
	}
	if strings.Contains(name, "MinTextLength") {
		t.Errorf("the name is %q", name)
	}
}

// What Unless keeps is marked rescued, with the option that would have dropped it.
func TestFilterRowRescued(t *testing.T) {
	step := filters.FilterStep{
		Builtin: filters.BuiltinFilter{MinTextLength: 30},
		Unless:  &filters.BuiltinFilter{TailCode: "N00001"},
	}
	var rows []core.TraceRow
	_, filtered, sure, _ := step.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP", p + "TailCode": "N00001"}, core.Sighting{}, &rows)
	if filtered || sure || len(rows) != 1 {
		t.Fatalf("filtered %v, sure %v, rows %+v", filtered, sure, rows)
	}
	if r := rows[0]; !r.Rescued || r.Result != core.ResultPassed || r.Option != "MinTextLength" || r.Detail != "1 condition" {
		t.Errorf("row %+v", r)
	}
}

// A check that could not be made is marked, and the message goes on.
func TestFilterRowUnchecked(t *testing.T) {
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{AboveSignaldB: new(-30.0)}}
	var rows []core.TraceRow
	_, filtered, sure, _ := step.RunTraced(nil, core.APMessage{}, core.Sighting{}, &rows)
	if filtered || sure || len(rows) != 1 || !rows[0].Unchecked {
		t.Errorf("filtered %v, sure %v, rows %+v", filtered, sure, rows)
	}
}

// One that is dropped because a check could not be made says so in the log, or it
// would read as an aircraft that is too far away.
func TestReasonSaysThatACheckCouldNotBeMade(t *testing.T) {
	for want, builtin := range map[string]filters.BuiltinFilter{
		"BuiltinFilter(BelowDistanceMi: no value to check)":       {BelowDistanceMi: 100, FilterOnFailure: true},
		"BuiltinFilter(Expression: no value to check)":            {Expression: `fields["Made.Up"] > 1`, FilterOnFailure: true},
		"BuiltinFilter(RequireAllRegexMatches: the check failed)": {RequireAllRegexMatches: []string{"made up, not compiled"}, FilterOnFailure: true},
	} {
		name, filtered, sure, _ := filters.FilterStep{Builtin: builtin}.Run(nil, core.APMessage{}, core.Sighting{})
		if !filtered || sure || name != want {
			t.Errorf("filtered %v, sure %v, by %q, want by %q", filtered, sure, name, want)
		}
	}
}

// A model's verdict is cleaned and cut, and says it was turned around.
func TestLLMFilterRow(t *testing.T) {
	s := testutil.LLMEnv(t, core.LLMSettings{})
	reply := `{"interesting": true, "score": 80, "category": "crew", "reason": "` + strings.Repeat("x", 300) + `\u0007bell"}`
	step := filters.FilterStep{LLM: testutil.LLMFilter(testutil.FakeModel(t, reply).URL)}
	step.LLM.Invert = true
	var rows []core.TraceRow
	_, filtered, _, err := step.RunTraced(s, testutil.ReceivedMessage(), core.Sighting{}, &rows)
	if err != nil || !filtered || len(rows) != 1 {
		t.Fatalf("filtered %v, error %v, rows %+v", filtered, err, rows)
	}
	if r := rows[0]; !r.Inverted || len([]rune(r.Detail)) > core.RemoteTextLimit || strings.Contains(r.Detail, "_INVERTED_") || strings.ContainsRune(r.Detail, 7) {
		t.Errorf("row %+v", r)
	}
}

// The reason a message was too like an earlier one has no option name in it.
func TestSimilarityDetailIsPlain(t *testing.T) {
	testutil.NewTestDB(t)
	storeACARS(t, "PLEASE SEND THE GATE")
	_, reason, err := similarity(10, false).FilterSimilarAPMessage(text("PLEASE SEND THE GATE"))
	if err != nil || !strings.Contains(reason, "similar to a previous message") || strings.Contains(reason, "BuiltinFilter") {
		t.Errorf("reason %q, error %v", reason, err)
	}
}

// What the cooldown counted by comes from the air, so its row, its name and the
// log say it cleaned and cut.
func TestCooldownDetailIsCleaned(t *testing.T) {
	step := filters.FilterStep{Cooldown: filters.CooldownFilter{Seconds: 60, By: "flight"}}
	step.InitMemory()
	m := core.APMessage{p + "FlightNumber": "XX1\n\u202e" + strings.Repeat("9", 300)}
	var rows []core.TraceRow
	_, _, _, _ = step.RunTraced(nil, m, core.Sighting{}, &rows)
	rows = nil
	name, filtered, _, _ := step.RunTraced(nil, m, core.Sighting{}, &rows)
	if !filtered || len(rows) != 1 {
		t.Fatalf("filtered %v, rows %+v", filtered, rows)
	}
	for what, got := range map[string]string{"detail": rows[0].Detail, "name": name} {
		if strings.ContainsAny(got, "\n\u202e") || len([]rune(got)) > core.RemoteTextLimit+len("CooldownFilter()") {
			t.Errorf("the %s is %d characters: %q", what, len([]rune(got)), got)
		}
	}
	if len([]rune(rows[0].Detail)) != core.RemoteTextLimit {
		t.Errorf("detail %q", rows[0].Detail)
	}
}

// The detail of a rescued row counts the conditions of Unless in words.
func TestUnlessDetailWording(t *testing.T) {
	for want, unless := range map[string]filters.BuiltinFilter{
		"1 condition":  {TailCode: "N00001"},
		"2 conditions": {TailCode: "N00001", MinTextLength: 3},
	} {
		step := filters.FilterStep{Builtin: filters.BuiltinFilter{MinTextLength: 30}, Unless: &unless}
		var rows []core.TraceRow
		_, _, _, _ = step.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP", p + "TailCode": "N00001"}, core.Sighting{}, &rows)
		if len(rows) != 1 || !rows[0].Rescued || rows[0].Detail != want {
			t.Errorf("want %q: rows %+v", want, rows)
		}
	}
}

// A reason is put in parentheses by its caller, so it has none of its own when
// no option filtered, and the name and the row carry the cleaned text.
func TestReasonHasNoNestedParentheses(t *testing.T) {
	for name, r := range map[string]filters.BuiltinResult{
		"result inverted":  {InvertedResult: true},
		"inverted":         {Inverted: true},
		"both":             {Inverted: true, InvertedResult: true},
		"option":           {Option: "MinTextLength"},
		"option, detail":   {Option: "MinTextLength", Detail: "3 characters"},
		"option, inverted": {Option: "MinTextLength", Inverted: true},
		"option, result":   {Option: "MinTextLength", InvertedResult: true},
		"option, all":      {Option: "MinTextLength", Detail: "3 characters", Inverted: true, InvertedResult: true},
	} {
		if got := r.Reason(); strings.ContainsAny(got, "()") {
			t.Errorf("%s: %q has parentheses", name, got)
		}
	}
	if got := (filters.BuiltinResult{Option: "MinTextLength", Inverted: true}).Reason(); got != "MinTextLength, inverted" {
		t.Errorf("reason %q", got)
	}
	// What the step makes of it, wrapped once.
	inverted := filters.FilterStep{Builtin: filters.BuiltinFilter{Invert: true, MinTextLength: 3}}
	if name, filtered, _, _ := inverted.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP"}, core.Sighting{}, nil); !filtered || strings.Count(name, "(") != 1 || strings.Count(name, ")") != 1 {
		t.Errorf("filtered %v, name %q", filtered, name)
	}
	step := filters.FilterStep{Builtin: filters.BuiltinFilter{InvertResult: true, MinTextLength: 3}}
	name, filtered, _, _ := step.RunTraced(nil, core.APMessage{p + "MessageText": "MADE UP"}, core.Sighting{}, nil)
	if !filtered || strings.Contains(name, "((") {
		t.Errorf("filtered %v, name %q", filtered, name)
	}
}
