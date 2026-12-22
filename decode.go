package main

import (
	"fmt"
	"regexp"
	"strings"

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
}

// translate works out what a message says. text is as received, with its line
// endings, which the decoders need.
func translate(label, text string) decoding {
	if strings.TrimSpace(text) == "" {
		return decoding{translation: translationNone}
	}
	if d, ok := translateAirframes(label, text); ok {
		return d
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

// translateAirframes reports false unless the decoder says it decoded the
// message and returns at least one field.
func translateAirframes(label, text string) (decoding, bool) {
	result, err := decodeAirframes(label, text)
	if err != nil {
		log.Warn(Attention("unable to decode a label %s message: %v", label, err))
		return decoding{}, false
	}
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
	return decoding{
		translation: translationDone,
		text:        strings.Join(append([]string{result.Formatted.Description}, lines...), "\n"),
		departure:   airportCode(result.Raw["departure_icao"], result.Raw["departure_iata"]),
		destination: airportCode(result.Raw["arrival_icao"], result.Raw["arrival_iata"]),
	}, true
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
}
