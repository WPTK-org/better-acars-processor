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
	// What follows, which is shown if someone wrote it to be read.
	restForm = `(?P<rest>(?s:.*))$`

	// Positions: degrees and minutes with a point, or without one as tenths, or
	// decimal degrees.
	minutesForm = `(?P<ns>[NS]) ?(?P<lat>\d\d) ?(?P<latmin>[0-5]\d\.\d+)[, ]? ?(?P<ew>[EW]) ?(?P<lon>\d{3}) ?(?P<lonmin>[0-5]\d\.\d+)`
	tenthsForm  = `(?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d\d)(?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d\d)`
	degreesForm = `(?P<ns>[NS]) *(?P<lat>\d{1,2}\.\d{3}),(?P<ew>[EW]) *(?P<lon>\d{1,3}\.\d{3})`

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

	// Where a flight left, or nothing, and the times of the gate and runway.
	stationForm = `(?:(?P<orig>[A-Z]{3,4})|-{3,4})`
	outForm     = `(?P<out>` + clockForm + `)`
	offForm     = `(?P<off>` + clockForm + `)`
	onForm      = `(?P<on>` + clockForm + `)`
	inForm      = `(?P<in>` + clockForm + `)`

	eurowingsForm = `^(?:\d{11})?(?P<flight>(?:EW|DE)\d{4}),`

	months = `JAN|FEB|MAR|APR|MAY|JUN|JUL|AUG|SEP|OCT|NOV|DEC`
	// At the top of the climb or descent; the time is the estimated arrival.
	commaNamedForm = `\d\d,(?P<flight>[A-Z0-9]+) *,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),\d\d(?:` + months + `)\d\d,` + etaForm + `,`

	// After a report's name: the flight, its airports and the date.
	commaRouteForm = `\d\d(?:-[A-Z]{2})?,(?P<flight>[A-Z0-9]+) *,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),\d\d(?:` + months + `)\d\d`

	// One of the observations of a climb or descent.
	amdarForm = `(?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d\d)(?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d\d)(?P<tens>\d{2,4})(?P<sign>[PM])(?P<temp>\d{3})(?P<dir>[0-2]\d\d|3[0-5]\d|360)(?P<knots>\d{3})G`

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
	form("", "Flight Information", headerForm+restForm),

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
	form("16", "Position Report", `^\d{6}/AUTPOS/LLD (?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d)(?P<latsec>[0-5]\d) (?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d)(?P<lonsec>[0-5]\d)\s(?:(?s:.{0,60})/WND `+windForm+`/)?(?:(?s:.{0,150})/TIM `+timeForm+`)?`),
	form("16 37", "Crew Message", `^FTX\d\d`+namedForm+`(?:[^\r\n]*\r?\n`+minutesForm+line+`--FREETEXT--`+line+`)?`+wordsForm),
	form("99", "Position Report", `^EMR\d\d`+namedForm+tenthsForm),
	form("20", "Flight Information", `^ *\d{7}(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4}) +\d{15}`),
	form("4s", "Landing Data Request", `^CFWTL/(?P<flight>[A-Z0-9]+) */(?P<dest>[A-Z]{3})/`+runwayPart+` */L/`),
	form("5D", "ATIS Request", `^(?P<airport>[A-Z]{4})A\d{3}\s*$`),
	form("5U", "Weather Request", `^[A-Z0-9]{3}WX\d\d`+timeForm+`\d\d`+minutesForm+`\d{10}(?:`+line+`[A-Z0-9]{3}AQ,(?P<airport>[A-Z]{4}(?:,[A-Z]{4}\b)*)\b)?`),
	form("5Z", "Gate Request", `^\d\d(?P<dest>[A-Z]{4}) REQUEST GATE ASSIGNMENT ETA`+etaForm+`\b`),

	form("Q2", "Arrival Estimate", `^ *`+etaForm+` +\d+/DS (?P<dest>[A-Z]{4})\b`),
	form("Q3", "Clock Update", `^`+clockForm+` `+timeForm+`\s*$`),
	// EON is when it expects to be on the ground.
	form("Q7", "Arrival Estimate", `^OS +(?P<airport>[A-Z]{3,4}) +/EON`+etaForm+`\b`),
	// Four digits and N are an arrival time at the end of the line, and a latitude
	// before it.
	form("3B 3E 3F 3J 3S", "Flight Information", `^\d\d`+timeForm+` \d\d(?P<orig>[A-Z]{3}) (?P<dest>[A-Z]{3})(?: +`+etaForm+`N[A-Z]?[ \t]*(?:\r?\n|$)|\s|$)`),
}, fuelForms(), otherForms)

// Formats of airlines elsewhere, and of the link itself.
var otherForms = []labelForm{
	// The gate and the runway: where from, where to, and when.
	form("QA", "Gate Departure", `^`+stationForm+outForm+`\d*\s*$`),
	form("QG", "Return to Gate", `^`+stationForm+outForm+inForm+`\s*$`),
	// The second airport is where it was going or where it came back to.
	form("QT", "Return to Gate", `^`+stationForm+`(?:[A-Z]{4}|-{4})`+outForm+inForm+`(?:\s|/|$)`),

	form("1A", "Gate Departure", eurowingsForm+outForm+`,(?P<orig>[A-Z]{4}),`),
	form("1B", "Takeoff", eurowingsForm+outForm+`,`+offForm+`,(?P<orig>[A-Z]{4}),`+etaForm+`,(?P<dest>[A-Z]{4}),`),
	form("1D", "Arrival", eurowingsForm+onForm+`,`+inForm+`,(?P<dest>[A-Z]{4}),`),

	form("1P", "Position Report", `^`+timeForm+`[0-5]\d,`+degreesForm+`,(?P<feet>\d{4,5}),`),
	form("18", "Position Report", `^`+degreesForm+`,(?P<feet>\d{4,5}),`),
	form("18", "Position Report", `^(?:[A-Z]\d\dA[A-Z0-9]{6})?POX, *(?P<flight>[A-Z0-9]+) *,\d\d[A-Z]{3}\d\d,`+timeForm+`[0-5]\d,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),(?P<lat>[- ]?\d{1,2}\.\d+), *(?P<lon>-?\d{1,3}\.\d+), *(?P<feet>\d{1,5}),`),
	form("11", "Position Report", `^POS\s+CAS *\d+,LAT (?P<ns>[NS]) *(?P<lat>\d{1,2}\.\d{3}),LON (?P<ew>[EW]) *(?P<lon>\d{1,3}\.\d{3}),ALT *(?P<feet>\d{1,5}),FOB *(?P<fuel>\d+),UTC `+timeForm+`[0-5]\d\b`),
	form("19", "Arrival Estimate", `^DEP (?P<orig>[A-Z]{4}),DES (?P<dest>[A-Z]{4}),ETA `+etaForm+`,FOB *(?P<fuel>\d+),`),
	form("20", "Flight Information", `^RST\d\d[A-Z0-9 ]{17}(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})\b`),
	form("23", "Brakes", `^BRAKE/BRAKE (?:SET|RLSD) +`+timeForm+`\s*$`),
	form("2D 2H", "Top of Climb", `^TOC`+commaNamedForm),
	form("2D 2H", "Top of Descent", `^TOD`+commaNamedForm),
	form("", "Flight Information", `^VER/[^\r\n]*\r?\nSCH/(?P<flight>[A-Z0-9]+) */(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4})/(?:[^\r\n]*\r?\nETA/`+etaForm+`\b)?`+restForm),
	form("2D", "Flight Information", `^\s*(?P<flight>[A-Z]{3}[A-Z0-9]+)/\d\d[A-Z]{3}\d\d/[A-Z0-9-]+/(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4})/`),
	form("3V", "Crew Message", `^[A-Z]{3}\d\d,(?P<flight>[A-Z0-9]+) *,(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),\d\d[A-Z]{3}\d\d\s+`+wordsForm),
	form("3C 3G 3I 3K 3M 3U 3W 4Z", "Flight Information", `^[AU]?\d\d`+timeForm+` \d\d(?P<orig>[A-Z]{3}) (?P<dest>[A-Z]{3})(?:\s|$)`+restForm),
	form("3H", "Flight Report", `(?s)^(?P<words>.{0,200}?\bORG - (?P<orig>[A-Z]{4})\s+DEST - (?P<dest>[A-Z]{4})\b.*)$`),
	form("86", "Position Report", `^V\d\dCA\d*/POSWX/(?P<ns>[NS])(?P<lat>\d\d)(?P<latmin>[0-5]\d)(?P<latsec>[0-5]\d)(?P<ew>[EW])(?P<lon>\d{3})(?P<lonmin>[0-5]\d)(?P<lonsec>[0-5]\d)/(?P<level>\d{3})/\d\.\d\d/\d{4}`+line+timeForm+`/[-+ ]?\d+ +\d+/(?P<temp>[-+ ]?\d+)/`+restForm),
	form("A1", "Oceanic Clearance", `^/[A-Z0-9]{7}\.CLX [\d ]+[A-Z]{4} CLRNCE \d+\s+(?P<flight>[A-Z0-9]+) CLRD TO (?P<dest>[A-Z]{4}) VIA (?P<words>(?s:.+))$`),
	form("3N", "Departure Clearance", `^PDC (?P<flight>[A-Z0-9]+)/\d\d (?P<orig>[A-Z]{3})-(?P<dest>[A-Z]{3})`+line+wordsForm),
	form("5U", "Weather Request", `^OS +[A-Z]{3,4} +/WXR?(?P<airport>[A-Z]{4})\b`),
	form("82", "Load Sheet Confirmation", `^[A-Z0-9]+/LSCONF/(?P<flight>[A-Z0-9]+)/(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4})/`),
	form("H1", "Flight Report", `^\d{5},\d{4},B7\d\d-\w{3,4},\d{6},(?P<flight>[A-Z0-9]{2}\d{1,4}),(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),\d{4},\w+`+line+
		`(?P<hour>[01]\d|2[0-3])\.(?P<minute>[0-5]\d)\.\d\d,[A-Z]{2},\d+,(?P<feet>-?\d{1,5}),[\d.]+,[\d.]+,(?P<temp>-?\d+\.\d),-?\d+\.\d,`+minutesForm+`,`),
	form("H2", "Weather Observation", `^02A\d\d`+timeForm+`(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})[NS]\d{5}[EW]\d{12}(?P<observations>(?s:.*))$`),
	form("H2", "Weather Observation", `^[\s\dNSEWPMG/-]*?(?P<observations>[NS]\d\d[0-5]\d\d[EW]\d{3}[0-5]\d{4,6}[PM]\d{9}G(?s:.*))$`),

	// In this one the time after the flight is not when it was sent.
	form("26 27", "Position Report", `^(?:ETA|ALT|POS)\d\d(?P<flight>[A-Z0-9]+) */\d{8}(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})\s+FUEL *(?P<fuel>\d+)\s+TEMP *(?P<temp>-? *\d+|-+)\s+WDIR *\d+\s+WSPD *\d+\s+LAT(?P<ns>[NS]) *(?P<lat>\d{1,2}\.\d{3})\s+LON(?P<ew>[EW]) *(?P<lon>\d{1,3}\.\d{3})\s+ETA *`+etaForm+`\b`),

	form("26 27", "Flight Information", `^(?:ETA|ALT|POS)\d\d(?P<flight>[A-Z0-9]+) */\d{8}(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})\b`),

	// On any label.
	form("", "Flight Information", `^/[A-Z0-9]{2} (?P<title>[^/\r\n]{1,20})/ (?P<orig>[A-Z]{4}) (?P<dest>[A-Z]{4}) \d\d `+timeForm+`[0-5]\d`+restForm),
	form("", "Flight Information", `^[A-Z]{3}\d\d *(?P<flight>[A-Z0-9]{3,7}) */\d{4}`+timeForm+`(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})(?:\b|[A-Z]\d)`+restForm),
	form("", "Flight Information", `^(?P<flight>[A-Z]{2}\d{4})/\d{4}`+timeForm+`(?P<orig>[A-Z]{4})(?P<dest>[A-Z]{4})\b`+restForm),
	form("", "Weather Request", `^WXR`+commaRouteForm+line+wordsForm),
	form("", "Flight Information", `^[A-Z]{3}`+commaRouteForm+`\b`+restForm),
	form("", "Flight Information", `^(?P<orig>[A-Z]{4}),(?P<dest>[A-Z]{4}),\d\d(?:`+months+`)\d\d,`+restForm),
	form("", "Flight Information", `^/(?P<flight>[A-Z]{2}\d{4})/[A-Z]{3}\d\d/\d{6}/(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4})/`+restForm),
	form("", "Position Report", `^ *(?P<flight>[A-Z0-9]{4,7}) POSRPT +\d{4}/\d\d(?:/\d\d)? +(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4}) [^\r\n]*\r?\n/POS `+tenthsForm+`(?:/ALT (?P<level>\d{3})\b|[/\s]|$)`+restForm),
	form("", "Flight Information", `^ *[A-Z0-9]{2,5} [A-Z]{3,6} +\d{4}/\d\d(?:/\d\d)? +(?P<orig>[A-Z]{4})/(?P<dest>[A-Z]{4}) \.[A-Z0-9-]+`+restForm),
	form("", "Takeoff", `^DA (?P<orig>[A-Z]{4})/DS (?P<dest>[A-Z]{4})/OFF `+offForm+`/(?:(?s:.{0,120}?)OUT `+outForm+`/ETA `+etaForm+`\b)?`+restForm),
	form("", "Flight Information", `^(?:FI (?P<flight>[A-Z0-9]+))?/?DA (?P<orig>[A-Z]{4})/DS (?P<dest>[A-Z]{4})\b(?:/OT `+outForm+`\b)?(?:/OF `+offForm+`\b)?(?:/FB (?P<fuel>\d+)(?:/ETA `+etaForm+`\b|[/\s]|$))?`+restForm),
	form("", "Weather Report", `(?s)^(?P<words>.{0,200}?\b(?:METAR|SPECI|TAF)(?: AMD| COR)?\s+[A-Z]{4} \d{6}Z\s.*)$`),
}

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

// Beyond what an altimeter shows in any aircraft with ACARS.
const (
	minAltitudeFeet = -2000
	maxAltitudeFeet = 60000
)

func possibleAltitude(feet float64) bool {
	return feet >= minAltitudeFeet && feet <= maxAltitudeFeet
}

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
	say("Report", parts["title"])
	say("Flight", parts["flight"])
	say("Origin", d.departure)
	say("Destination", d.destination)
	say("Destination Runway", d.arrivalRunway)
	say("Airport", strings.ReplaceAll(parts["airport"], ",", ", "))
	say("Waypoint", parts["waypoint"])
	if parts["hour"] != "" {
		parts["time"] = parts["hour"] + parts["minute"]
	}
	say("Time", clock(parts["time"]))
	for _, t := range [][3]string{{"out", "GateOutTime", "Out of the Gate"}, {"off", "WheelsOffTime", "Off the Runway"}, {"on", "WheelsOnTime", "On the Runway"}, {"in", "GateInTime", "In to the Gate"}} {
		if at := parts[t[0]]; at != "" {
			d.times[t[1]] = at
			say(t[2], clock(at))
		}
	}
	if eta := parts["eta"]; eta != "" {
		d.times["ETA"] = eta
		say("Estimated Time of Arrival", clock(eta))
	}

	latitude, longitude, given, ok := formPosition(parts)
	if given {
		if d.position = NewPosition(latitude, longitude, "label "+label); !ok || d.position == nil {
			return decoding{}, false
		}
		d.position.ObservedAt = secondOfDay("1504", parts["time"])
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
		if !possibleAltitude(float64(altitude)) {
			return decoding{}, false
		}
		if d.position != nil {
			d.position.AltitudeFeet = &altitude
		}
	}
	if thousands, _ := strconv.Atoi(parts["thousands"]); thousands != 0 {
		if !possibleAltitude(float64(thousands) * 1000) {
			return decoding{}, false
		}
		say("Altitude", fmt.Sprintf("about %d,000 feet", thousands))
	}
	if degrees, err := strconv.ParseFloat(strings.ReplaceAll(parts["temp"], " ", ""), 64); err == nil {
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
	if rest := strings.TrimSpace(parts["rest"]); isPlainLanguage(label, rest) {
		lines = append(lines, "Text:", rest)
	}
	observed := false
	for _, o := range amdarRow.FindAllStringSubmatch(parts["observations"], maxObservations) {
		row := map[string]string{}
		for i, name := range amdarRow.SubexpNames() {
			row[name] = o[i]
		}
		row["sign"] = map[string]string{"M": "-"}[row["sign"]]
		latitude, longitude, _, ok := formPosition(row)
		tenths, _ := strconv.ParseFloat(row["sign"]+row["temp"], 64)
		from, _ := strconv.ParseFloat(row["dir"], 64)
		knots, _ := strconv.ParseFloat(row["knots"], 64)
		tens, _ := strconv.Atoi(row["tens"])
		if !ok || NewPosition(latitude, longitude, "") == nil || temperature(tenths/10) == nil || newWind(from, knots) == nil || tens*10 > maxAltitudeFeet {
			continue
		}
		observed = true
		lines = append(lines, fmt.Sprintf("Observation: %s, %d feet, %.1f C, wind %s degrees at %g knots",
			positionText(latitude, longitude), tens*10, tenths/10, row["dir"], knots))
	}
	if _, ok := parts["observations"]; ok && !observed && len(lines) == 1 {
		return decoding{}, false
	}
	d.Text = strings.Join(lines, "\n")
	return d, true
}

var amdarRow = regexp.MustCompile(amdarForm)

// More than a message holds.
const maxObservations = 40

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
