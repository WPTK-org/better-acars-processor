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
		// Selecting a list selects each of its items, and selecting an old name
		// selects the field that replaced it.
		old, renamed := renamedFields[field]
		if !slices.Contains(selected, field) && !slices.Contains(selected, listItem.ReplaceAllString(field, "")) &&
			(!renamed || !slices.Contains(selected, old)) {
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

// renamedFields maps a field to the name it had before. Messages carry both, for
// one release, so that templates and SelectedFields naming the old one work.
var renamedFields = map[string]string{
	ACARSProcessorPrefix + "SignalLeveldB":                      ACARSProcessorPrefix + "SignalLeveldBm",
	"Tar1090Annotator.GroundSpeedKnots":                         "Tar1090Annotator.GsFIXME",
	"Tar1090Annotator.NavigationIntegrityCategory":              "Tar1090Annotator.NICFIXME",
	"Tar1090Annotator.RadiusOfContainment":                      "Tar1090Annotator.RCFIXME",
	"ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettingHPa": "ADSBExchangeAnnotator.Aircraft.[0].NavAltimeterSettinghPa",
}

// addOldNames adds each renamed field of m under its old name too.
func addOldNames(m APMessage) {
	for name, old := range renamedFields {
		if value, ok := m[name]; ok {
			m[old] = value
		}
	}
}

// withoutOldNames removes the old names, which are not offered for new use.
func withoutOldNames(m APMessage) APMessage {
	for _, old := range renamedFields {
		delete(m, old)
	}
	return m
}

// knownFields lists every field a message can have, under its current name.
func knownFields() []string {
	names := slices.Concat(
		ACARSConnectionConfig{}.GetDefaultFields(),
		VDLM2ConnectionConfig{}.GetDefaultFields(),
		Tar1090Annotator{}.GetDefaultFields(),
		ADSBExchangeAnnotator{}.GetDefaultFields(),
	)
	slices.Sort(names)
	return slices.Compact(names)
}

// sampleMessage has every known field, each with a value of its type.
func sampleMessage() APMessage {
	m := MergeAPMessages(ACARSMessage{}.allFields(), VDLM2Message{}.allFields())
	tar1090, adsb := Tar1090Annotator{}, ADSBExchangeAnnotator{}
	for _, sample := range tar1090.samples() {
		MergeAPMessages(m, FormatAsAPMessage(sample, tar1090.Name()))
	}
	for _, sample := range adsb.samples() {
		MergeAPMessages(m, FormatAsAPMessage(sample, adsb.Name()))
	}
	// A list is also known by its own name.
	for _, name := range knownFields() {
		if _, ok := m[name]; !ok {
			m[name] = ""
		}
	}
	addOldNames(m)
	return m
}

// unknownFieldWarnings reports the field names in c that no message can have,
// which are otherwise silently without effect.
func unknownFieldWarnings(c Config) (warnings []string) {
	known := map[string]bool{}
	for _, name := range knownFields() {
		known[name] = true
	}
	for name, old := range renamedFields {
		known[old] = known[name]
	}
	check := func(where string, names ...string) {
		for _, name := range names {
			if name != "" && !known[name] && !known[listItem.ReplaceAllString(name, "")] {
				warnings = append(warnings, fmt.Sprintf("%s: there is no field %q", where, name))
			}
		}
	}
	hub := c.ACARSProcessorSettings.ACARSHub
	check("ACARSHub.ACARS.SelectedFields", hub.ACARS.SelectedFields...)
	check("ACARSHub.VDLM2.SelectedFields", hub.VDLM2.SelectedFields...)
	for i, step := range c.Steps {
		at := fmt.Sprintf("step %d: ", i+1)
		check(at+"Filter.SelectedFields", step.Filter.SelectedFields...)
		check(at+"Tar1090.SelectedFields", step.Annotate.Tar1090.SelectedFields...)
		check(at+"ADSB.SelectedFields", step.Annotate.ADSB.SelectedFields...)
		check(at+"Discord.EmbedColorFacetFields", step.Send.Discord.EmbedColorFacetFields...)
		check(at+"Discord.EmbedColorGradientField", step.Send.Discord.EmbedColorGradientField)
		discord, webhook, mastodon := step.Send.Discord, step.Send.Webhook, step.Send.Mastodon
		check(at+"Discord: MessageGoTemplate", templateFields(discord.Name(), discord.MessageGoTemplate)...)
		check(at+"Webhook: PayloadGoTemplate", templateFields(webhook.Name(), webhook.PayloadGoTemplate)...)
		check(at+"Mastodon: PostGoTemplate", templateFields(mastodon.Name(), mastodon.PostGoTemplate)...)
	}
	return warnings
}
