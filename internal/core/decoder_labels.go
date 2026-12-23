package core

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Our own decoders, for formats the Airframes decoder does not read. Each takes
// only the form it can prove, and leaves out the parts whose meaning is not
// known.
var labelDecoders = map[string]func(text string) (decoding, bool){
	"18": decodeLabel18,
	"19": decodeLabel19,
	"32": decodeLabel32,
	"39": decodeLabel39,
	"4R": decodeLabel4R,
}

// translated is a decoding made of a description and "Name: value" lines.
func translated(description string, lines ...string) decoding {
	return decoding{Translation: TranslationDone, report: strings.TrimSuffix(description, ":"), Text: strings.Join(append([]string{description}, lines...), "\n")}
}

// Label 18: HHMMSS,tail/flight,position in degrees and minutes, then numbers.
var label18Form = regexp.MustCompile(`^([01]\d|2[0-3])([0-5]\d)([0-5]\d),[A-Z0-9-]+/([A-Z0-9]+),([NS])(\d\d)([0-5]\d\.\d\d) ([EW])(\d{3})([0-5]\d\.\d\d),\d+,\d+,\d+,\d+\s*$`)

func decodeLabel18(text string) (decoding, bool) {
	m := label18Form.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	position := NewPosition(degrees(m[5], m[6], m[7]), degrees(m[8], m[9], m[10]), "label 18")
	if position == nil {
		return decoding{}, false
	}
	d := translated("Position Report",
		fmt.Sprintf("Time: %s:%s:%s UTC", m[1], m[2], m[3]),
		"Flight: "+m[4],
		"Aircraft Position: "+positionText(position.Latitude, position.Longitude))
	d.position = position
	return d, true
}

// degrees makes decimal degrees of a hemisphere, degrees and minutes.
func degrees(hemisphere, whole, minutes string) float64 {
	// A longitude under 100 may have a space for its first digit.
	d, _ := strconv.ParseFloat(strings.TrimSpace(whole), 64)
	m, _ := strconv.ParseFloat(minutes, 64)
	d += m / 60
	if hemisphere == "S" || hemisphere == "W" {
		return -d
	}
	return d
}

// Labels 32 and 39 open with the day, hour and label, the airports and a digit
// of unknown meaning. 32 has a flight number line next, and 39 may.
var (
	label32Form = regexp.MustCompile(`^\d{4}32 +([A-Z]{3,4}) +([A-Z]{3,4})\d *\r?\n/FN +(\d+) *(?:\r?\n(.*))?`)
	label39Form = regexp.MustCompile(`^\d{4}39 +([A-Z]{3,4}) +([A-Z]{3,4})\d *\r?\n(?:/FN +(\d+) *\r?\n)?([01]\d|2[0-3])([0-5]\d)\s`)
	runwayForm  = regexp.MustCompile(`^(0?[1-9]|[12]\d|3[0-6])[LRC]?$`)
)

// flightBetween is a decoding with the flight's airports.
func flightBetween(description, origin, destination string, lines ...string) decoding {
	d := translated(description, append([]string{"Origin: " + origin, "Destination: " + destination}, lines...)...)
	d.departure, d.destination = origin, destination
	return d
}

func decodeLabel32(text string) (decoding, bool) {
	m := label32Form.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	lines := []string{"Flight Number: " + m[3]}
	if runway := strings.TrimSpace(m[4]); runwayForm.MatchString(runway) {
		lines = append(lines, "Destination Runway: "+runway)
	}
	return flightBetween("Flight Information", m[1], m[2], lines...), true
}

func decodeLabel39(text string) (decoding, bool) {
	m := label39Form.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	var lines []string
	if m[3] != "" {
		lines = append(lines, "Flight Number: "+m[3])
	}
	// The format does not name this time. It is always some way ahead of the
	// message's own.
	lines = append(lines, fmt.Sprintf("Time, probably the estimated arrival: %s:%s UTC", m[4], m[5]))
	return flightBetween("Flight Information", m[1], m[2], lines...), true
}

// Label 19: waypoint, time, an unnamed number, flight level and wind.
var label19Form = regexp.MustCompile(`^POS +>?([A-Z0-9]{2,5}) +/([01]\d|2[0-3])([0-5]\d)/\d+/FL(\d{3})/([0-2]\d\d|3[0-5]\d|360)(\d{3})\s*$`)

func decodeLabel19(text string) (decoding, bool) {
	m := label19Form.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	speed, _ := strconv.Atoi(m[6])
	return translated("Position Report",
		"Waypoint: "+m[1],
		fmt.Sprintf("Time: %s:%s UTC", m[2], m[3]),
		"Flight Level: "+m[4],
		fmt.Sprintf("Wind: %s degrees at %d knots", m[5], speed)), true
}

// Label 4R: C31x is what the crew typed, after a digit of unknown meaning, and
// C32xx names a flight and its airports.
var (
	label4RText   = regexp.MustCompile(`(?s)^C31[A-Z0-9]{1,8} +\d(.*)$`)
	label4RFlight = regexp.MustCompile(`^C32[A-Z0-9]{2,3} +[A-Z0-9]+ +([A-Z0-9]{2}\d{1,4})/\d\d/\d\d +([A-Z]{3}) +([A-Z]{3}) `)
)

func decodeLabel4R(text string) (decoding, bool) {
	if m := label4RFlight.FindStringSubmatch(text); m != nil {
		return flightBetween("Flight Information", m[2], m[3], "Flight: "+m[1]), true
	}
	m := label4RText.FindStringSubmatch(text)
	if m == nil {
		return decoding{}, false
	}
	lines := strings.FieldsFunc(m[1], func(r rune) bool { return r == '\r' || r == '\n' })
	if strings.TrimSpace(strings.Join(lines, "")) == "" {
		return decoding{}, false
	}
	return translated("Crew Message:", lines...), true
}
