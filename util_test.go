package main

import (
	"testing"
	"unicode/utf8"
)

// A preview never cuts a character in two.
func TestLast20CharactersKeepsRunes(t *testing.T) {
	got := Last20Characters("x" + "ééééééééééééééééééééé")
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) != 20 {
		t.Errorf("got %q (%d runes)", got, utf8.RuneCountInString(got))
	}
}
