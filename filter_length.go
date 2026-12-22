package main

import (
	"strings"
	"unicode/utf8"
)

// textLength is the number of characters of a message's text, space around it
// not counted.
func textLength(m APMessage) int {
	return utf8.RuneCountInString(strings.TrimSpace(GetAPMessageCommonFieldAsString(m, "MessageText")))
}

func init() {
	BuiltinFilterFunctions["MinTextLength"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		return textLength(m) < f.MinTextLength, "", nil
	}
	BuiltinFilterFunctions["MaxTextLength"] = func(f BuiltinFilter, m APMessage) (bool, string, error) {
		return textLength(m) > f.MaxTextLength, "", nil
	}
}
