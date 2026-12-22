package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

func TestFrequencyFilter(t *testing.T) {
	p := core.ACARSProcessorPrefix
	f := filters.BuiltinFilter{Frequency: 128.003}
	strict := filters.BuiltinFilter{Frequency: 128.003, FilterOnFailure: true}
	acars := core.ACARSMessage{FrequencyMHz: 128.003}.Prepare()
	vdlm2 := core.VDLM2Message{}
	vdlm2.VDL2.FrequencyHz = 128003000
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"ACARS message":   {Filter: f, M: acars, Want: false},
		"VDLM2 message":   {Filter: f, M: vdlm2.Prepare(), Want: false},
		"1 Hz low":        {Filter: f, M: core.APMessage{p + "FrequencyHz": 128002999}, Want: false},
		"only MHz":        {Filter: f, M: core.APMessage{p + "FrequencyMHz": 128.003}, Want: false},
		"next channel":    {Filter: f, M: core.APMessage{p + "FrequencyMHz": 128.028}, Want: true},
		"other, only Hz":  {Filter: f, M: core.APMessage{p + "FrequencyHz": 136975000}, Want: true},
		"unknown":         {Filter: f, M: core.APMessage{}, Want: false},
		"unknown, strict": {Filter: strict, M: core.APMessage{}, Want: true},
	})
}
