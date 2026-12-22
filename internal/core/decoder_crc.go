package main

import "unicode/utf16"

// The decoder's two checksums, in Go. See decoder/build.mjs.

var crcReversedTable, crcTable = func() (reversed, straight [256]uint16) {
	for n := range 256 {
		x, y := uint16(n), uint16(n)<<8
		for range 8 {
			if x&1 != 0 {
				x = x>>1 ^ 0x8408
			} else {
				x >>= 1
			}
			if y&0x8000 != 0 {
				y = y<<1 ^ 0x1021
			} else {
				y <<= 1
			}
		}
		reversed[n], straight[n] = x, y
	}
	return reversed, straight
}()

// crcSDLCReversed is CRC-16/IBM-SDLC with its four nibbles reversed. As in the
// JavaScript, it reads the low byte of each UTF-16 unit.
func crcSDLCReversed(data string) int {
	c := uint16(0xffff)
	for _, unit := range utf16.Encode([]rune(data)) {
		c = c>>8 ^ crcReversedTable[byte(c&0xff)^byte(unit&0xff)]
	}
	c = ^c
	return int((c&15)<<12 | (c>>4&15)<<8 | (c>>8&15)<<4 | c>>12)
}

// crcGenibus is CRC-16/GENIBUS.
func crcGenibus(data string) int {
	c := uint16(0xffff)
	for _, unit := range utf16.Encode([]rune(data)) {
		c = c<<8 ^ crcTable[byte(c>>8)^byte(unit&0xff)]
	}
	return int(^c)
}
