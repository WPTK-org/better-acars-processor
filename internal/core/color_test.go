package core

import "testing"

// The colors a value picks, as huenique v0.2.0 picked them.
func TestColors(t *testing.T) {
	for s, want := range map[string]int{"": 0xe3b0c4, "N00001": 0xe48aba, "Ground station": 0x5ac4a3} {
		if got := RgbForString(s); got != want {
			t.Errorf("%q: %#06x, want %#06x", s, got, want)
		}
	}
	for value, want := range map[int]int{
		-5: 0x648fff, 1: 0x648fff, 13: 0x6d77f7, 26: 0x785ef0, 50: 0xf9ac09,
		75: 0xfe6400, 99: 0xde2a74, 100: 0xdd2879, 200: 0xdd2879,
	} {
		if got := RgbForInt(value, nil); got != want {
			t.Errorf("%d: %#06x, want %#06x", value, got, want)
		}
	}
}
