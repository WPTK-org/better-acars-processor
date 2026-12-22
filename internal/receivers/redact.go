package receivers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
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
	Redacted = "[redacted]"
	// Shortest Salt taken.
	saltLength = 16
)

func (r RedactStep) Name() string { return reflect.TypeOf(r).Name() }

func (r RedactStep) Configured() bool { return r.Enabled }

func (r RedactStep) Info() core.ModuleInfo {
	info := core.ModuleInfo{Block: "Redact", Required: []string{"Enabled"}}
	fail := func(format string, args ...any) {
		info.Problems = append(info.Problems, fmt.Errorf("Redact: "+format, args...))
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

func (r *RedactStep) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "Salt", Value: &r.Salt}}
}

// The only fields a redacted message keeps as they are: none of them can hold
// anything from the text or name the aircraft. A value of another type than the
// program makes is dropped.
func safeFields(m core.APMessage) core.APMessage {
	out := core.APMessage{}
	for _, name := range []string{"UnixTimestamp", "UnixTimestampMs", "FrequencyMHz", "FrequencyHz"} {
		switch v := m[core.ACARSProcessorPrefix+name].(type) {
		case int, int64, float64:
			out[core.ACARSProcessorPrefix+name] = v
		}
	}
	// Short values the program sets, or a label.
	for name, most := range map[string]int{"Label": 2, "From": 8, "Kind": 5, "ReceivedAtISO8601": 35, "LabelDescription": 80} {
		if v, ok := m[core.ACARSProcessorPrefix+name].(string); ok && len(v) <= most {
			out[core.ACARSProcessorPrefix+name] = v
		}
	}
	return out
}

// The fields that name the aircraft, which hash puts a made-up value in.
var IdentifierFields = []string{"TailCode", "FlightNumber", "ICAO"}

// Fields a redacted message has even when empty, so that templates naming them
// print nothing.
var emptiedFields = []string{"TailCode", "FlightNumber", "ICAO", "MessageText", "TrackingLink", "PhotosLink",
	"ACARSDramaTailNumberLink", "TranslateLink", "ThumbnailLink", "ImageLink"}

// Apply returns the redacted copy of m. known is what else names the aircraft,
// for when m no longer has the fields.
func (r RedactStep) Apply(m core.APMessage, known ...core.Identity) core.APMessage {
	out := safeFields(m)
	for _, name := range emptiedFields {
		out[core.ACARSProcessorPrefix+name] = ""
	}
	tail := core.GetAPMessageCommonFieldAsString(m, "TailCode")
	flight := core.GetAPMessageCommonFieldAsString(m, "FlightNumber")
	icao := core.GetAPMessageCommonFieldAsString(m, "ICAO")
	if r.Identifiers == "hash" {
		for name, value := range map[string]string{
			"TailCode": core.NormalizeAircraftRegistration(tail), "FlightNumber": core.UpperTrimmed(flight), "ICAO": core.ICAOAddress(icao),
		} {
			if value != "" {
				out[core.ACARSProcessorPrefix+name] = r.hash(name, value)
			}
		}
	}
	if r.Text != "remove" {
		out[core.ACARSProcessorPrefix+"MessageText"] = r.RedactText(
			core.GetAPMessageCommonFieldAsString(m, "MessageText"), ownFinders(append(core.Identities(m), known...)))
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
	if t := core.NormalizeAircraftRegistration(tail); len(t) >= 3 {
		finders = append(finders, matching(spaced(t)))
	}
	if i := core.ICAOAddress(icao); i != "" {
		finders = append(finders, matching(i))
	}
	f := core.UpperTrimmed(flight)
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

// OtherForms is the flight number with each other code its airline has, so that
// UA23 is also found as UAL23.
func OtherForms(s *core.Store, flight string) (forms []core.Identity) {
	parts := flightParts.FindStringSubmatch(core.UpperTrimmed(flight))
	if parts == nil {
		return nil
	}
	data := core.Keep(s, annotators.AirlineKey{}, annotators.LoadAirlines)
	if len(parts[1]) == 3 {
		if iata := data.ByICAO[parts[1]].IATA; iata != "" {
			forms = append(forms, core.Identity{Flight: iata + parts[2]})
		}
		return forms
	}
	for _, a := range data.ByIATA[parts[1]] {
		forms = append(forms, core.Identity{Flight: a.ICAO + parts[2]})
	}
	if icao, ok := annotators.PreferredAirline(parts[1]); ok {
		forms = append(forms, core.Identity{Flight: icao + parts[2]})
	}
	return forms
}

func ownFinders(known []core.Identity) (finders []finder) {
	for _, id := range known {
		finders = append(finders, identifierFinders(id.Tail, id.Flight, id.ICAO)...)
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

var builtinAirlines = sync.OnceValue(annotators.LoadAirlines)

func knownAirline(icao string) bool {
	_, known := builtinAirlines().ByICAO[strings.ToUpper(icao)]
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
		out.WriteString(Redacted)
		done = end
	}
	out.WriteString(text[done:])
	return out.String()
}

// RedactText hides what looks personal in text. A text with medical words is
// hidden whole. Every mask reads the text as it is, so that none can hide part
// of what another would have recognised.
func (r RedactStep) RedactText(text string, own []finder) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	medical := filters.WordAlert{Packs: []string{"medical"}}
	// Without regexes nothing can fail.
	if found, _ := medical.Match("", text); found != "" {
		return Redacted
	}
	var spans []span
	for _, pattern := range r.Patterns {
		exp := core.CompiledRegexes[pattern]
		if exp == nil {
			// Never publish what a pattern should have hidden.
			return Redacted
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

// Redactable tells whether redacting the message redacts what r is sent.
// Forward passes on the line as the decoder wrote it.
func Redactable(r core.Receiver) bool {
	_, raw := r.(*ForwardReceiver)
	return !raw
}

func HowToRedact(r core.Receiver, where string) string {
	switch {
	case !Redactable(r):
		return "it is sent the decoder's own line, which cannot be redacted"
	case where == "digest":
		return "a digest lists tail codes and cannot be redacted"
	}
	return "add Redact: {Enabled: true} to this step or an earlier one, with no annotator in a step between"
}
