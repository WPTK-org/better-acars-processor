// The color functions come from huenique v0.2.0 by tyzbit
// (https://codeberg.org/tyzbit/huenique), licensed under the GPL-3.0 like this
// program. Only what this program uses was copied.

package core

import (
	"crypto/sha256"
	"math/big"
)

// Color is an RGB color.
type Color struct {
	R, G, B uint8 `jsonschema:"minimum=0,maximum=255"`
}

// Chosen to stay distinct for people with differing color perception.
var colorStops = []Color{
	{0x64, 0x8F, 0xFF},
	{0x78, 0x5E, 0xF0},
	{0xFF, 0xB0, 0x00},
	{0xFE, 0x61, 0x00},
	{0xDC, 0x26, 0x7F},
}

// RgbForString is a 0xRRGGBB color that is always the same for the same string.
func RgbForString(s string) int {
	hash := sha256.Sum256([]byte(s))
	return int(new(big.Int).SetBytes(hash[:3]).Uint64()) //nolint:gosec // three bytes fit
}

// RgbForInt is the 0xRRGGBB color of value on the gradient from 1 to 100 of
// steps, or of the built-in colors without any.
func RgbForInt(value int, steps []Color) int {
	value = max(1, min(value, 100))
	// Steps run from 1 to 100. The built-in colors stop just short of the last
	// one, as they always have.
	span := 99
	if len(steps) == 0 {
		steps, span = colorStops, 100
	}
	at := (value - 1) * (len(steps) - 1)
	segment := at / span
	t := float64(at%span) / float64(span)

	from, to := steps[segment], steps[min(segment+1, len(steps)-1)]
	mix := func(a, b uint8) int { return int(uint8(float64(a)*(1-t) + float64(b)*t)) }
	return mix(from.R, to.R)<<16 | mix(from.G, to.G)<<8 | mix(from.B, to.B)
}
