package main

import "testing"

type filterCase struct {
	filter BuiltinFilter
	m      APMessage
	want   bool // true when the message is filtered out
}

func checkFilters(t *testing.T, cases map[string]filterCase) {
	t.Helper()
	for name, test := range cases {
		got, reason, err := test.filter.Filter(nil, test.m)
		if err != nil {
			t.Errorf("%s: %s", name, err)
		}
		if got != test.want {
			t.Errorf("%s: filtered = %t (%s), want %t", name, got, reason, test.want)
		}
	}
}

func TestFlagFilters(t *testing.T) {
	yes, no := true, false
	p := ACARSProcessorPrefix
	text := APMessage{p + "MessageText": "made up"}
	ass := APMessage{"ACARSMessage.ASSStatus": "skipped"}
	more := APMessage{"ACARSMessage.More": true}
	moreVDL := APMessage{"VDLM2Message.VDL2.AVLC.ACARS.More": true}
	last := APMessage{"ACARSMessage.More": false}
	checkFilters(t, map[string]filterCase{
		"HasText false, text":       {BuiltinFilter{HasText: &no}, text, true},
		"HasText false, no text":    {BuiltinFilter{HasText: &no}, APMessage{}, false},
		"ASSStatus matches":         {BuiltinFilter{ASSStatus: "skipped"}, ass, false},
		"ASSStatus, real message":   {BuiltinFilter{ASSStatus: "skipped"}, ACARSMessage{ASSStatus: "skipped"}.Prepare(), false},
		"ASSStatus differs":         {BuiltinFilter{ASSStatus: "other"}, ass, true},
		"ASSStatus, VDLM2":          {BuiltinFilter{ASSStatus: "skipped"}, moreVDL, false},
		"ASSStatus unknown, strict": {BuiltinFilter{ASSStatus: "skipped", FilterOnFailure: true}, moreVDL, true},
		"More, ACARS":               {BuiltinFilter{More: &yes}, more, false},
		"More, VDLM2":               {BuiltinFilter{More: &yes}, moreVDL, false},
		"More, last block":          {BuiltinFilter{More: &yes}, last, true},
		"More false, last block":    {BuiltinFilter{More: &no}, last, false},
		"More false, more":          {BuiltinFilter{More: &no}, more, true},
		"More unknown":              {BuiltinFilter{More: &yes}, APMessage{}, false},
		"More unknown, strict":      {BuiltinFilter{More: &yes, FilterOnFailure: true}, APMessage{}, true},
	})
}
