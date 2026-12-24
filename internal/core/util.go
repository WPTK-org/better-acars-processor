package core

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type RetriableError struct {
	Err        error
	RetryAfter time.Duration
}

// Error returns error message and a Retry-After duration.
func (e *RetriableError) Error() string {
	return fmt.Sprintf("%s (retry after %v)", e.Err.Error(), e.RetryAfter)
}

func SanitizeJSONString(s string) string {
	replacer := strings.NewReplacer(
		"“", "\"",
		"”", "\"",
		"‘", "'",
		"’", "'",
	)
	return replacer.Replace(s)
}

// HostPort joins a configured host and port for dialling. An IPv6 host may be
// written with or without brackets.
func HostPort(host string, port int) string {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// Returns just the last 20 characters with whitespace characters removed
// from both ends.
func Last20Characters(s string) string {
	// Remove newlines and trim leading spaces
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= 20 {
		return s
	}
	return string(r[len(r)-20:])
}

// IngestedAgo ends the log line about a message with its age, or with nothing
// for a message that carries no time.
func IngestedAgo(m APMessage, now time.Time) string {
	millis := GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs")
	if millis == 0 {
		millis = GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp") * 1000
	}
	if millis == 0 {
		return ""
	}
	age := now.Sub(time.UnixMilli(millis)).Seconds()
	if age <= -0.005 {
		// The receiver's clock and this one differ, by at least this much.
		return fmt.Sprintf(" and was ingested 0.00 seconds ago (its time is %.2f seconds ahead of this clock)", -age)
	}
	return fmt.Sprintf(" and was ingested %.2f seconds ago", max(age, 0))
}

// Characters of a message put in the translation link, which would otherwise be
// too long for anywhere it is posted.
const translateLimit = 1000

// addLinks adds the links made from a message's tail code and text. A link with
// nothing to point at is empty.
func addLinks(m APMessage, tail, text string) {
	var tracking, photos, drama, translate string
	if tail = OutboundID(tail); tail != "" {
		escaped := url.PathEscape(tail)
		tracking = FlightAwareRoot + escaped
		photos = FlightAwarePhotos + escaped
		drama = fmt.Sprintf(ACARSDramaTailNumberLink, escaped)
	}
	if strings.TrimSpace(text) != "" {
		if r := []rune(text); len(r) > translateLimit {
			text = string(r[:translateLimit])
		}
		translate = fmt.Sprintf(GoogleTranslateLink, url.QueryEscape(text))
	}
	m[ACARSProcessorPrefix+"TrackingLink"] = tracking
	m[ACARSProcessorPrefix+"PhotosLink"] = photos
	m[ACARSProcessorPrefix+"ACARSDramaTailNumberLink"] = drama
	m[ACARSProcessorPrefix+"TranslateLink"] = translate
}

// The field that credits Airframes, by the name of its annotator.
const airframesCreditKey = "AirframesAnnotator.Credit"

// SelectFields removes every field of m that is not in selected. An empty list
// selects everything.
func SelectFields(m APMessage, selected []string) {
	if len(selected) == 0 {
		return
	}
	creditKey := airframesCreditKey
	credit, credited := m[creditKey]
	// Deferred, so that it sees what is left.
	defer func() {
		prefix := strings.TrimSuffix(creditKey, "Credit")
		for field := range m {
			// Airframes asks to be credited wherever its data is.
			if credited && strings.HasPrefix(field, prefix) {
				m[creditKey] = credit
				return
			}
		}
	}()
	for field := range m {
		// Selecting a list selects each of its items, and selecting an old name
		// selects the field that replaced it.
		old, renamed := RenamedFields[field]
		if !slices.Contains(selected, field) && !slices.Contains(selected, ListItem.ReplaceAllString(field, "")) &&
			(!renamed || !slices.Contains(selected, old)) {
			delete(m, field)
		}
	}
}

// Matches the end of the key of an item in a list.
var ListItem = regexp.MustCompile(`\.\[\d+\]$`)

// FieldNames lists the keys an annotator makes from samples of what it reads,
// each list by its own name.
func FieldNames(annotator string, samples ...any) (names []string) {
	for _, sample := range samples {
		for key := range FormatAsAPMessage(sample, annotator) {
			names = append(names, ListItem.ReplaceAllString(key, ""))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// OldNamesUntil is the release that takes out the old names of settings and fields.
const OldNamesUntil = "4.0"

// RenamedFields maps a field to the name it had before. Messages carry both, until
// OldNamesUntil, so that templates and SelectedFields naming the old one work.
var RenamedFields = map[string]string{
	ACARSProcessorPrefix + "SignalLeveldB":                      ACARSProcessorPrefix + "SignalLeveldBm",
	"Tar1090Annotator.Callsign":                                 "Tar1090Annotator.AircraftTailCode",
	"Tar1090Annotator.GroundSpeedKnots":                         "Tar1090Annotator.GsFIXME",
	"Tar1090Annotator.NavigationIntegrityCategory":              "Tar1090Annotator.NICFIXME",
	"Tar1090Annotator.RadiusOfContainment":                      "Tar1090Annotator.RCFIXME",
	"ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettingHPa": "ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettinghPa",
	"ADSBExchangeAnnotator.Aircraft.[0].NavAltitudeMCP":         "ADSBExchangeAnnotator.Aircraft.[0].NacAltitudeMCP",
	"ADSBExchangeAnnotator.Aircraft.[0].RSSISignalPowerdB":      "ADSBExchangeAnnotator.Aircraft.[0].RSSISignalPowerdBm",
	"ADSBProvidersAnnotator.RSSISignalPowerdB":                  "ADSBProvidersAnnotator.RSSISignalPowerdBm",
	"Tar1090Annotator.RSSISignalPowerdB":                        "Tar1090Annotator.RSSISignalPowerdBm",
}

// AddOldNames adds each renamed field of m under its old name too.
func AddOldNames(m APMessage) {
	for name, old := range RenamedFields {
		if value, ok := m[name]; ok {
			m[old] = value
		}
	}
}

// WithoutOldNames removes the old names, which are not offered for new use.
func WithoutOldNames(m APMessage) APMessage {
	for _, old := range RenamedFields {
		delete(m, old)
	}
	return m
}
