package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Our own decoders, for formats the Airframes decoder does not read. Each takes
// only the form it can prove, and leaves out the parts whose meaning is not
// known.
var labelDecoders = map[string]func(text string) (decoding, bool){
	"18": decodeLabel18,
}

// translated is a decoding made of a description and "Name: value" lines.
func translated(description string, lines ...string) decoding {
	return decoding{translation: translationDone, text: strings.Join(append([]string{description}, lines...), "\n")}
}

// Label 18: HHMMSS,tail/flight,position in degrees and minutes, then numbers.
var label18Form = regexp.MustCompile(`^([01]\d|2[0-3])([0-5]\d)([0-5]\d),[A-Z0-9-]+/([A-Z0-9]+),([NS])(\d\d)([0-5]\d\.\d\d) ([EW])(\d{3})([0-5]\d\.\d\d),\d+,\d+,\d+,\d+\s*$`)

func decodeLabel18(text string) (decoding, bool) {
	m := label18Form.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	position := newPosition(degrees(m[5], m[6], m[7]), degrees(m[8], m[9], m[10]), "label 18")
	if position == nil {
		return decoding{}, false
	}
	d := translated("Position Report",
		fmt.Sprintf("Time: %s:%s:%s UTC", m[1], m[2], m[3]),
		"Flight: "+m[4],
		fmt.Sprintf("Aircraft Position: %.3f %s, %.3f %s", math.Abs(position.Latitude), m[5], math.Abs(position.Longitude), m[8]))
	d.position = position
	return d, true
}

// degrees makes decimal degrees of a hemisphere, degrees and minutes.
func degrees(hemisphere, whole, minutes string) float64 {
	d, _ := strconv.ParseFloat(whole, 64)
	m, _ := strconv.ParseFloat(minutes, 64)
	d += m / 60
	if hemisphere == "S" || hemisphere == "W" {
		return -d
	}
	return d
}
