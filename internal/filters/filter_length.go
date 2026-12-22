package filters

import (
	"strings"
	"unicode/utf8"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// textLength is the number of characters of a message's text, space around it
// not counted.
func textLength(m core.APMessage) int {
	return utf8.RuneCountInString(strings.TrimSpace(core.GetAPMessageCommonFieldAsString(m, "MessageText")))
}

func init() {
	BuiltinFilterFunctions["MinTextLength"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return textLength(m) < f.MinTextLength, "", nil
	}
	BuiltinFilterFunctions["MaxTextLength"] = func(f BuiltinFilter, m core.APMessage) (bool, string, error) {
		return textLength(m) > f.MaxTextLength, "", nil
	}
}
