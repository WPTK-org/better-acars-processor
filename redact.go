package main

import (
	"cmp"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// RedactStep takes out of a message what could name a person or an aircraft.
// Only a short list of fields is left, so everything else is gone, whatever
// added it: the source, an annotator or a decoder. It applies to what this and
// later steps send.
type RedactStep struct {
	// Redact messages that pass this step's filters, after its annotators. A public receiver in this or a later step then needs no AllowUnredactedPublic, unless a later step annotates again.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"true"`
	// What happens to the tail code, flight number and ICAO address: remove (the default), or hash, which puts the same made-up value for the same aircraft.
	Identifiers string `json:",omitempty" jsonschema:"default=remove,enum=remove,enum=hash" default:"remove"`
	// Secret for hash, at least 16 characters, so that the values cannot be worked out from the list of aircraft. May be file:PATH.
	Salt string `json:",omitempty"`
	// What happens to the message text: mask (the default) hides what looks personal, remove drops it all. Masking is a best effort and does not find every name.
	Text string `json:",omitempty" jsonschema:"default=mask,enum=mask,enum=remove" default:"mask"`
	// Regular expressions of your own to mask in the text.
	Patterns []string `json:",omitempty"`
}

const (
	redacted = "[redacted]"
	// Shortest Salt taken.
	saltLength = 16
)

func (r RedactStep) Name() string { return reflect.TypeOf(r).Name() }

func (r RedactStep) Configured() bool { return r.Enabled }

func (r RedactStep) info() moduleInfo {
	info := moduleInfo{block: "Redact", required: []string{"Enabled"}}
	fail := func(format string, args ...any) {
		info.problems = append(info.problems, fmt.Errorf("Redact: "+format, args...))
	}
	// Someone who set these expects redaction.
	if !r.Enabled && !reflect.ValueOf(r).IsZero() {
		fail("it has settings but Enabled is not set")
	}
	if r.Identifiers != "" && r.Identifiers != "remove" && r.Identifiers != "hash" {
		fail("Identifiers %q is not remove or hash", r.Identifiers)
	}
	if r.Text != "" && r.Text != "mask" && r.Text != "remove" {
		fail("Text %q is not mask or remove", r.Text)
	}
	if r.Identifiers == "hash" && len(r.Salt) < saltLength {
		fail("hash needs a Salt of at least %d characters", saltLength)
	}
	return info
}

func (r *RedactStep) secrets() []secretSetting { return []secretSetting{{"Salt", &r.Salt}} }

// The only fields a redacted message keeps as they are: none of them can hold
// anything from the text or name the aircraft. A value of another type than the
// program makes is dropped.
func safeFields(m APMessage) APMessage {
	out := APMessage{}
	for _, name := range []string{"UnixTimestamp", "UnixTimestampMs", "FrequencyMHz", "FrequencyHz"} {
		switch v := m[ACARSProcessorPrefix+name].(type) {
		case int, int64, float64:
			out[ACARSProcessorPrefix+name] = v
		}
	}
	// Short values the program sets, or a label.
	for name, most := range map[string]int{"Label": 2, "From": 8, "Kind": 5, "ReceivedAtISO8601": 35, "LabelDescription": 80} {
		if v, ok := m[ACARSProcessorPrefix+name].(string); ok && len(v) <= most {
			out[ACARSProcessorPrefix+name] = v
		}
	}
	return out
}

// The fields that name the aircraft, which hash puts a made-up value in.
var identifierFields = []string{"TailCode", "FlightNumber", "ICAO"}

// Fields a redacted message has even when empty, so that templates naming them
// print nothing.
var emptiedFields = []string{"TailCode", "FlightNumber", "ICAO", "MessageText", "TrackingLink", "PhotosLink",
	"ACARSDramaTailNumberLink", "TranslateLink", "ThumbnailLink", "ImageLink"}

// apply returns the redacted copy of m. known is what else names the aircraft,
// for when m no longer has the fields.
func (r RedactStep) apply(m APMessage, known ...identity) APMessage {
	out := safeFields(m)
	for _, name := range emptiedFields {
		out[ACARSProcessorPrefix+name] = ""
	}
	tail := GetAPMessageCommonFieldAsString(m, "TailCode")
	flight := GetAPMessageCommonFieldAsString(m, "FlightNumber")
	icao := GetAPMessageCommonFieldAsString(m, "ICAO")
	if r.Identifiers == "hash" {
		for name, value := range map[string]string{
			"TailCode": NormalizeAircraftRegistration(tail), "FlightNumber": upperTrimmed(flight), "ICAO": icaoAddress(icao),
		} {
			if value != "" {
				out[ACARSProcessorPrefix+name] = r.hash(name, value)
			}
		}
	}
	if r.Text != "remove" {
		out[ACARSProcessorPrefix+"MessageText"] = r.redactText(
			GetAPMessageCommonFieldAsString(m, "MessageText"), ownFinders(append(identities(m), known...)))
	}
	return out
}

func (r RedactStep) hash(kind, value string) string {
	mac := hmac.New(sha256.New, []byte(r.Salt))
	mac.Write([]byte(kind + "\x00" + value))
	return hex.EncodeToString(mac.Sum(nil)[:6])
}

// A flight number or callsign: an airline's code, then the number and perhaps
// letters.
var flightParts = regexp.MustCompile(`^([A-Z]{3}|[A-Z][A-Z0-9]|[0-9][A-Z])0*([0-9]{1,4}[A-Z]{0,2})$`)

// What may break a flight number or tail code in two: a hyphen, a period, a
// space, a tab or the end of a line, with spaces around it.
const gap = `(?:[ \t]*\r?\n[ \t]*|[-.\s])?`

// spaced matches the characters of s with any such gaps between them.
func spaced(s string) string {
	var parts []string
	for _, c := range s {
		parts = append(parts, regexp.QuoteMeta(string(c)))
	}
	return strings.Join(parts, gap)
}

// finder finds one thing to hide.
type finder func(text string) []span

func matching(pattern string) finder {
	exp := regexp.MustCompile(`(?i)` + pattern)
	return func(text string) []span { return find(text, exp) }
}

var numberAndLetters = regexp.MustCompile(`([0-9]+)([A-Za-z]*)`)

// numberRun finds number where no digit is next to it, however many zeros pad
// it: its digits alone, or with the letters it ends in.
func numberRun(number string) finder {
	return func(text string) (spans []span) {
		for _, at := range numberAndLetters.FindAllStringSubmatchIndex(text, -1) {
			digits := strings.TrimLeft(text[at[2]:at[3]], "0")
			switch {
			case digits == number:
				spans = append(spans, span{at[2], at[3]})
			case strings.EqualFold(digits+text[at[4]:at[5]], number):
				spans = append(spans, span{at[0], at[1]})
			}
		}
		return spans
	}
}

// identifierFinders finds the message's own tail code, flight number and
// address however they are written in the text.
func identifierFinders(tail, flight, icao string) (finders []finder) {
	if t := NormalizeAircraftRegistration(tail); len(t) >= 3 {
		finders = append(finders, matching(spaced(t)))
	}
	if i := icaoAddress(icao); i != "" {
		finders = append(finders, matching(i))
	}
	f := upperTrimmed(flight)
	if len(f) >= 3 {
		finders = append(finders, matching(regexp.QuoteMeta(f)))
	}
	if parts := flightParts.FindStringSubmatch(f); parts != nil {
		finders = append(finders, matching(`(?P<hide>`+regexp.QuoteMeta(parts[1])+gap+`0*`+parts[2]+`)(?:[^0-9]|$)`))
		// A short number on its own is too likely to be something else.
		if len(parts[2]) >= 3 {
			finders = append(finders, numberRun(parts[2]))
		}
	}
	return finders
}

// identities is what the fields of m, the annotators' included, say names this
// aircraft and flight.
func identities(m APMessage) (found []identity) {
	for key, value := range m {
		s, _ := value.(string)
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		named := func(names ...string) bool {
			return slices.ContainsFunc(names, func(name string) bool { return hasFieldName(key, name) })
		}
		switch {
		case named("TailCode", "AircraftTailCode", "Registration"):
			found = append(found, identity{tail: s})
		case named("FlightNumber", "FlightNumberICAO", "FlightNumberIATA", "Callsign", "CallsignICAO", "CallsignIATA"):
			found = append(found, identity{flight: s})
		case named("ICAO", "AircraftHexCode", "HexCode", "ModeS"):
			found = append(found, identity{icao: s})
		}
	}
	return found
}

// The key under which the pipeline gives annotators the place to note what
// they found about the aircraft. It is there only while they run.
const seenKey = "\x00identities"

// selectAnnotated selects among the fields an annotator added to m, after
// noting what they say names the aircraft: redaction has to know that even if
// it is not selected.
func selectAnnotated(m, added APMessage, selected []string) {
	if seen, ok := m[seenKey].(*[]identity); ok {
		*seen = append(*seen, identities(added)...)
	}
	selectFields(added, selected)
}

// otherForms is the flight number with each other code its airline has, so that
// UA23 is also found as UAL23.
func otherForms(s *store, flight string) (forms []identity) {
	parts := flightParts.FindStringSubmatch(upperTrimmed(flight))
	if parts == nil {
		return nil
	}
	data := keep(s, airlineKey{}, loadAirlines)
	if len(parts[1]) == 3 {
		if iata := data.byICAO[parts[1]].iata; iata != "" {
			forms = append(forms, identity{flight: iata + parts[2]})
		}
		return forms
	}
	for _, a := range data.byIATA[parts[1]] {
		forms = append(forms, identity{flight: a.icao + parts[2]})
	}
	if icao, ok := preferredAirline(parts[1]); ok {
		forms = append(forms, identity{flight: icao + parts[2]})
	}
	return forms
}

func ownFinders(known []identity) (finders []finder) {
	for _, id := range known {
		finders = append(finders, identifierFinders(id.tail, id.flight, id.icao)...)
	}
	return finders
}

// masks compiles patterns that ignore case. Of one with a group named hide,
// only that group is hidden.
func masks(patterns ...string) (out []*regexp.Regexp) {
	for _, p := range patterns {
		out = append(out, regexp.MustCompile(`(?i)`+p))
	}
	return out
}

// What is hidden in every text. These lean to hiding too much.
var textMasks = masks(
	// Addresses of mail and web.
	`[a-z0-9._%+-]+(@|\(a\))[a-z0-9.-]+\.[a-z]{2,}`,
	`(https?://|www\.)\S+`,
	// Positions.
	`[NS] ?[0-9]{2}[0-9. ]{0,8}[,/ ]{0,3}[EW] ?[0-9]{2,3}[0-9]*(\.[0-9]+)?`,
	// Hemisphere last: 40.71N 74.01W, 4030.5N/07345.2W, 40N074W.
	`\b[0-9]{1,6}(\.[0-9]+)? ?[NS][ ,/-]{0,3}[0-9]{1,7}(\.[0-9]+)? ?[EW]\b`,
	// After LAT or LON, degrees and perhaps minutes.
	`\b(LAT|LON|LONG)\b[ :]*(?P<hide>[+-]?[NSEW]? ?[0-9]{1,3}(\.[0-9]+)?( [0-9]{1,2}(\.[0-9]+)?)?( ?[NSEW]\b)?)`,
	`[+-]?[0-9]{1,2}\.[0-9]{3,}[,/ ]{1,3}[+-]?[0-9]{1,3}\.[0-9]{3,}`,
	// Telephone numbers, and any run of 5 or more digits.
	`\+?\(?[0-9]{3}\)?[-. ][0-9]{3}[-. ][0-9]{4}`,
	`\+[0-9][0-9 ().-]{7,}[0-9]`,
	`[0-9]{5,}`,
	// Registrations: the United States, those with a hyphen, Japan and Korea.
	`\bN[1-9][0-9]{0,4}[A-HJ-NP-Z]{0,2}\b`,
	`\b([A-Z]-[A-Z]{4}|[A-Z]{2}-[A-Z]{3}|[0-9][A-Z]-[A-Z]{3}|[A-Z][0-9]-[A-Z]{3,4}|JA[0-9]{3}[0-9A-Z]|HL[0-9]{4})\b`,
	// China, Colombia, Russia, Uzbekistan and Venezuela, and Canada with or
	// without its hyphen.
	`\b(B-[A-Z]{3}|B-[0-9]{4,5}[A-Z]?|HK-[0-9]{4}|RA-[0-9]{5}|UK-[0-9]{5}|YV[0-9]{4}|C[FG][A-Z]{3})\b`,
	// SURNAME/FIRSTNAME. A name after a title is found by titledNames.
	`\b[A-Z][A-Z'-]+/[A-Z][A-Z'-]+\b`,
	// A flight number without its airline.
	`\b(FLT|FLIGHT|FN)\b[ :#.]*(?P<hide>[0-9]{1,4})\b`,
	// Seats, booking references and staff numbers.
	`\b(SEAT|ROW)S?[ :#]*(?P<hide>[0-9]{1,3} ?[A-L]?)\b`,
	`\b[0-9]{1,2}[A-HJK]\b`,
	`\b(PNR|RECLOC|RECORD LOCATOR|LOCATOR|BOOKING|CONF)\b[ :#]*(?P<hide>[A-Z0-9]{5,8})\b`,
	`\b(EMP|EMPLOYEE|ID|FILE|CREW)\b[ :#]*(NO|NR|NUM)?[ :#.]*(?P<hide>[0-9]{3,})`,
)

// A title that usually precedes a name, and the title with the name after it.
// Initials may come before the surname, and the name may be on the next line.
// PAX at the end of a line is mostly a count, so its name has to be on it.
var (
	nameTitle  = regexp.MustCompile(`(?i)\b(CAPT|CAPTAIN|CPT|CA|FO|F/O|FA|PURSER|MR|MRS|MS|DR|NAME|PAX|PASSENGER)\b`)
	titledName = regexp.MustCompile(`(?i)^((CAPT|CAPTAIN|CPT|CA|FO|F/O|FA|PURSER|MR|MRS|MS|DR|NAME)\b[\s.:/-]+|(PAX|PASSENGER)\b[ \t.:/-]+)(?P<hide>([A-Z]\b\.?\s*){0,3}[A-Z][A-Z'-]+([ ,/]+([A-Z]\b\.?[ \t]*){0,2}[A-Z][A-Z'-]+)?)`)
)

// titledNames finds the names that follow titles. It looks from each title, so
// that one taken for part of the name before it still has its own name found.
func titledNames(text string) (spans []span) {
	group := titledName.SubexpIndex("hide")
	for _, title := range nameTitle.FindAllStringIndex(text, -1) {
		from := title[0]
		if at := titledName.FindStringSubmatchIndex(text[from:]); at != nil {
			spans = append(spans, span{from + at[2*group], from + at[2*group+1]})
		}
	}
	return spans
}

// An altitude, which looks like a flight number.
var flightLevel = regexp.MustCompile(`(?i)^FL[0-9]{2,3}$`)

// A flight number of another flight.
var otherFlight = regexp.MustCompile(`(?i)\b(([A-Z]{2,3}|[A-Z][0-9]|[0-9][A-Z])[0-9]{2,4}|[A-Z]{3}-[0-9]{3,4}|[A-Z]{3}[0-9]{1,3}[A-Z]{1,2})\b`)

// span is a part of the text to hide.
type span struct{ start, end int }

// find is what exp finds in text, or only its group named hide.
func find(text string, exp *regexp.Regexp) (spans []span) {
	group := max(exp.SubexpIndex("hide"), 0)
	for _, at := range exp.FindAllStringSubmatchIndex(text, -1) {
		if start, end := at[2*group], at[2*group+1]; start >= 0 && start < end {
			spans = append(spans, span{start, end})
		}
	}
	return spans
}

var suffixedCallsign = regexp.MustCompile(`(?i)^([A-Z]{3})[0-9]{1,3}[A-Z]{1,2}$`)

var builtinAirlines = sync.OnceValue(loadAirlines)

func knownAirline(icao string) bool {
	_, known := builtinAirlines().byICAO[strings.ToUpper(icao)]
	return known
}

// hide replaces the spans of text, taking those that overlap or touch as one.
func hide(text string, spans []span) string {
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	var out strings.Builder
	var done int
	for i := 0; i < len(spans); {
		start, end := spans[i].start, spans[i].end
		for i++; i < len(spans) && spans[i].start <= end; i++ {
			end = max(end, spans[i].end)
		}
		out.WriteString(text[done:start])
		out.WriteString(redacted)
		done = end
	}
	out.WriteString(text[done:])
	return out.String()
}

// redactText hides what looks personal in text. A text with medical words is
// hidden whole. Every mask reads the text as it is, so that none can hide part
// of what another would have recognised.
func (r RedactStep) redactText(text string, own []finder) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	medical := WordAlert{Packs: []string{"medical"}}
	// Without regexes nothing can fail.
	if found, _ := medical.match("", text); found != "" {
		return redacted
	}
	var spans []span
	for _, pattern := range r.Patterns {
		exp := CompiledRegexes[pattern]
		if exp == nil {
			// Never publish what a pattern should have hidden.
			return redacted
		}
		spans = append(spans, find(text, exp)...)
	}
	text = hide(text, append(spans, identifying(text, own)...))
	// Again, for what was glued to something hidden and so had no edge of its own.
	return hide(text, identifying(text, own))
}

// identifying is what the built-in masks and own find in text.
func identifying(text string, own []finder) (spans []span) {
	spans = titledNames(text)
	for _, f := range own {
		spans = append(spans, f(text)...)
	}
	for _, exp := range textMasks {
		spans = append(spans, find(text, exp)...)
	}
	for _, at := range find(text, otherFlight) {
		s := text[at.start:at.end]
		// A number with letters after it is taken for a callsign only with an
		// airline's code, as random data often has the form.
		if parts := suffixedCallsign.FindStringSubmatch(s); parts != nil && !knownAirline(parts[1]) {
			continue
		}
		if !flightLevel.MatchString(s) {
			spans = append(spans, at)
		}
	}
	return spans
}

// checkAfterRedaction reports filters that cannot work once an earlier step
// has taken the identifiers out: an exclude list would keep everything and a
// cooldown would count nothing. A hash keeps the aircraft and flight apart but
// matches no list.
func checkAfterRedaction(c Config) (errs error) {
	var removed, hashed bool
	for i, step := range c.Steps {
		var dead []string
		if removed || hashed {
			for _, f := range step.Filter.builtins() {
				lists := f.listOptions()
				delete(lists, "ExcludeLabels")
				delete(lists, "WatchlistCategories")
				for name, list := range lists {
					if len(list) > 0 {
						dead = append(dead, name)
					}
				}
				for name, value := range map[string]string{"TailCode": f.TailCode, "FlightNumber": f.FlightNumber, "StationID": f.StationID} {
					if value != "" {
						dead = append(dead, name)
					}
				}
			}
			if cooldown := step.Filter.Cooldown; cooldown.Configured() && (removed || cooldown.By == "station") {
				dead = append(dead, "Cooldown by "+cmp.Or(cooldown.By, "tail"))
			}
		}
		if len(dead) > 0 {
			slices.Sort(dead)
			errs = errors.Join(errs, fmt.Errorf("step %d: %s cannot work after an earlier step has redacted the message: put it in that step or before it", i+1, strings.Join(slices.Compact(dead), ", ")))
		}
		if step.Redact.Enabled {
			// The first step to redact decides what there is left to hash.
			if !removed && step.Redact.Identifiers == "hash" {
				hashed = true
			} else {
				removed, hashed = true, false
			}
		}
	}
	return errs
}

// redactedAfter tells whether a message that was redacted or not before the
// step's annotators is redacted when the step sends it: an annotator adds what
// was taken out.
func (s *ProcessingStep) redactedAfter(redacted bool) bool {
	if slices.ContainsFunc(s.Annotate.modules(), Annotator.Configured) {
		redacted = false
	}
	return redacted || s.Redact.Enabled
}

// redactable tells whether redacting the message redacts what r is sent.
// Forward passes on the line as the decoder wrote it.
func redactable(r Receiver) bool {
	_, raw := r.(*ForwardReceiver)
	return !raw
}

func howToRedact(r Receiver, where string) string {
	switch {
	case !redactable(r):
		return "it is sent the decoder's own line, which cannot be redacted"
	case where == "digest":
		return "a digest lists tail codes and cannot be redacted"
	}
	return "add Redact: {Enabled: true} to this step or an earlier one, with no annotator in a step between"
}
