package core

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Our own decoders, for formats the Airframes decoder does not read. Each is a
// form: a regular expression that takes only messages it can prove, whose named
// groups say what each part is (see formDecoding). A part whose meaning is not
// known has no name and is left out.
type labelForm struct {
	labels []string
	report string
	form   *regexp.Regexp
}

// Parts of the forms.
const (
	clockForm  = `(?:[01]\d|2[0-3])[0-5]\d`
	timeForm   = `(?P<time>` + clockForm + `)`
	etaForm    = `(?P<eta>` + clockForm + `)`
	runwayPart = `(?P<runway>(?:0?[1-9]|[12]\d|3[0-6])[LRC]?)`
	line       = ` *\r?\n`
	// The words of a person, to the end of the text.
	wordsForm = `(?P<words>(?s:.+))$`

	// Positions: degrees and minutes with a point, or without one as tenths, or
	// decimal degrees.
	minutesForm = `(?P<ns>[NS]) ?(?P<lat>\d\d) ?(?P<latmin>[0-5]\d\.\d+)[, ]? ?(?P<ew>[EW]) ?(?P<lon>\d{3}) ?(?P<lonmin>[0-5]\d\.\d+)`
	tenthsForm  = `(?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d\d)(?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d\d)`
	degreesForm = `(?P<ns>[NS]) ?(?P<lat>\d{1,2}\.\d{3}),(?P<ew>[EW]) ?(?P<lon>\d{1,3}\.\d{3})`

	windForm = `(?P<dir>[0-3]\d\d)(?P<knots>\d{2,3})`

	// The airports of a flight, and the airport and runway to land on.
	routeForm = `(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),(?P<landing>[A-Z]{4}),(?:` + runwayPart + `[/-])?`

	// The day, hour and label, the airports, a digit of unknown meaning and
	// perhaps a flight number.
	headerForm = `^\d{4}(?P<label>\d[0-9A-Z]) +(?P<orig>[A-Z]{3,4}) +(?P<dest>[A-Z]{3,4})\d *(?:\r?\n|$)(?:/FN +(?P<flight>\d+) *(?:\r?\n|$))?`

	// Fuel, destination and position.
	fuelForm = `^ ?/FB +(?P<fuel>\d+)/AD +(?P<dest>[A-Z]{4})/`
	// A flight, when the code of what the message is comes after it.
	afterFlight = `,(?:(?P<flight>[A-Z]{3}\d+),)?`

	// A report's name, the flight, day and time, and the airports.
	namedForm = ` *(?P<flight>[A-Z0-9]{3,7})/\d{4}` + timeForm + `(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})` + line
)

func form(labels, report, pattern string) labelForm {
	return labelForm{strings.Fields(labels), report, regexp.MustCompile(pattern)}
}

// The first form of a label that takes the text decodes it. No labels means
// every label.
var labelForms = slices.Concat([]labelForm{
	form("18", "Position Report", `^`+timeForm+`[0-5]\d,[A-Z0-9-]+/(?P<flight>[A-Z0-9]+),`+minutesForm+`,\d+,\d+,\d+,\d+\s*$`),
	form("19", "Position Report", `^POS +>?(?P<waypoint>[A-Z0-9]{2,5}) +/`+timeForm+`/\d+/FL(?P<level>[0-4]\d{2})/(?P<dir>[0-3]\d\d)(?P<knots>\d{3})\s*$`),
	form("4R", "Crew Message", `^C31[A-Z0-9]{1,8} +\d`+wordsForm),
	form("4R", "Flight Information", `^C32[A-Z0-9]{2,3} +[A-Z0-9]+ +(?P<flight>[A-Z0-9]{2}\d{1,4})/\d\d/\d\d +(?P<orig>[A-Z]{3}) +(?P<dest>[A-Z]{3}) `),

	// By label, after the header with the day, hour and label.
	form("17", "Position Report", headerForm+`(?P<waypoint>[A-Z0-9]{2,5}) +`+timeForm+`(?P<level>\d{3})`+etaForm+`(?P<temp>[-+]\d\d)`+`(?P<dir>[0-3]\d\d)(?P<knots>\d{3})\d{7}`),
	form("45", "Position Report", headerForm+`[^\r\n]* `+tenthsForm),
	form("32", "Flight Information", headerForm+` *`+runwayPart+` *(?:\r?\n|$)`),
	form("39", "Arrival Estimate", headerForm+etaForm+`N?\s`),
	form("30", "Crew Message", headerForm+`[A-Z]`+line+wordsForm),
	form("4G", "Crew Message", headerForm+`[A-Z]{4}`+line+wordsForm),
	form("", "Flight Information", headerForm+`(?P<rest>(?s:.*))$`),

	// Fields with commas between them.
	form("32", "Weather Observation", `^\d\d,I,\d*,\d,(?P<airport>[A-Z]{3}),(?P<lat21>\d{1,6}),(?P<lon21>-\d{1,7}),-?\d+,-?\d+,(?P<thousands>\d{1,2}),`+windForm+`,(?P<temp>[-+]?\d\d?),`),
	form("36", "Weather Observation", `^\d\d,M,`+timeForm+`,\d,\d,(?P<orig>[A-Z]{4}),(?P<lat>-?\d{1,2}\.\d\d),(?P<lon>-?\d{1,3}\.\d\d),[^,]*,[^,]*,(?P<thousands>\d{1,2}),`+windForm+`,(?P<temp>[-+]?\d\d?),`),
	form("33", "Position Report", `^\d{3},[FG],\d*,\d\d[A-Z]{3}\d\d,`+timeForm+`\d\d,`+degreesForm+`,(?P<feet>\d{1,5}), *\d*,`+routeForm),
	form("33", "Landing Data Request", `^LDR\d\d,\d{3},G,(?:[^,]*,){7}`+routeForm),
	form("33", "Flight Information", `^\d{3},(?:C|RB),(?:[^,]*,){5}`+routeForm),
	form("34", "Flight Information", `^\d{3},(?:C|RB),\d,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),`),
	form("35", "Flight Information", `^LRW\d\d,\d{3},G,\d*,`+routeForm),
	form("35", "Flight Information", `^\d\d,M,\d\d,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),`),
	form("36", "Position Report", `^\d{3},A,\d*,\d{6},`+timeForm+`\d\d,`+minutesForm+`,(?P<level>\d{1,3}),\d+,`+routeForm),
	form("36", "Position Report", `^\d\d,C,\d\d,\d\d[A-Z]{3}\d\d,`+timeForm+`\d\d,(?P<lat>-?\d{1,3}\.\d\d),(?P<lon>-?\d{1,3}\.\d\d),(?P<feet>\d{1,5}),\d+,`+routeForm),
	form("4P", "Flight Information", `^\d{3},C,,\d,\d\d/\d\d,(?P<orig>[A-Z]{3}),(?P<dest>[A-Z]{3}),`),
	form("14", "Arrival Estimate", `^\d{1,2},,,[YN],[YN],[YN],(?P<dest>[A-Z]{4}),`+etaForm+`[0-5]\d,\d*,(?:,*$|`+wordsForm+`)`),
	form("1L", "Delay Report", `^(?P<flight>[A-Z]{3}\d{1,4}),(?P<orig>[A-Z]{4}),\d{4}, *,`+wordsForm),

	form("10", "Message Acknowledgment", `^\d{6}/ACKMSG/\d{4}`),
	form("10", "Flight Information", `^\d{6}/OPSCTL/DA (?P<orig>[A-Z]{4})/DS (?P<dest>[A-Z]{4})\b`),
	form("10", "Landing Data", `^\d{6}/APSDLDTA/\d\d/DS (?P<dest>[A-Z]{4})(?:[^A-Z]|$)`),
	form("16", "Position Report", `^\d{6}/AUTPOS/LLD (?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d)(?P<latsec>[0-5]\d) (?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d)(?P<lonsec>[0-5]\d)\s(?:(?s:.{0,60})/WND `+windForm+`/)?`),
	form("16 37", "Crew Message", `^FTX\d\d`+namedForm+`(?:[^\r\n]*\r?\n`+minutesForm+line+`--FREETEXT--`+line+`)?`+wordsForm),
	form("99", "Position Report", `^EMR\d\d`+namedForm+tenthsForm),
	form("20", "Flight Information", `^ *\d{7}(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4}) +\d{15}`),
	form("4s", "Landing Data Request", `^CFWTL/(?P<flight>[A-Z0-9]+) */(?P<dest>[A-Z]{3})/`+runwayPart+` */L/`),
	form("5D", "ATIS Request", `^(?P<airport>[A-Z]{4})A\d{3}\s*$`),
	form("5U", "Weather Request", `^[A-Z0-9]{3}WX\d\d`+timeForm+`\d\d`+minutesForm+`\d{10}(?:`+line+`[A-Z0-9]{3}AQ,(?P<airport>[A-Z]{4}(?:,[A-Z]{4}\b)*)\b)?`),
	form("5Z", "Gate Request", `^\d\d(?P<dest>[A-Z]{4}) REQUEST GATE ASSIGNMENT ETA`+etaForm+`\b`),
	form("5Z", "Flight Information", `^/[A-Z0-9]{2} [^/\r\n]{1,20}/ (?P<orig>[A-Z]{4}) (?P<dest>[A-Z]{4}) \d\d `+timeForm+`[0-5]\d`),

	form("Q2", "Arrival Estimate", `^ *`+etaForm+` +\d+/DS (?P<dest>[A-Z]{4})\b`),
	form("Q3", "Clock Update", `^`+clockForm+` `+timeForm+`\s*$`),
	// EON is when it expects to be on the ground.
	form("Q7", "Arrival Estimate", `^OS +(?P<airport>[A-Z]{3,4}) +/EON`+etaForm+`\b`),
	form("3B 3E 3F 3J 3S", "Flight Information", `^\d\d`+timeForm+` \d\d(?P<orig>[A-Z]{3}) (?P<dest>[A-Z]{3})(?: +`+etaForm+`N|\s|$)`),
}, fuelForms())

// fuelForms are those that open with fuel, destination and position, which is
// given in two ways.
func fuelForms() (forms []labelForm) {
	const labels = "41 42 43 44"
	for _, position := range []string{minutesForm, degreesForm} {
		start := fuelForm + position + afterFlight
		forms = append(forms,
			form(labels, "In Range Report", start+`IN[AR]\d\d,(?P<landing>[A-Z]{4}),`+etaForm+`\b`),
			form(labels, "Crew Message", start+`(?:SOM|MCM|MLM|MSX)\d\d,`+wordsForm),
			form(labels, "ATIS Request", start+`ATI\d\d,(?P<airport>[A-Z]{4}(?:,[A-Z]{4}\b)*)\b`),
			form(labels, "Weather Request", start+`TWX\d\d,\d,(?P<airport>[A-Z]{4}(?:,[A-Z]{4}\b)*)\b`),
			// What comes after the position may be a code that looks like a flight.
			form(labels, "Position Report", fuelForm+position+`,`),
		)
	}
	return forms
}

// ownDecoding is what our own decoders make of a message.
func ownDecoding(label, text string) (decoding, bool) {
	for _, f := range labelForms {
		if len(f.labels) > 0 && !slices.Contains(f.labels, label) {
			continue
		}
		m := f.form.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		parts := map[string]string{}
		for i, name := range f.form.SubexpNames() {
			if name != "" {
				parts[name] = strings.TrimSpace(m[i])
			}
		}
		if named, ok := parts["label"]; ok && named != label {
			continue
		}
		if d, ok := formDecoding(label, f.report, parts); ok {
			return d, true
		}
	}
	return decoding{}, false
}

// Above what any aircraft with ACARS flies at.
const maxAltitudeFeet = 60000

// formDecoding makes fields and words of a form's parts. It reports false when
// a part cannot be what it is named.
func formDecoding(label, report string, parts map[string]string) (decoding, bool) {
	d := decoding{Translation: TranslationDone, report: report,
		departure: parts["orig"], destination: parts["dest"], arrivalRunway: parts["runway"], times: map[string]string{}}
	lines := []string{report}
	say := func(name, value string) {
		if value != "" {
			lines = append(lines, name+": "+value)
		}
	}
	clock := func(hhmm string) string {
		if hhmm == "" {
			return ""
		}
		return hhmm[:2] + ":" + hhmm[2:] + " UTC"
	}
	// The runway and the estimate are the destination's only when that is where
	// it lands.
	if landing := parts["landing"]; landing != "" && landing != d.destination {
		say("Landing Airport", landing)
		d.arrivalRunway, parts["eta"] = "", ""
	}
	say("Flight", parts["flight"])
	say("Origin", d.departure)
	say("Destination", d.destination)
	say("Destination Runway", d.arrivalRunway)
	say("Airport", strings.ReplaceAll(parts["airport"], ",", ", "))
	say("Waypoint", parts["waypoint"])
	say("Time", clock(parts["time"]))
	if eta := parts["eta"]; eta != "" {
		d.times["ETA"] = eta
		say("Estimated Time of Arrival", clock(eta))
	}

	latitude, longitude, given, ok := formPosition(parts)
	if given {
		if d.position = NewPosition(latitude, longitude, "label "+label); !ok || d.position == nil {
			return decoding{}, false
		}
		say("Aircraft Position", positionText(latitude, longitude))
	}
	feet := parts["feet"]
	if level := parts["level"]; level != "" {
		say("Flight Level", level)
		feet = level + "00"
	} else if feet != "" {
		say("Altitude", feet+" feet")
	}
	if altitude, err := strconv.Atoi(feet); err == nil {
		if altitude > maxAltitudeFeet {
			return decoding{}, false
		}
		if d.position != nil {
			d.position.AltitudeFeet = &altitude
		}
	}
	if thousands := strings.TrimLeft(parts["thousands"], "0"); thousands != "" {
		say("Altitude", "about "+thousands+",000 feet")
	}
	if degrees, err := strconv.ParseFloat(parts["temp"], 64); err == nil {
		if d.temperature = temperature(degrees); d.temperature != nil {
			say("Outside Air Temperature", fmt.Sprintf("%g C", degrees))
		}
	}
	from, fromErr := strconv.ParseFloat(parts["dir"], 64)
	knots, knotsErr := strconv.ParseFloat(parts["knots"], 64)
	if fromErr == nil && knotsErr == nil {
		if d.wind = newWind(from, knots); d.wind == nil {
			return decoding{}, false
		}
		say("Wind", fmt.Sprintf("%s degrees at %g knots", parts["dir"], knots))
	}
	say("Fuel On Board", parts["fuel"])
	if _, ok := parts["words"]; ok {
		// Some formats put commas where a line ends, and all of them pad.
		words := strings.FieldsFunc(strings.TrimRight(parts["words"], ", \r\n"), func(r rune) bool { return r == '\r' || r == '\n' })
		if strings.TrimSpace(strings.Join(words, "")) != "" {
			lines = append(append(lines, "Text:"), words...)
		} else if len(lines) == 1 {
			return decoding{}, false
		}
	}
	// What follows a header is shown when someone wrote it to be read.
	if rest := strings.TrimSpace(parts["rest"]); isPlainLanguage(label, rest) {
		lines = append(lines, "Text:", rest)
	}
	d.Text = strings.Join(lines, "\n")
	return d, true
}

// Of a circle, in the 21-bit angles that aircraft use inside.
const angle21 = 180.0 / (1 << 20)

// formPosition reads the position, if the form has one. ok is false for one
// that cannot be.
func formPosition(parts map[string]string) (latitude, longitude float64, given, ok bool) {
	if raw := parts["lat21"]; raw != "" {
		north, err := strconv.Atoi(raw)
		west, err2 := strconv.Atoi(parts["lon21"])
		// The longitude is a sign and 20 bits, printed as if it were a negative
		// number.
		return float64(north) * angle21, -float64(west+1<<20) * angle21, true, err == nil && err2 == nil && north != 0 && west > -1<<20
	}
	if parts["lat"] == "" {
		return 0, 0, false, true
	}
	latitude, latitudeOK := formDegrees(parts["ns"], parts["lat"], parts["latmin"], parts["latsec"])
	longitude, longitudeOK := formDegrees(parts["ew"], parts["lon"], parts["lonmin"], parts["lonsec"])
	return latitude, longitude, true, latitudeOK && longitudeOK
}

// formDegrees reads one coordinate. Minutes of three digits are tenths.
func formDegrees(hemisphere, whole, minutes, seconds string) (float64, bool) {
	if len(minutes) == 3 {
		minutes = minutes[:2] + "." + minutes[2:]
	}
	if seconds != "" {
		s, _ := strconv.ParseFloat(seconds, 64)
		m, _ := strconv.ParseFloat(minutes, 64)
		minutes = strconv.FormatFloat(m+s/60, 'f', -1, 64)
	}
	d := degrees(hemisphere, whole, minutes)
	return d, !math.IsNaN(d)
}

// degrees makes decimal degrees of a hemisphere, degrees and minutes, of which
// there may be none.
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

var runwayForm = regexp.MustCompile(`^(0?[1-9]|[12]\d|3[0-6])[LRC]?$`)
