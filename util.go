package main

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

// ingestedAgo ends the log line about a message with its age, or with nothing
// for a message that carries no time.
func ingestedAgo(m APMessage, now time.Time) string {
	millis := GetAPMessageCommonFieldAsInt64(m, "UnixTimestampMs")
	if millis == 0 {
		millis = GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp") * 1000
	}
	if millis == 0 {
		return ""
	}
	return fmt.Sprintf(" and was ingested %.2f seconds ago", now.Sub(time.UnixMilli(millis)).Seconds())
}

// Characters of a message put in the translation link, which would otherwise be
// too long for anywhere it is posted.
const translateLimit = 1000

// addLinks adds the links made from a message's tail code and text. A link with
// nothing to point at is empty.
func addLinks(m APMessage, tail, text string) {
	var tracking, photos, drama, translate string
	if tail = outboundID(tail); tail != "" {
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

// selectFields removes every field of m that is not in selected. An empty list
// selects everything.
func selectFields(m APMessage, selected []string) {
	if len(selected) == 0 {
		return
	}
	for field := range m {
		// Selecting a list selects each of its items.
		if !slices.Contains(selected, field) && !slices.Contains(selected, listItem.ReplaceAllString(field, "")) {
			delete(m, field)
		}
	}
}

// Matches the end of the key of an item in a list.
var listItem = regexp.MustCompile(`\.\[\d+\]$`)

// fieldNames lists the keys an annotator makes from samples of what it reads,
// each list by its own name.
func fieldNames(annotator string, samples ...any) (names []string) {
	for _, sample := range samples {
		for key := range FormatAsAPMessage(sample, annotator) {
			names = append(names, listItem.ReplaceAllString(key, ""))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}
