package filters

import (
	"fmt"
	"unicode"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Filters about how well a message was received.
func init() {
	BuiltinFilterFunctions["MaximumDecodeErrors"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		// dumpvdl2 only says whether there was an error.
		if bad, ok := m["VDLM2Message.VDL2.AVLC.ACARS.Error"].(bool); ok {
			return bad, "", nil
		}
		if count, ok := core.ToFloat(m["ACARSMessage.ErrorCode"]); ok {
			return count > float64(*f.MaximumDecodeErrors), "", nil
		}
		return false, fmt.Sprintf(fieldWasEmpty, "decoder error"), core.ErrNoData
	}
	BuiltinFilterFunctions["MaximumGarbledShare"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		share := garbledShare(core.GetAPMessageCommonFieldAsString(m, "MessageText"))
		return share > f.MaximumGarbledShare, "", nil
	}
}

// garbledShare is the part of text that is replacement or unprintable
// characters, from 0 to 1.
func garbledShare(text string) float64 {
	var bad, all int
	for _, r := range text {
		all++
		if r == unicode.ReplacementChar || !unicode.IsPrint(r) && r != '\n' && r != '\r' && r != '\t' {
			bad++
		}
	}
	if all == 0 {
		return 0
	}
	return float64(bad) / float64(all)
}
