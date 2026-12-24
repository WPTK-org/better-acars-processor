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
	Salt string `json:",omitempty" secret:"true"`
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
	for name, most := range map[string]int{"Label": 2, "From": len(core.FromGroundStation), "Kind": 5, "ReceivedAtISO8601": 35, "LabelDescription": 80} {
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
	"ACARSDramaTailNumberLink", "TranslateLink", "ThumbnailLink", "ImageLink", "ImageCredit"}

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
		own, loose := ownFinders(append(core.Identities(m), known...))
		out[core.ACARSProcessorPrefix+"MessageText"] = r.RedactText(
			core.GetAPMessageCommonFieldAsString(m, "MessageText"), own, loose)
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

// What breaks a word that runs on to the next line.
const lineBreak = `(?:[ \t]*\r?\n[ \t]*)?`

// spaced matches the characters of s with any such gaps between them.
func spaced(s string) string { return joined(s, gap) }

// joined matches the characters of s with between between them.
func joined(s, between string) string {
	var parts []string
	for _, c := range s {
		parts = append(parts, regexp.QuoteMeta(string(c)))
	}
	return strings.Join(parts, between)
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

// What may be between an airline and its flight number, or a number and its
// letters, such as a slash, a colon, a comma or spaces.
const apart = `[^0-9a-z]*`

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isLetter(c byte) bool { return c|0x20 >= 'a' && c|0x20 <= 'z' }

// bounded finds pattern where the byte before it is not one before takes, nor
// the byte after it one after takes. nil takes none. Neither byte is part of
// what is found, so one find cannot hide the next from the search.
func bounded(pattern string, before, after func(byte) bool) finder {
	exp := regexp.MustCompile(`(?i)` + pattern)
	return func(text string) (spans []span) {
		for _, at := range exp.FindAllStringIndex(text, -1) {
			if before != nil && at[0] > 0 && before(text[at[0]-1]) || after != nil && at[1] < len(text) && after(text[at[1]]) {
				continue
			}
			spans = append(spans, span{at[0], at[1]})
		}
		return spans
	}
}

// A flight number, perhaps with letters and without an airline's code.
var bareNumber = regexp.MustCompile(`^0*([0-9]{1,4}[A-Z]{0,2})$`)

// looseFinders finds a flight number however it may be written. airline is ""
// when the flight has no airline's code. number may end in letters, which the
// text may leave out.
func looseFinders(airline, number string) (finders []finder) {
	digits := strings.TrimRight(number, "ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	letters := number[len(digits):]
	// On its own, as it is or running on to the next line.
	alone := `(?:0` + lineBreak + `)*` + joined(digits, lineBreak)
	finders = append(finders, numberRun(digits), bounded(alone, isDigit, isDigit))
	if letters != "" {
		finders = append(finders, numberRun(number),
			bounded(alone+apart+joined(letters, lineBreak), isDigit, isLetter))
	}
	if airline != "" {
		// After its airline, broken like a tail code.
		full := spaced(airline) + apart + `(?:0` + gap + `)*` + spaced(digits)
		finders = append(finders, bounded(full, nil, isDigit))
		if letters != "" {
			finders = append(finders, bounded(full+apart+spaced(letters), nil, nil))
		}
	}
	return finders
}

// Longer than any registration or callsign. A longer value, which a service
// could send, is none and is not made into a pattern.
const longestIdentifier = 20

// identifierFinders finds the message's own tail code, flight number and
// address however they are written in the text. The loose ones find the flight
// number split in other ways, on its own or without its letters; they lean to
// hiding too much.
func identifierFinders(tail, flight, icao string) (finders, loose []finder) {
	if t := core.NormalizeAircraftRegistration(tail); len(t) >= 3 && len(t) <= longestIdentifier {
		finders = append(finders, matching(spaced(t)))
	}
	if i := core.ICAOAddress(icao); i != "" {
		finders = append(finders, matching(i))
	}
	f := core.UpperTrimmed(flight)
	// Zeros alone are no flight number, and would hide every run of them.
	if len(f) > longestIdentifier || strings.Trim(f, "0 ") == "" {
		f = ""
	}
	if len(f) >= 3 {
		finders = append(finders, matching(regexp.QuoteMeta(f)))
	}
	// The other forms are built without any space inside the flight number.
	f = unspaced(f)
	if parts := flightParts.FindStringSubmatch(f); parts != nil {
		finders = append(finders, matching(`(?P<hide>`+regexp.QuoteMeta(parts[1])+gap+`0*`+parts[2]+`)(?:[^0-9]|$)`))
		// A short number on its own is too likely to be something else.
		if len(parts[2]) >= 3 {
			finders = append(finders, numberRun(parts[2]))
		}
		// The number starts with 0 only if it is all zeros.
		if parts[2][0] != '0' {
			loose = looseFinders(parts[1], parts[2])
		}
	} else if bare := bareNumber.FindStringSubmatch(f); bare != nil {
		if bare[1][0] != '0' {
			loose = looseFinders("", bare[1])
		}
	} else if len(f) >= 3 {
		// A callsign of another shape, with gaps in it.
		finders = append(finders, matching(spaced(f)))
	}
	return finders, loose
}

func unspaced(s string) string { return strings.Join(strings.Fields(s), "") }

// OtherForms is the flight number with each other code its airline has, so that
// UA23 is also found as UAL23.
func OtherForms(s *core.Store, flight string) (forms []core.Identity) {
	parts := flightParts.FindStringSubmatch(unspaced(core.UpperTrimmed(flight)))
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

func ownFinders(known []core.Identity) (finders, loose []finder) {
	for i, id := range known {
		// Several annotators name the same aircraft, and each finder is an
		// expression that is compiled here.
		if slices.Contains(known[:i], id) {
			continue
		}
		f, l := identifierFinders(id.Tail, id.Flight, id.ICAO)
		finders, loose = append(finders, f...), append(loose, l...)
	}
	return finders, loose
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
	`[+-]?[0-9]{1,2}\.[0-9]{2,}[,/ ]{1,3}[+-]?[0-9]{1,3}\.[0-9]{2,}`,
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

// merge sorts spans and makes one of those that overlap or touch.
func merge(spans []span) (merged []span) {
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	for _, s := range spans {
		if last := len(merged) - 1; last >= 0 && s.start <= merged[last].end {
			merged[last].end = max(merged[last].end, s.end)
		} else {
			merged = append(merged, s)
		}
	}
	return merged
}

// hide replaces the spans of text.
func hide(text string, spans []span) string {
	var out strings.Builder
	var done int
	for _, s := range merge(spans) {
		out.WriteString(text[done:s.start])
		out.WriteString(Redacted)
		done = s.end
	}
	out.WriteString(text[done:])
	return out.String()
}

// inOriginal gives spans found in hide(text, hidden) as spans of text.
func inOriginal(found, hidden []span) (spans []span) {
	hidden = merge(hidden)
	back := func(at int, end bool) int {
		// How much further on at is than in text.
		shift := 0
		for _, h := range hidden {
			start := h.start + shift
			if at < start || end && at == start {
				break
			}
			if stop := start + len(Redacted); at < stop || end && at == stop {
				if end {
					return h.end
				}
				return h.start
			}
			shift += len(Redacted) - (h.end - h.start)
		}
		return at - shift
	}
	for _, f := range found {
		spans = append(spans, span{back(f.start, false), back(f.end, true)})
	}
	return spans
}

// RedactText hides what looks personal in text. A text with medical words is
// hidden whole. Every mask reads the text as it is, so that none can hide part
// of what another would have recognised.
func (r RedactStep) RedactText(text string, own, loose []finder) string {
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
	spans = append(spans, identifying(text, own)...)
	// A second look, for what was glued to something hidden and so had no edge
	// of its own. It comes before the loose finders, which could otherwise take
	// part of what it recognises and leave the rest.
	spans = append(spans, inOriginal(identifying(hide(text, spans), own), spans)...)
	for _, f := range loose {
		spans = append(spans, f(text)...)
	}
	text = hide(text, spans)
	// And once more, for what is glued to what only the loose finders hid.
	return hide(text, identifying(text, append(slices.Clip(own), loose...)))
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
