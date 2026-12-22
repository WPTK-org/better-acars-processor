package main

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	log "github.com/sirupsen/logrus"
)

// The values of the Translation field. Every message has one.
const (
	// The text reads as it is.
	translationPlain = "plain language"
	// A decoder put at least one field of it into words.
	translationDone = "translated"
	// Neither.
	translationNone = "untranslated"
)

// Characters of a translation, so that one does not crowd out the rest of a
// post.
const translatedTextLimit = 1000

// decoding is what a message's content says.
type decoding struct {
	translation, text      string
	departure, destination string
	// Times of the flight, as HHMM UTC, by field name.
	times    map[string]string
	position *Position
	// kindCPDLC or kindADSC for those, which is what Kind then says.
	kind string
}

// translate works out what a message says. text is as received, with its line
// endings, which the decoders need. from is who sent it and arinc622 what the
// receiving decoder's libacars made of it, if anything.
func translate(label, text, from, arinc622 string) decoding {
	var result *airframesResult
	var d decoding
	decoded := false
	if strings.TrimSpace(text) != "" {
		if r, err := decodeAirframes(label, text); err != nil {
			log.Warn(Attention("unable to decode a label %s message: %v", label, err))
		} else {
			result = &r
			d, decoded = airframesDecoding(label, text, r)
		}
	}
	if ats, ok := readATS(from, result, arinc622); ok {
		d.translation, d.kind = translationDone, ats.kind
		// The decoder's own words for an ADS-C report say more, and both
		// readings of a CPDLC message.
		if ats.kind == kindCPDLC || !decoded {
			d.text = strings.Join(ats.lines, "\n")
		}
		if d.position == nil {
			d.position = ats.position
		}
		return d
	}
	if decoded {
		return d
	}
	if decode := labelDecoders[label]; decode != nil {
		if d, ok := decode(text); ok {
			return d
		}
	}
	if strings.TrimSpace(text) == "" {
		return decoding{translation: translationNone}
	}
	if isPlainLanguage(label, text) {
		return decoding{translation: translationPlain}
	}
	return decoding{translation: translationNone}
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
func airframesDecoding(label, text string, result airframesResult) (decoding, bool) {
	if !result.Decoded || result.Decoder.Level == "none" {
		return decoding{}, false
	}
	var lines []string
	for _, item := range result.Formatted.Items {
		// A checksum says nothing about the flight.
		if item.Value == nil || strings.Contains(item.Type, "checksum") {
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %v", item.Label, item.Value))
	}
	if len(lines) == 0 {
		return decoding{}, false
	}
	d := decoding{
		translation: translationDone,
		text:        strings.Join(append([]string{result.Formatted.Description}, lines...), "\n"),
		departure:   airportCode(result.Raw["departure_icao"], result.Raw["departure_iata"]),
		destination: airportCode(result.Raw["arrival_icao"], result.Raw["arrival_iata"]),
		times:       map[string]string{},
		position:    airframesPosition(label, result),
	}
	for name, field := range map[string]string{"out_time": "GateOutTime", "off_time": "WheelsOffTime", "on_time": "WheelsOnTime", "in_time": "GateInTime"} {
		// Seconds, from midnight or from 1970.
		if seconds, ok := result.Raw[name].(float64); ok {
			d.times[field] = time.Unix(int64(seconds), 0).UTC().Format("1504")
		}
	}
	if label == "80" {
		fixDecimalPosition(&d, text)
	}
	if adsc, ok := result.Raw["adsc"].(map[string]any); ok {
		if adsc["crc_ok"] == true {
			d.kind = kindADSC
		} else {
			// The report is damaged, so where it says is not to be trusted.
			d.position = nil
		}
	}
	return d, true
}

var decimalPositionForm = regexp.MustCompile(`/POS ([NS]) ?(\d{1,2}\.\d{3}) ?([EW]) ?(\d{1,3}\.\d{3})(?:/|\s|$)`)

var positionLine = regexp.MustCompile(`(?m)^Aircraft Position: .*$`)

// fixDecimalPosition reads a label 80 position given in decimal degrees, which
// the Airframes decoder takes for degrees and minutes.
func fixDecimalPosition(d *decoding, text string) {
	m := decimalPositionForm.FindStringSubmatch(text)
	if m == nil || d.position == nil {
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
	if p := newPosition(latitude, longitude, d.position.Source); p != nil {
		p.AltitudeFeet, d.position = d.position.AltitudeFeet, p
		d.text = positionLine.ReplaceAllLiteralString(d.text, fmt.Sprintf("Aircraft Position: %s %s, %s %s", m[2], m[1], m[4], m[3]))
	}
}

func airframesPosition(label string, result airframesResult) *Position {
	at, _ := result.Raw["position"].(map[string]any)
	latitude, latitudeOK := at["latitude"].(float64)
	longitude, longitudeOK := at["longitude"].(float64)
	if !latitudeOK || !longitudeOK {
		return nil
	}
	source := "label " + label
	if result.Decoder.Name == "adsc" {
		source = kindADSC
	}
	p := newPosition(latitude, longitude, source)
	if feet, ok := result.Raw["altitude"].(float64); ok && p != nil {
		p.AltitudeFeet = new(int(math.Round(feet)))
	}
	return p
}

var airportCodeForm = regexp.MustCompile(`^[A-Z0-9]{3,4}$`)

// airportCode is the first of codes that looks like an airport's.
func airportCode(codes ...any) string {
	for _, code := range codes {
		if s, _ := code.(string); airportCodeForm.MatchString(s) {
			return s
		}
	}
	return ""
}

// addDecoding adds what the message's content says to its fields. The airports
// only fill what the decoder that received the message left empty.
func addDecoding(m APMessage, d decoding) {
	m[ACARSProcessorPrefix+"Translation"] = d.translation
	m[ACARSProcessorPrefix+"TranslatedText"] = trunc(translatedTextLimit, normalizeText(d.text))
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
	addPosition(m, d.position)
	if d.kind != "" {
		m[ACARSProcessorPrefix+"Kind"] = d.kind
	}
}
