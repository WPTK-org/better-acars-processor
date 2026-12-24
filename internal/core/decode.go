package core

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// The values of the Translation field. Every message has one.
const (
	// The text reads as it is.
	TranslationPlain = "plain language"
	// A decoder put at least one field of it into words.
	TranslationDone = "translated"
	// Neither.
	TranslationNone = "untranslated"
)

// Characters of a translation, so that one does not crowd out the rest of a
// post.
const TranslatedTextLimit = 1000

// decoding is what a message's content says.
type decoding struct {
	Translation, Text string
	// What kind of report it is, in a few words.
	report                            string
	departure, destination, alternate string
	departureRunway, arrivalRunway    string
	// Times of the flight, as HHMM UTC, by field name.
	times    map[string]string
	position *Position
	// Of the air outside, in degrees Celsius.
	temperature *float64
	wind        *wind
	// kindCPDLC or kindADSC for those, which is what Kind then says.
	kind string
}

// wind is where it blows from, in degrees, and its speed in knots.
type wind struct{ direction, speed float64 }

// Translate works out what a message says. text is as received, with its line
// endings, which the decoders need. from is who sent it and arinc622 what the
// receiving decoder's libacars made of it, if anything.
func Translate(label, text, from, arinc622 string) decoding {
	var result *AirframesResult
	var d decoding
	decoded := false
	if strings.TrimSpace(text) != "" {
		if r, err := decodeAirframes(label, text); err != nil {
			log.Warn(Attention("unable to decode a label %q message: %v", label, err))
		} else {
			inner := r.unwrap(text)
			if correct := airframesCorrections[r.Decoder.Name]; correct != nil {
				correct(inner, &r)
			}
			if strings.HasPrefix(r.Error, "Decoder plugin failed") {
				log.Debug(Aside("a label %q message is not decoded: %s", label, CleanRemoteText(r.Error)))
			}
			result = &r
			d, decoded = airframesDecoding(label, r)
		}
	}
	if ats, ok := ReadATS(from, result, arinc622); ok {
		d.Translation, d.kind, d.report = TranslationDone, ats.Kind, cmp.Or(d.report, ats.Kind)
		// The decoder's own words for an ADS-C report say more, and both
		// readings of a CPDLC message.
		if ats.Kind == KindCPDLC || !decoded {
			d.Text = strings.Join(ats.Lines, "\n")
		}
		if d.position == nil {
			d.position = ats.Position
		}
		return d
	}
	if decoded {
		return d
	}
	if d, ok := ownDecoding(label, text); ok {
		return d
	}
	if strings.TrimSpace(text) == "" {
		return decoding{Translation: TranslationNone}
	}
	if isPlainLanguage(label, text) {
		return decoding{Translation: TranslationPlain}
	}
	return decoding{Translation: TranslationNone}
}

// Dictionary words in a row that make a text read as plain language.
const plainWords = 3

// isPlainLanguage tells whether someone wrote the text to be read. H1 carries
// what aircraft systems send each other, whose reports are full of words, so it
// never counts. Single letters other than A and I are not words here.
func isPlainLanguage(label, text string) bool {
	if label == "H1" {
		return false
	}
	run := 0
	for _, word := range strings.FieldsFunc(text, SplitOnCommonWordSeparators) {
		if _, ok := dictionary()[strings.ToLower(word)]; ok && (len(word) > 1 || word == "A" || word == "I") {
			if run++; run == plainWords {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

// airframesDecoding reports false unless the decoder says it decoded the
// message and returns at least one field.
func airframesDecoding(label string, result AirframesResult) (decoding, bool) {
	if !result.Decoded || result.Decoder.Level == "none" {
		return decoding{}, false
	}
	result.removeImpossible()
	position := airframesPosition(label, result)
	if position == nil {
		result.removePosition()
	}
	adsc, isADSC := result.Raw["adsc"].(map[string]any)
	damaged := isADSC && adsc["crc_ok"] != true
	if damaged {
		result.removeADSC()
	}
	var lines []string
	for _, item := range result.Formatted.Items {
		// A checksum says nothing about the flight.
		if item.Value == nil || item.Value == "" || strings.Contains(item.Type, "checksum") {
			continue
		}
		line := fmt.Sprintf("%s: %v", item.Label, item.Value)
		lines = append(lines, dayAndTime.ReplaceAllString(line, "day $1, $2"))
	}
	if len(lines) == 0 {
		return decoding{}, false
	}
	d := decoding{
		Translation: TranslationDone,
		Text:        strings.Join(append([]string{result.Formatted.Description}, lines...), "\n"),
		report:      reportType(result.Formatted.Description),
		departure:   airportCode(result.Raw["departure_icao"], result.Raw["departure_iata"]),
		destination: airportCode(result.Raw["arrival_icao"], result.Raw["arrival_iata"]),
		alternate:   airportCode(result.Raw["alternate_icao"], result.Raw["alternate_iata"]),
		times:       map[string]string{},
		position:    position,
		temperature: temperature(result.Raw["outside_air_temperature"]),
		wind:        newWind(result.Raw["wind_direction"], result.Raw["wind_speed"]),
	}
	d.departureRunway, _ = result.Raw["departure_runway"].(string)
	d.arrivalRunway, _ = result.Raw["arrival_runway"].(string)
	for name, field := range map[string]string{"eta_time": "ETA", "out_time": "GateOutTime", "off_time": "WheelsOffTime", "on_time": "WheelsOnTime", "in_time": "GateInTime"} {
		if at := clock(result.Raw[name]); at != "" {
			d.times[field] = at
		}
	}
	if damaged {
		d.position, d.temperature, d.wind = nil, nil, nil
	} else if isADSC {
		d.kind = KindADSC
	}
	return d, true
}

func airframesPosition(label string, result AirframesResult) *Position {
	at, _ := result.Raw["position"].(map[string]any)
	latitude, latitudeOK := at["latitude"].(float64)
	longitude, longitudeOK := at["longitude"].(float64)
	if !latitudeOK || !longitudeOK {
		return nil
	}
	source := "label " + label
	if result.Decoder.Name == "adsc" {
		source = KindADSC
	}
	p := NewPosition(latitude, longitude, source)
	if p == nil {
		return nil
	}
	if feet, ok := result.Raw["altitude"].(float64); ok {
		p.AltitudeFeet = new(int(math.Round(feet)))
	}
	if seconds, ok := result.Raw["message_timestamp"].(float64); ok && seconds >= 0 {
		p.ObservedAt = new(int(seconds) % secondsPerDay)
	} else if text, ok := result.Raw["report_time"].(string); ok {
		p.ObservedAt = secondOfDay("150405", text)
	}
	return p
}

// reportType is "" for a description that names no kind of report.
func reportType(description string) string {
	switch description {
	case "Latest New Format", "Airline Defined", "Airline Designated Downlink", "Request", "Response":
		return ""
	}
	if strings.HasPrefix(description, "Unknown") {
		return ""
	}
	return description
}

const secondsPerDay = 24 * 60 * 60

// The decoder's words for a time of which the message gives the day of the month.
var dayAndTime = regexp.MustCompile(`YYYY-MM-0?(\d+)T(\d\d:\d\d)(?::00)?`)

// The line of a message that gives its own date.
var dateLine = regexp.MustCompile(`\nMessage Timestamp: (\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)`)

// clock is a time as HHMM, or "" for none. The decoder gives seconds from
// midnight, with the day of the month as days more, or from 1970.
func clock(v any) string {
	seconds, ok := v.(float64)
	if !ok || seconds < 0 || seconds >= 32*secondsPerDay && seconds < 365*secondsPerDay {
		return ""
	}
	return time.Unix(int64(seconds), 0).UTC().Format("1504")
}

// temperature is nil for one the air outside does not have.
func temperature(v any) *float64 {
	if t, ok := v.(float64); ok && t >= -90 && t <= 60 {
		return &t
	}
	return nil
}

// newWind is nil unless both are given and can be.
func newWind(direction, speed any) *wind {
	from, fromOK := direction.(float64)
	knots, knotsOK := speed.(float64)
	if !fromOK || !knotsOK || from < 0 || from > 360 || knots < 0 || knots > 300 {
		return nil
	}
	return &wind{from, knots}
}

// A flight plan's runway and first waypoints may follow the airport.
var airportCodeForm = regexp.MustCompile(`^([A-Z0-9]{3,4})(?:$|\(|\.\.)`)

// airportCode is the first of codes that looks like an airport's.
func airportCode(codes ...any) string {
	for _, code := range codes {
		s, _ := code.(string)
		if m := airportCodeForm.FindStringSubmatch(s); m != nil {
			return m[1]
		}
	}
	return ""
}

// Characters of a ReportType.
const reportTypeLimit = 80

// Fields a message has only when its content says them.
const (
	fieldReportType      = "ReportType"
	fieldAlternate       = "AlternateAirport"
	fieldDepartureRunway = "DepartureRunway"
	fieldArrivalRunway   = "ArrivalRunway"
	fieldTemperature     = "OutsideAirTemperatureC"
	fieldWindDirection   = "WindDirectionDegrees"
	fieldWindSpeed       = "WindSpeedKnots"
)

// The words up to the end of the last line that gives the aircraft's position.
var positionLine = regexp.MustCompile(`(?s)^.*\nAircraft Position: [^\n]*`)

// AddDecoding adds what the message's content says to its fields. The airports
// and times only fill what the decoder that received the message left empty. A
// position that is not where the aircraft was when the message was received is
// left in the words alone, with its time.
func AddDecoding(m APMessage, d decoding) {
	if d.position.old(GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs") / 1000) {
		at := time.Unix(int64(*d.position.ObservedAt), 0).UTC().Format("15:04")
		d.Text = positionLine.ReplaceAllString(d.Text, "${0}\nTime of This Position: "+at+" UTC")
		d.position = nil
	}
	if line := dateLine.FindStringSubmatch(d.Text); line != nil {
		// The clock of an aircraft that dates a message years away is wrong.
		said, err := time.Parse(time.RFC3339, line[1])
		if received := GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp"); err == nil && received > 0 && said.Sub(time.Unix(received, 0)).Abs() > 366*24*time.Hour {
			d.Text = strings.Replace(d.Text, line[0], "", 1)
		}
	}
	m[ACARSProcessorPrefix+"Translation"] = d.Translation
	m[ACARSProcessorPrefix+"TranslatedText"] = Trunc(TranslatedTextLimit, NormalizeText(d.Text))
	for name, code := range map[string]string{"DepartureAirport": d.departure, "DestinationAirport": d.destination} {
		if code != "" && GetAPMessageCommonFieldAsString(m, name) == "" {
			m[ACARSProcessorPrefix+name] = code
		}
	}
	for name, value := range d.times {
		if GetAPMessageCommonFieldAsString(m, name) == "" {
			m[ACARSProcessorPrefix+name] = value
		}
	}
	addFacts(m, d)
	if d.kind != "" {
		m[ACARSProcessorPrefix+"Kind"] = d.kind
	}
}

// TextFields are the fields that a message's label and text alone give. Some
// decoders need the line endings a message is sent with, which its text no
// longer has.
func TextFields(label, text string) APMessage {
	m := APMessage{}
	AddDecoding(m, Translate(label, strings.ReplaceAll(text, "\n", "\r\n"), "", ""))
	return m
}

// addFacts adds the fields a message has only when its content says them.
func addFacts(m APMessage, d decoding) {
	AddPosition(m, d.position)
	if d.report != "" {
		m[ACARSProcessorPrefix+fieldReportType] = Trunc(reportTypeLimit, NormalizeText(d.report))
	}
	if d.alternate != "" {
		m[ACARSProcessorPrefix+fieldAlternate] = d.alternate
	}
	for name, runway := range map[string]string{fieldDepartureRunway: d.departureRunway, fieldArrivalRunway: d.arrivalRunway} {
		if runwayForm.MatchString(runway) {
			m[ACARSProcessorPrefix+name] = runway
		}
	}
	if d.temperature != nil {
		m[ACARSProcessorPrefix+fieldTemperature] = *d.temperature
	}
	if d.wind != nil {
		m[ACARSProcessorPrefix+fieldWindDirection] = d.wind.direction
		m[ACARSProcessorPrefix+fieldWindSpeed] = d.wind.speed
	}
}

// addExampleFacts adds every such field, for the lists of fields a message can
// have, and those that not every kind of message has from its receiver.
func addExampleFacts(m APMessage) {
	for _, name := range []string{"DepartureAirport", "DestinationAirport", "ETA", "GateOutTime", "WheelsOffTime", "WheelsOnTime", "GateInTime"} {
		if _, ok := m[ACARSProcessorPrefix+name]; !ok {
			m[ACARSProcessorPrefix+name] = ""
		}
	}
	addFacts(m, decoding{report: "Position Report", alternate: "KAAA", departureRunway: "9", arrivalRunway: "27L",
		position: examplePosition, temperature: new(float64), wind: &wind{}})
}
