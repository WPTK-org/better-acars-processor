package core

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// What the Airframes decoder reads wrong, by the name of the part of it that
// does. Each was checked against where the aircraft was, or against other
// messages of the same flight. A value that cannot be mended is taken out, as
// none is better than a wrong one. The numbers are the reports to
// github.com/airframesio/acars-decoder-typescript; a correction can go once the
// decoder in use has the fix.
var airframesCorrections = map[string]func(text string, r *AirframesResult){
	// 628, 691, and 627 and 689.
	"label-20-pos": func(text string, r *AirframesResult) { r.positionInMinutes(label20Position, text) },
	"label-4a":     func(text string, r *AirframesResult) { r.positionInMinutes(label4APosition, text) },
	"label-80": func(text string, r *AirframesResult) {
		r.positionInMinutes(label80Position, text)
		r.positionInDegrees(text)
	},
	// Flight segment changes: it gives the day and time, which is read as hours,
	// minutes and seconds, and a temperature far too warm for the air outside (692).
	"label-4a-01": func(_ string, r *AirframesResult) {
		r.remove("message_timestamp", "Message Timestamp")
		r.relabel("Outside Air Temperature (C)", "Total Air Temperature (C)")
		delete(r.Raw, "outside_air_temperature")
	},
	// The digits after ALT are no altitude: some would be 290,000 feet (631). They
	// are also the flight level that the wind at the aircraft is said to be at.
	"label-16-autpos": func(_ string, r *AirframesResult) {
		r.remove("altitude", "Altitude")
		if winds, _ := r.Raw["wind_data"].([]any); len(winds) == 1 {
			at, _ := winds[0].(map[string]any)
			r.Raw["wind_direction"], r.Raw["wind_speed"] = at["windDirection"], at["windSpeed"]
			r.relabel("Wind Data", "Wind")
			r.say("Wind", fmt.Sprintf("%v degrees at %v knots", at["windDirection"], at["windSpeed"]))
		}
	},
	// A gate, sent to an aircraft on its way to the airport named (694).
	"label-hx": func(_ string, r *AirframesResult) {
		if code, ok := r.Raw["departure_icao"]; ok {
			r.Raw["arrival_icao"] = code
			delete(r.Raw, "departure_icao")
			r.relabel("Origin", "Destination")
		}
	},
	// A request for takeoff data names the runway to take off from (695).
	"label-5z-slash": func(text string, r *AirframesResult) {
		if runway, ok := r.Raw["arrival_runway"]; ok && strings.HasPrefix(text, "/B3 TO DATA REQ") {
			r.Raw["departure_runway"] = runway
			delete(r.Raw, "arrival_runway")
			r.relabel("Arrival Runway", "Departure Runway")
		}
	},
	// Takeoff data for several runways: the first is not yet the one in use.
	"arinc-702": func(_ string, r *AirframesResult) {
		if runways, _ := r.Raw["takeoff_runways"].([]any); len(runways) > 1 {
			r.remove("departure_runway", "Departure Runway")
		}
	},
	// The weather at the airport, for landing there.
	"label-10-ldr": func(_ string, r *AirframesResult) {
		r.relabel("Outside Air Temperature (C)", "Landing Airport Temperature (C)")
		r.relabel("Wind", "Landing Airport Wind")
		r.relabel("Wind Gust", "Landing Airport Wind Gust")
		delete(r.Raw, "outside_air_temperature")
		delete(r.Raw, "wind_direction")
	},
}

// unwrap makes the decoder's name that of the part which read the message, and
// returns the text that part was given. One behind a message number and flight, or
// behind the mark of a ground system, is read by another part, which puts its own
// name in front.
func (r *AirframesResult) unwrap(text string) string {
	for {
		if name, ok := strings.CutPrefix(r.Decoder.Name, "c-band-"); ok && len(text) >= 10 {
			r.Decoder.Name, text = name, text[10:]
		} else if name, ok := strings.CutPrefix(r.Decoder.Name, "libacars-"); ok && len(text) >= 5 {
			r.Decoder.Name, text = name, strings.ReplaceAll(text, text[:5], "")
		} else {
			return text
		}
	}
}

// Positions as degrees, minutes and tenths of a minute without a point, which
// are read as thousandths of a degree.
const minutesPosition = `([NS])(\d{2})(\d{3}) ?([EW])([ \d]\d{2})(\d{3})`

var (
	label20Position = regexp.MustCompile(`^POS` + minutesPosition)
	label4APosition = regexp.MustCompile(`^` + minutesPosition)
	label80Position = regexp.MustCompile(`POS ?` + minutesPosition)
	// Label 80 also gives decimal degrees, which are read as degrees and minutes.
	decimalPosition = regexp.MustCompile(`/POS ([NS]) *(\d{1,2}\.\d{2,3}) ?([EW]) *(\d{1,3}\.\d{2,3})(?:/|\s|$)`)
)

func (r *AirframesResult) positionInMinutes(form *regexp.Regexp, text string) {
	m := form.FindStringSubmatch(text)
	if m == nil || r.Raw["position"] == nil {
		return
	}
	// 60 minutes or more are none.
	if m[3] >= "600" || m[6] >= "600" {
		r.remove("position", "Aircraft Position")
		return
	}
	tenths := func(s string) string { return s[:2] + "." + s[2:] }
	r.setPosition(degrees(m[1], m[2], tenths(m[3])), degrees(m[4], m[5], tenths(m[6])))
}

func (r *AirframesResult) positionInDegrees(text string) {
	m := decimalPosition.FindStringSubmatch(text)
	if m == nil || r.Raw["position"] == nil {
		return
	}
	latitude, _ := strconv.ParseFloat(m[2], 64)
	longitude, _ := strconv.ParseFloat(m[4], 64)
	if m[1] == "S" {
		latitude = -latitude
	}
	if m[3] == "W" {
		longitude = -longitude
	}
	r.setPosition(latitude, longitude)
}

func (r *AirframesResult) setPosition(latitude, longitude float64) {
	r.Raw["position"] = map[string]any{"latitude": latitude, "longitude": longitude}
	r.say("Aircraft Position", positionText(latitude, longitude))
}

// say changes what the line of that name says.
func (r *AirframesResult) say(label, value string) {
	for i := range r.Formatted.Items {
		if r.Formatted.Items[i].Label == label {
			r.Formatted.Items[i].Value = value
		}
	}
}

// positionText writes a position as the Airframes decoder does.
func positionText(latitude, longitude float64) string {
	hemispheres := [2]string{"N", "E"}
	if latitude < 0 {
		hemispheres[0] = "S"
	}
	if longitude < 0 {
		hemispheres[1] = "W"
	}
	return fmt.Sprintf("%.3f %s, %.3f %s", math.Abs(latitude), hemispheres[0], math.Abs(longitude), hemispheres[1])
}

// remove takes out a value and the line that says it.
func (r *AirframesResult) remove(name, label string) {
	delete(r.Raw, name)
	r.Formatted.Items = slices.DeleteFunc(r.Formatted.Items, func(i AirframesItem) bool { return i.Label == label })
}

// removePosition takes out a position that is none, and what else a report of
// nothing but zeros says (497).
func (r *AirframesResult) removePosition() {
	at, _ := r.Raw["position"].(map[string]any)
	r.remove("position", "Aircraft Position")
	r.Formatted.Items = slices.DeleteFunc(r.Formatted.Items, func(i AirframesItem) bool {
		value, _ := i.Value.(string)
		return strings.HasPrefix(value, positionText(0, 0))
	})
	if at["latitude"] == 0.0 && at["longitude"] == 0.0 && r.Raw["message_timestamp"] == 0.0 {
		r.remove("message_timestamp", "Message Timestamp")
	}
}

// removeImpossible takes out an altitude and a temperature that cannot be, and an
// altitude of 0 feet, which is what the decoder makes of one left blank or starred
// out. It goes by the exact names: a temperature of 75 degrees assumed for the
// takeoff, or of the exhaust gas, is right.
func (r *AirframesResult) removeImpossible() {
	r.keepPossible("altitude", "Altitude", " feet", func(feet float64) bool { return feet != 0 && possibleAltitude(feet) })
	r.keepPossible("outside_air_temperature", "Outside Air Temperature (C)", " degrees", func(degrees float64) bool { return temperature(degrees) != nil })
}

// keepPossible takes out the lines of that name whose value cannot be. A message
// may have several, of which the last one left is the value.
func (r *AirframesResult) keepPossible(name, label, unit string, possible func(float64) bool) {
	if _, ok := r.Raw[name]; !ok {
		return
	}
	delete(r.Raw, name)
	r.Formatted.Items = slices.DeleteFunc(r.Formatted.Items, func(i AirframesItem) bool {
		if i.Label != label {
			return false
		}
		value, err := strconv.ParseFloat(strings.TrimSuffix(fmt.Sprint(i.Value), unit), 64)
		if err != nil || !possible(value) {
			return true
		}
		r.Raw[name] = value
		return false
	})
}

// removeADSC takes out what a damaged ADS-C report says, as it is not to be
// trusted. The line that calls it damaged comes first and stays.
func (r *AirframesResult) removeADSC() {
	if at := slices.IndexFunc(r.Formatted.Items, func(i AirframesItem) bool { return i.Label == "ADS-C" }); at >= 0 {
		r.Formatted.Items = r.Formatted.Items[:at+1]
	}
}

func (r *AirframesResult) relabel(from, to string) {
	for i := range r.Formatted.Items {
		if r.Formatted.Items[i].Label == from {
			r.Formatted.Items[i].Label = to
		}
	}
}
