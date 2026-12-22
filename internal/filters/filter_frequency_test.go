package main

import "testing"

func TestFrequencyFilter(t *testing.T) {
	p := ACARSProcessorPrefix
	f := BuiltinFilter{Frequency: 128.003}
	strict := BuiltinFilter{Frequency: 128.003, FilterOnFailure: true}
	acars := ACARSMessage{FrequencyMHz: 128.003}.Prepare()
	vdlm2 := VDLM2Message{}
	vdlm2.VDL2.FrequencyHz = 128003000
	checkFilters(t, map[string]filterCase{
		"ACARS message":   {f, acars, false},
		"VDLM2 message":   {f, vdlm2.Prepare(), false},
		"1 Hz low":        {f, APMessage{p + "FrequencyHz": 128002999}, false},
		"only MHz":        {f, APMessage{p + "FrequencyMHz": 128.003}, false},
		"next channel":    {f, APMessage{p + "FrequencyMHz": 128.028}, true},
		"other, only Hz":  {f, APMessage{p + "FrequencyHz": 136975000}, true},
		"unknown":         {f, APMessage{}, false},
		"unknown, strict": {strict, APMessage{}, true},
	})
}
