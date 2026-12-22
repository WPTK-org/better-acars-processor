package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestFlagFilters(t *testing.T) {
	yes, no := true, false
	p := core.ACARSProcessorPrefix
	text := core.APMessage{p + "MessageText": "made up"}
	ass := core.APMessage{"ACARSMessage.ASSStatus": "skipped"}
	more := core.APMessage{"ACARSMessage.More": true}
	moreVDL := core.APMessage{"VDLM2Message.VDL2.AVLC.ACARS.More": true}
	last := core.APMessage{"ACARSMessage.More": false}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"HasText false, text":       {Filter: filters.BuiltinFilter{HasText: &no}, M: text, Want: true},
		"HasText false, no text":    {Filter: filters.BuiltinFilter{HasText: &no}, M: core.APMessage{}, Want: false},
		"ASSStatus matches":         {Filter: filters.BuiltinFilter{ASSStatus: "skipped"}, M: ass, Want: false},
		"ASSStatus, real message":   {Filter: filters.BuiltinFilter{ASSStatus: "skipped"}, M: core.ACARSMessage{ASSStatus: "skipped"}.Prepare(), Want: false},
		"ASSStatus differs":         {Filter: filters.BuiltinFilter{ASSStatus: "other"}, M: ass, Want: true},
		"ASSStatus, VDLM2":          {Filter: filters.BuiltinFilter{ASSStatus: "skipped"}, M: moreVDL, Want: false},
		"ASSStatus unknown, strict": {Filter: filters.BuiltinFilter{ASSStatus: "skipped", FilterOnFailure: true}, M: moreVDL, Want: true},
		"More, ACARS":               {Filter: filters.BuiltinFilter{More: &yes}, M: more, Want: false},
		"More, VDLM2":               {Filter: filters.BuiltinFilter{More: &yes}, M: moreVDL, Want: false},
		"More, last block":          {Filter: filters.BuiltinFilter{More: &yes}, M: last, Want: true},
		"More false, last block":    {Filter: filters.BuiltinFilter{More: &no}, M: last, Want: false},
		"More false, more":          {Filter: filters.BuiltinFilter{More: &no}, M: more, Want: true},
		"More unknown":              {Filter: filters.BuiltinFilter{More: &yes}, M: core.APMessage{}, Want: false},
		"More unknown, strict":      {Filter: filters.BuiltinFilter{More: &yes, FilterOnFailure: true}, M: core.APMessage{}, Want: true},
	})
}
