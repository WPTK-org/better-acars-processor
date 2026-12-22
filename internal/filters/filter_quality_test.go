package filters_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestMaximumDecodeErrors(t *testing.T) {
	zero, two := 0, 2
	acars := core.APMessage{"ACARSMessage.ErrorCode": int64(2)}
	bad := core.APMessage{"VDLM2Message.VDL2.AVLC.ACARS.Error": true}
	good := core.APMessage{"VDLM2Message.VDL2.AVLC.ACARS.Error": false}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"at the limit":     {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &two}, M: acars, Want: false},
		"over":             {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &zero}, M: acars, Want: true},
		"real message":     {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &zero}, M: core.ACARSMessage{ErrorCode: 1}.Prepare(), Want: true},
		"VDLM2 error":      {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &two}, M: bad, Want: true},
		"VDLM2 good":       {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &zero}, M: good, Want: false},
		"not reported":     {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &zero}, M: core.APMessage{}, Want: false},
		"not said, strict": {Filter: filters.BuiltinFilter{MaximumDecodeErrors: &zero, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}

func TestMaximumGarbledShare(t *testing.T) {
	text := func(s string) core.APMessage { return core.APMessage{core.ACARSProcessorPrefix + "MessageText": s} }
	f := filters.BuiltinFilter{MaximumGarbledShare: 0.1}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"clean, several lines": {Filter: f, M: text("MADE UP\r\n\tTEXT"), Want: false},
		"one in twenty":        {Filter: f, M: text(strings.Repeat("A", 19) + "\ufffd"), Want: false},
		"half":                 {Filter: f, M: text("AB\ufffd\ue000"), Want: true},
		"no text":              {Filter: f, M: core.APMessage{}, Want: false},
	})
}
