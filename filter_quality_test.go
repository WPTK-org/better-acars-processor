package main

import (
	"strings"
	"testing"
)

func TestMaximumDecodeErrors(t *testing.T) {
	zero, two := 0, 2
	acars := APMessage{"ACARSMessage.ErrorCode": int64(2)}
	bad := APMessage{"VDLM2Message.VDL2.AVLC.ACARS.Error": true}
	good := APMessage{"VDLM2Message.VDL2.AVLC.ACARS.Error": false}
	checkFilters(t, map[string]filterCase{
		"at the limit":     {BuiltinFilter{MaximumDecodeErrors: &two}, acars, false},
		"over":             {BuiltinFilter{MaximumDecodeErrors: &zero}, acars, true},
		"real message":     {BuiltinFilter{MaximumDecodeErrors: &zero}, ACARSMessage{ErrorCode: 1}.Prepare(), true},
		"VDLM2 error":      {BuiltinFilter{MaximumDecodeErrors: &two}, bad, true},
		"VDLM2 good":       {BuiltinFilter{MaximumDecodeErrors: &zero}, good, false},
		"not reported":     {BuiltinFilter{MaximumDecodeErrors: &zero}, APMessage{}, false},
		"not said, strict": {BuiltinFilter{MaximumDecodeErrors: &zero, FilterOnFailure: true}, APMessage{}, true},
	})
}

func TestMaximumGarbledShare(t *testing.T) {
	text := func(s string) APMessage { return APMessage{ACARSProcessorPrefix + "MessageText": s} }
	f := BuiltinFilter{MaximumGarbledShare: 0.1}
	checkFilters(t, map[string]filterCase{
		"clean, several lines": {f, text("MADE UP\r\n\tTEXT"), false},
		"one in twenty":        {f, text(strings.Repeat("A", 19) + "\ufffd"), false},
		"half":                 {f, text("AB\ufffd\ue000"), true},
		"no text":              {f, APMessage{}, false},
	})
}
