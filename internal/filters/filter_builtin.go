package filters

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/adrg/strutil/metrics"
	"github.com/expr-lang/expr/vm"
	log "github.com/sirupsen/logrus"
)

// Used to just grab the message text from a
// ACARS or VDLM2 message
type MessageText struct {
	MessageText string
}

const (
	fieldWasEmpty = "%s field was empty"
	SignalField   = "SignalLeveldB"
)

// Used when MaximumLookBehind is not set.
const DefaultMaxLookbehind = 1000

var (
	hamming       = metrics.NewHamming()
	freetextTerms = []string{
		"BINGO",
		"CHOP",
		"COMMENTS",
		"CONFIRM",
		"DEFECT",
		"EVENING",
		"FREETEXT",
		"FTM",
		"INOP",
		"MEET",
		"MSG FROM",
		"PAN-PAN",
		"PAX",
		"POTABLE",
		"TEXT",
		"THANKS",
		"THX",
		"TXT",
	}
)

type BuiltinFilter struct {
	// Whether or not to filter the message if an option cannot be checked, either
	// because of an error or because the message lacks the data (such as a
	// distance). By default the message is not filtered.
	FilterOnFailure bool `json:",omitempty" default:"false"`
	// Inverse logic (for example, Invert: true, HasText: true means messages with text are FILTERED).
	// It does not apply to an option that cannot be checked.
	Invert bool `json:",omitempty" default:"false"`
	// Turn the result of all the options together around: filter the message only if it would otherwise have passed. Unlike Invert, which turns each option around on its own. If an option cannot be checked and none of the others filters, FilterOnFailure decides.
	InvertResult bool `json:",omitempty" default:"false"`
	// Only process messages with text included (false: only messages without text).
	HasText *bool `json:",omitempty" default:"false"`
	// Only process messages whose text has at least this many characters (0: off).
	MinTextLength int `json:",omitempty" jsonschema:"minimum=0" default:"10"`
	// Only process messages whose text has at most this many characters (0: off).
	MaxTextLength int `json:",omitempty" jsonschema:"minimum=0" default:"2000"`
	// Only process messages that have this tail code.
	TailCode string `json:",omitempty" default:"N999AP"`
	// Only process messages that have one of these labels. group:link, group:oooi, group:atc, group:position, group:weather and group:freetext stand for sets of them.
	Labels []string `json:",omitempty" default:"[H1]"`
	// Only process messages of one of these kinds, from the ACARSProcessor.Kind field: ACARS, CPDLC, ADS-C, XID or X25.
	Kinds []string `json:",omitempty" default:"[CPDLC,ADS-C]"`
	// Only process messages that have this flight number.
	FlightNumber string `json:",omitempty" default:"N999AP"`
	// Only process messages with one of these tail codes. In this and the other lists case does not matter, and in tail codes neither do hyphens, periods and spaces.
	TailCodes []string `json:",omitempty" default:"[N999AP,G-ABCD]"`
	// Filter messages with one of these tail codes.
	ExcludeTailCodes []string `json:",omitempty" default:"[N998AP]"`
	// Only process messages with one of these flight numbers, written as they are received.
	FlightNumbers []string `json:",omitempty" default:"[XY0001]"`
	// Filter messages with one of these flight numbers.
	ExcludeFlightNumbers []string `json:",omitempty" default:"[XY0002]"`
	// Only process messages whose flight number starts with one of these, such as an airline code.
	FlightPrefixes []string `json:",omitempty" default:"[XY]"`
	// Filter messages whose flight number starts with one of these.
	ExcludeFlightPrefixes []string `json:",omitempty" default:"[ZZ]"`
	// Only process messages with one of these station IDs.
	StationIDs []string `json:",omitempty" default:"[N12346]"`
	// Filter messages with one of these station IDs.
	ExcludeStationIDs []string `json:",omitempty" default:"[N12347]"`
	// Filter messages that have one of these labels.
	ExcludeLabels []string `json:",omitempty" default:"[SA]"`
	// Only process messages whose fields meet every one of these conditions, such as one an annotator added.
	Fields []FieldCondition `json:",omitempty"`
	// Only process messages for which this expression (https://expr-lang.org) is true. It reads Text, Label, TailCode, FlightNumber, ICAO, StationID, From, Kind, DistanceNm, DistanceMi, SignalLeveldB, FrequencyMHz, Emergency and fields["any field"]. A number the message does not have is neither above nor below anything. A field it does not have equals nothing, and to compare one with < or > is something that cannot be checked, for which FilterOnFailure decides.
	Expression string `json:",omitempty" default:"Label == \"H1\" or Emergency"`
	// Only process messages that have this ASS Status (ACARS only).
	ASSStatus string `json:",omitempty" default:"anything"`
	// Only process messages with a signal level of at least this. The level is in
	// decibels relative to the decoder's own reference (not dBm), so it is not
	// comparable between ACARS and VDLM2. A level of 0 is one like any other.
	AboveSignaldB *float64 `json:",omitempty" default:"-20"`
	// Only process messages with a signal level of at most this (same unit as
	// AboveSignaldB).
	BelowSignaldB *float64 `json:",omitempty" default:"-5"`
	// Deprecated: the old name of AboveSignaldB, removed in the release after v3.0.
	AboveSignaldBm *float64 `json:",omitempty" yaml:"-"`
	// Deprecated: the old name of BelowSignaldB, removed in the release after v3.0.
	BelowSignaldBm *float64 `json:",omitempty" yaml:"-"`
	// Only process messages received on this frequency (in MHz).
	Frequency float64 `json:",omitempty" default:"136.950"`
	// Only process messages with this station ID.
	StationID string `json:",omitempty" default:"N12346"`
	// Only process messages that were from a ground station (false: only those from an aircraft). Uses the ACARSProcessor.From field.
	FromGroundStation *bool `json:",omitempty" default:"true"`
	// Deprecated: the old name of FromGroundStation, removed in the release after v3.0.
	FromTower *bool `json:",omitempty" yaml:"-"`
	// Only process messages that were from an aircraft (false: only those from a ground station). Uses the ACARSProcessor.From field.
	FromAircraft *bool `json:",omitempty" default:"true"`
	// Only process messages that have the "More" flag set (false: only those without it).
	More *bool `json:",omitempty" default:"true"`
	// Only process messages that came from aircraft further than this many nautical miles away (requires ADS-B or tar1090).
	AboveDistanceNm float64 `json:",omitempty" default:"15.5"`
	// Only process messages that came from aircraft closer than this many nautical miles away (requires ADS-B or tar1090).
	BelowDistanceNm float64 `json:",omitempty" default:"15.5"`
	// Only process messages that came from aircraft further than this many miles away (requires ADS-B or tar1090).
	AboveDistanceMi float64 `json:",omitempty" default:"15.5"`
	// Only process messages that came from aircraft closer than this many miles away (requires ADS-B or tar1090).
	BelowDistanceMi float64 `json:",omitempty" default:"15.5"`
	// Only process messages from aircraft that are declaring an emergency or
	// squawking 7500, 7600 or 7700 (false: only those that are not). Requires
	// ADS-B or tar1090.
	Emergency *bool `json:",omitempty" default:"true"`
	// Only process messages from aircraft squawking one of these codes. Requires ADS-B or tar1090.
	Squawks []string `json:",omitempty" default:"[7500,7600,7700]"`
	// Only process messages from aircraft reporting one of these emergency states: none, general, lifeguard, minfuel, nordo, unlawful, downed or reserved. Requires ADS-B or tar1090.
	EmergencyStatus []string `json:",omitempty" default:"[general,minfuel]"`
	// Only process messages from aircraft the receiver's database marks as military (false: only others). Requires an annotator with DatabaseFlags on.
	Military *bool `json:",omitempty" default:"true"`
	// Only process messages from aircraft the database marks as interesting (false: only others). Requires an annotator with DatabaseFlags on.
	Interesting *bool `json:",omitempty" default:"true"`
	// Only process messages from aircraft that are in the watchlist (false: only those that are not). Requires the Watchlist annotator in an earlier step.
	WatchlistHit *bool `json:",omitempty" default:"true"`
	// Only process messages from listed aircraft with one of these as their Category, CMPG (Civ, Mil, Gov or Pol) or tag. Requires the Watchlist annotator in an earlier step.
	WatchlistCategories []string `json:",omitempty" default:"[Mil,Flying Doctors]"`
	// Only process messages that have at least this many valid dictionary words in a row.
	DictionaryPhraseLengthMinimum int `json:",omitempty" default:"5"`
	// Only process messages that have common freetext terms in them. This also looks for messages that start with DISP since just containing DISP is not effective for fiding non-automated messages.
	FreetextTermPresent *bool `json:",omitempty" default:"false"`
	// Filter a message whose text is at least this similar (ex: 0.8 for 80 percent) to one of the newest MaximumLookBehind processed messages (1000 when unset). With DontFilterIfLonger, a message that is longer than the one it resembles passes.
	PreviousMessageSimilarity struct {
		Similarity         float64 `jsonschema:"exclusiveMinimum=0,maximum=1" default:"0.9"`
		MaximumLookBehind  int     `default:"100"`
		DontFilterIfLonger bool    `default:"true"`
	}
	// Only process messages in which at least one of these word alerts finds something.
	WordAlerts []WordAlert `json:",omitempty"`
	// Require all of these terms to be present or else filter the message.
	RequireAllTerms []string `jsonschema:"example=[LAV,COFFEE]" default:"[LAV,COFFEE]"`
	// Require at least Count of these Terms to be present or else filter the message.
	RequireTerms struct {
		Count int      `jsonschema:"example=1" default:"1"`
		Terms []string `jsonschema:"example=[LAV,COFFEE]" default:"[LAV,COFFEE]"`
	}
	// Require all of these regex strings to match or else filter the message. If the regex does not compile, the app will not run.
	RequireAllRegexMatches []string `jsonschema:"example=[.*LAV.*,.*COFFEE.*]" default:"[.*LAV.*,.*COFFEE.*]"`
	// Require at least a certain number of these regexes to match or else filter the message. If the regex does not compile, the app will not run.
	RequireRegexMatches struct {
		Count int      `jsonschema:"example=1" default:"1"`
		Terms []string `jsonschema:"example=[.*LAV.*,.*COFFEE.*]" default:"[.*LAV.*,.*COFFEE.*]"`
	}
	// Filter a message the decoder had to correct more than this many times (ACARS; acarsdec reports up to 3 repaired errors on a valid message). Any VDLM2 message marked with an error is filtered.
	MaximumDecodeErrors *int `json:",omitempty" jsonschema:"minimum=0" default:"2"`
	// Filter a message whose text is more than this share (0 to 1) replacement or unprintable characters (0: off).
	MaximumGarbledShare float64 `json:",omitempty" jsonschema:"minimum=0,maximum=1" default:"0.2"`
	// Filter a message already seen in this step within this many seconds (0: off).
	// Same means the same aircraft (ICAO address, or tail code), label, message
	// number and text, ignoring line endings. It runs after the other options of
	// Builtin and does not count a message they drop. One that Geofence, LLM or
	// Cooldown drops in the same step does count: to avoid that, set this in a
	// later step. Kept in memory, so it needs no database and starts empty.
	DuplicateWindowSeconds int `json:",omitempty" default:"60"`
	// Filter a message whose timestamp is more than this many seconds old (0: off).
	MaxAgeSeconds int `json:",omitempty" default:"300"`

	// Only process messages whose ACARSProcessor.LLMProcessedNumber, from an LLM annotator in an earlier step, is greater than this (0: off).
	LLMProcessedNumberAbove int `json:",omitempty" jsonschema:"example=1" default:"1"`
	// Only process messages whose ACARSProcessor.LLMProcessedNumber is less than this (0: off).
	LLMProcessedNumberBelow int `json:",omitempty" jsonschema:"example=80" default:"80"`

	duplicates *duplicateMemory
	// The compiled Expression.
	program *vm.Program
}

func (a BuiltinFilter) Name() string {
	return reflect.TypeOf(a).Name()
}

func (f BuiltinFilter) Configured() bool {
	return !reflect.ValueOf(f).IsZero()
}

func (f BuiltinFilter) Info() core.ModuleInfo {
	info := core.ModuleInfo{Block: "Builtin", Problems: CheckFilter(f)}
	// Warns about a name no message can have.
	for _, c := range f.Fields {
		info.Fields = append(info.Fields, core.FieldSetting{Name: "Fields", Fields: []string{c.Field}})
	}
	return info
}

// maxSeconds is the most a filter may count, some 68 years. Many more do not fit
// a time.Duration, which then is a time in the past.
const maxSeconds = math.MaxInt32

// CheckFilter reports built-in filter settings that cannot do what they say: a
// check that can never run, or that filters every message or none.
func CheckFilter(b BuiltinFilter) (errs []error) {
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}
	if !reflect.DeepEqual(b, BuiltinFilter{}) && !slices.ContainsFunc(NonZeroFields(b), func(name string) bool {
		return !filterSettings[name]
	}) {
		fail("the filter sets no check, only how checks behave")
	}
	for _, list := range []struct {
		name  string
		terms []string
	}{
		{"Labels", b.Labels},
		{"Squawks", b.Squawks},
		{"EmergencyStatus", b.EmergencyStatus},
		{"Kinds", b.Kinds},
		{"RequireAllTerms", b.RequireAllTerms},
		{"RequireAllRegexMatches", b.RequireAllRegexMatches},
	} {
		if list.terms != nil && len(list.terms) == 0 {
			fail("%s: the list is empty", list.name)
		}
	}
	for name, labels := range map[string][]string{"Labels": b.Labels, "ExcludeLabels": b.ExcludeLabels} {
		if err := core.CheckLabels(labels); err != nil {
			fail("%s: %w", name, err)
		}
	}
	for name, terms := range b.ListOptions() {
		if terms != nil && len(terms) == 0 {
			fail("%s: the list is empty", name)
		}
		if slices.ContainsFunc(terms, func(t string) bool { return strings.TrimSpace(t) == "" }) {
			fail("%s: the list has an empty entry", name)
		}
	}
	if b.Fields != nil && len(b.Fields) == 0 {
		fail("Fields: the list is empty")
	}
	for i, c := range b.Fields {
		if err := c.check(); err != nil {
			fail("Fields[%d]: %w", i, err)
		}
	}
	for _, squawk := range b.Squawks {
		if len(squawk) != 4 || strings.Trim(squawk, "01234567") != "" {
			fail("Squawks: %q is not four digits from 0 to 7", squawk)
		}
	}
	for _, state := range b.EmergencyStatus {
		if !slices.ContainsFunc(emergencyStates, func(s string) bool { return strings.EqualFold(s, state) }) {
			fail("EmergencyStatus: %q is not one of %s", state, strings.Join(emergencyStates, ", "))
		}
	}
	if b.WordAlerts != nil && len(b.WordAlerts) == 0 {
		fail("WordAlerts: the list is empty")
	}
	for i, a := range b.WordAlerts {
		if err := a.check(); err != nil {
			fail("WordAlerts[%d]: %w", i, err)
		}
	}
	if b.MaxTextLength > 0 && b.MinTextLength > b.MaxTextLength {
		fail("MinTextLength %d is above MaxTextLength %d, so every message is filtered", b.MinTextLength, b.MaxTextLength)
	}
	for _, some := range []struct {
		name  string
		count int
		terms []string
	}{
		{"RequireTerms", b.RequireTerms.Count, b.RequireTerms.Terms},
		{"RequireRegexMatches", b.RequireRegexMatches.Count, b.RequireRegexMatches.Terms},
	} {
		switch {
		case some.count == 0 && some.terms == nil: // not used
		case len(some.terms) == 0:
			fail("%s: Terms is empty", some.name)
		case some.count < 1 || some.count > len(some.terms):
			fail("%s: Count is %d, it must be from 1 to %d, the number of Terms", some.name, some.count, len(some.terms))
		}
	}
	for _, kind := range b.Kinds {
		if !slices.ContainsFunc(core.MessageKinds, func(k string) bool { return strings.EqualFold(k, kind) }) {
			fail("Kinds: %q is not one of %s", kind, strings.Join(core.MessageKinds, ", "))
		}
	}
	if similar := b.PreviousMessageSimilarity; !reflect.ValueOf(similar).IsZero() {
		if !(similar.Similarity > 0 && similar.Similarity <= 1) {
			fail("PreviousMessageSimilarity: Similarity is %g, it must be above 0 and at most 1", similar.Similarity)
		}
		if similar.MaximumLookBehind < 0 {
			fail("PreviousMessageSimilarity: MaximumLookBehind: %d is negative", similar.MaximumLookBehind)
		}
	}
	if b.MaximumDecodeErrors != nil && *b.MaximumDecodeErrors < 0 {
		fail("MaximumDecodeErrors: %d is negative", *b.MaximumDecodeErrors)
	}
	if !(b.MaximumGarbledShare >= 0 && b.MaximumGarbledShare <= 1) {
		fail("MaximumGarbledShare: %g is not from 0 to 1", b.MaximumGarbledShare)
	}
	for _, number := range []struct {
		name  string
		value float64
	}{
		{"DictionaryPhraseLengthMinimum", float64(b.DictionaryPhraseLengthMinimum)},
		{"Frequency", b.Frequency},
		{"MinTextLength", float64(b.MinTextLength)},
		{"MaxTextLength", float64(b.MaxTextLength)},
		{"AboveDistanceNm", b.AboveDistanceNm},
		{"BelowDistanceNm", b.BelowDistanceNm},
		{"AboveDistanceMi", b.AboveDistanceMi},
		{"BelowDistanceMi", b.BelowDistanceMi},
		{"DuplicateWindowSeconds", float64(b.DuplicateWindowSeconds)},
		{"MaxAgeSeconds", float64(b.MaxAgeSeconds)},
		{"LLMProcessedNumberAbove", float64(b.LLMProcessedNumberAbove)},
		{"LLMProcessedNumberBelow", float64(b.LLMProcessedNumberBelow)},
	} {
		if number.value < 0 {
			fail("%s: %g is negative (0 turns it off)", number.name, number.value)
		}
	}
	for name, seconds := range map[string]int{"DuplicateWindowSeconds": b.DuplicateWindowSeconds, "MaxAgeSeconds": b.MaxAgeSeconds} {
		if seconds > maxSeconds {
			fail("%s: %d is above %d", name, seconds, maxSeconds)
		}
	}
	return errs
}

// The fields of a filter that say how checks behave; the others are checks.
var filterSettings = map[string]bool{"FilterOnFailure": true, "Invert": true, "InvertResult": true}

// The options that run after all others, in this order. The first reads the
// database. The second remembers what reaches it, so it may only see what every
// other option kept: a dropped copy must not make the next one a repeat.
var lastOptions = []string{"PreviousMessageSimilarity", "DuplicateWindowSeconds"}

// BuiltinResult is what the options of a BuiltinFilter made of a message.
type BuiltinResult struct {
	// The message is to be dropped.
	Filtered bool
	// Some option could not be checked.
	Unchecked bool
	// MaxAgeSeconds could not be checked, in a replay: see errAgeUnknown.
	AgeUnknown bool
	// The first option that filtered the message, with a plain phrase about the
	// value (or ""). Both are "" when InvertedResult is set: what filtered the
	// message is that no option did.
	Option, Detail string
	// Every option's answer was turned around (Invert), or the whole result was
	// (InvertResult).
	Inverted, InvertedResult bool
}

// errAgeUnknown is what MaxAgeSeconds gives in a replay, where nothing says when a
// message was received. FilterOnFailure does not apply to it: that is for a message
// that lacks something, and here only the replay does. A live run knows the age, so
// the message goes on as if it was new enough, and the row says it was not checked.
var errAgeUnknown = errors.New("it is not known when the message was received")

// Reason is the result in words for a log line: the option, what is plain
// about it, and what was turned around.
func (r BuiltinResult) Reason() string {
	reason := r.Option
	if r.Detail != "" {
		reason += ": " + r.Detail
	}
	var marks []string
	if r.Inverted {
		marks = append(marks, "inverted")
	}
	if r.InvertedResult {
		marks = append(marks, "result inverted")
	}
	if len(marks) == 0 {
		return reason
	}
	// The caller puts the reason in parentheses, so the marks follow after a
	// comma and never nest.
	if reason == "" {
		return strings.Join(marks, ", ")
	}
	return reason + ", " + strings.Join(marks, ", ")
}

// Filter returns true if a message is to be dropped.
func (f BuiltinFilter) Filter(_ *core.Store, m core.APMessage) (filterThisMessage bool, reason string, errs error) {
	result, errs := f.evaluate(m)
	return result.Filtered, result.Reason(), errs
}

// evaluate is Filter, with the result as a struct.
func (f BuiltinFilter) evaluate(m core.APMessage) (result BuiltinResult, errs error) {
	// Whether an option that could be checked filters the message.
	var failed bool
	options := NonZeroFields(f)
	slices.SortStableFunc(options, func(a, b string) int {
		return slices.Index(lastOptions, a) - slices.Index(lastOptions, b)
	})
	for _, field := range options {
		// These are not functions but settings, so we skip them
		if filterSettings[field] {
			continue
		}
		var filterResult bool
		var detail string
		if _, ok := BuiltinFilterFunctions[field]; !ok {
			errs = errors.Join(errs, fmt.Errorf("%s: tried to call %s but it is not a built-in filter function", f.Name(), field))
			filterResult = f.FilterOnFailure
			result.Unchecked = true
		} else {
			var err error
			filterResult, detail, err = BuiltinFilterFunctions[field](f, m)
			if errors.Is(err, errAgeUnknown) {
				result.AgeUnknown = true
				continue
			}
			if err != nil {
				filterResult, detail = f.FilterOnFailure, ""
				result.Unchecked = true
				// Missing data is normal, so it is not reported.
				if !errors.Is(err, core.ErrNoData) {
					errs = errors.Join(errs, fmt.Errorf("%s(%s): %w", f.Name(), field, err))
				}
			} else {
				if f.Invert {
					filterResult = !filterResult
					result.Inverted = true
				}
				failed = failed || filterResult
			}
		}
		if filterResult {
			result.Filtered = true
			result.Option, result.Detail = field, core.CleanRemoteText(detail)
			// Dropped, whatever the other options say. With InvertResult it is
			// not: there the message is dropped when none of them filters it.
			if !f.InvertResult {
				break
			}
		}
	}
	if f.InvertResult {
		result.InvertedResult = true
		result.Filtered = !failed && !result.AgeUnknown && (!result.Unchecked || f.FilterOnFailure)
		result.Option, result.Detail = "", ""
	}
	return result, errs
}

var (
	BuiltinFilterFunctions = map[string]func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error){
		"HasText": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			mt := core.GetAPMessageCommonFieldAsString(m, "MessageText")
			hasText := strings.TrimSpace(mt) != ""
			return hasText != *f.HasText, reason, nil
		},
		"TailCode": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			tc := core.GetAPMessageCommonFieldAsString(m, "TailCode")
			tailCodeMatches := f.TailCode == tc
			return !tailCodeMatches, reason, nil
		},
		"Kinds": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			kind := core.GetAPMessageCommonFieldAsString(m, "Kind")
			if kind == "" {
				return false, fmt.Sprintf(fieldWasEmpty, "Kind"), core.ErrNoData
			}
			return !slices.ContainsFunc(f.Kinds, func(k string) bool { return strings.EqualFold(k, kind) }), reason, nil
		},
		"FlightNumber": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			fn := core.GetAPMessageCommonFieldAsString(m, "FlightNumber")
			flightNumberMatches := f.FlightNumber == fn
			return !flightNumberMatches, reason, nil
		},
		"Frequency": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			mhz := core.FrequencyMHz(m)
			if mhz == 0.0 {
				return false, "FrequencyMHz and FrequencyHz were empty", core.ErrNoData
			}
			// Half a kilohertz, far closer than any two channels.
			return math.Abs(mhz-f.Frequency) > 0.0005, reason, nil
		},
		"StationID": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			stationIDMatches := f.StationID == core.GetAPMessageCommonFieldAsString(m, "StationId")
			return !stationIDMatches, reason, nil
		},
		"AboveSignaldB": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			level, ok := core.SignalLevel(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, SignalField), core.ErrNoData
			}
			return level < *f.AboveSignaldB, reason, nil
		},
		"BelowSignaldB": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			level, ok := core.SignalLevel(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, SignalField), core.ErrNoData
			}
			return level > *f.BelowSignaldB, reason, nil
		},
		"Emergency": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			emergency, known := EmergencyStatus(m)
			if !known {
				return false, fmt.Sprintf(fieldWasEmpty, "Emergency and Squawk"), core.ErrNoData
			}
			return emergency != *f.Emergency, reason, nil
		},
		"ASSStatus": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			// Only ACARS carries this.
			ass, _ := m["ACARSMessage.ASSStatus"].(string)
			if ass == "" {
				return false, fmt.Sprintf(fieldWasEmpty, "ASSStatus"), core.ErrNoData
			}
			assMatches := f.ASSStatus == ass
			return !assMatches, reason, nil
		},
		"FromGroundStation": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			return filterDirection(m, core.FromGroundStation, *f.FromGroundStation)
		},
		"FromAircraft": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			return filterDirection(m, "Aircraft", *f.FromAircraft)
		},
		"More": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			for _, key := range []string{"ACARSMessage.More", "VDLM2Message.VDL2.AVLC.ACARS.More"} {
				if more, ok := m[key].(bool); ok {
					return more != *f.More, reason, nil
				}
			}
			return false, fmt.Sprintf(fieldWasEmpty, "More"), core.ErrNoData
		},
		"AboveDistanceNm": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceNm"
			distance := core.GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), core.ErrNoData
			}
			distanceAbove := distance >= f.AboveDistanceNm
			return !distanceAbove, reason, nil
		},
		"BelowDistanceNm": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceNm"
			distance := core.GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), core.ErrNoData
			}
			distanceBelow := distance <= f.BelowDistanceNm
			return !distanceBelow, reason, nil
		},
		"AboveDistanceMi": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceMi"
			distance := core.GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), core.ErrNoData
			}
			distanceAbove := distance >= f.AboveDistanceMi
			return !distanceAbove, reason, nil
		},
		"BelowDistanceMi": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceMi"
			distance := core.GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), core.ErrNoData
			}
			distanceBelow := distance <= f.BelowDistanceMi
			return !distanceBelow, reason, nil
		},
		"PreviousMessageSimilarity": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			filter, reason, err = f.FilterSimilarAPMessage(m)
			if err != nil {
				return false, "error checking message similarity", err
			}
			return filter, reason, nil
		},
		"DictionaryPhraseLengthMinimum": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			length, dictionaryReason := core.LongestDictionaryWordPhraseLength(mt)
			lengthSufficient := length >= int64(f.DictionaryPhraseLengthMinimum)
			reason = dictionaryReason
			return !lengthSufficient, reason, nil
		},
		"FreetextTermPresent": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			freetextTermPresent := *f.FreetextTermPresent == FreetextTermPresent(mt)
			return !freetextTermPresent, reason, nil
		},
		"RequireAllTerms": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent := RequireAllTerms(f.RequireAllTerms, mt)
			return !requiredTermsPresent, reason, nil
		},
		"RequireTerms": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent := RequireNTerms(f.RequireTerms.Terms, mt, f.RequireTerms.Count)
			return !requiredTermsPresent, reason, nil
		},
		"LLMProcessedNumberAbove": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			number, ok := llmNumber(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, "LLMProcessedNumber"), core.ErrNoData
			}
			return number <= int64(f.LLMProcessedNumberAbove), reason, nil
		},
		"LLMProcessedNumberBelow": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			number, ok := llmNumber(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, "LLMProcessedNumber"), core.ErrNoData
			}
			return number >= int64(f.LLMProcessedNumberBelow), reason, nil
		},
		"Labels": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			return !core.HasLabel(f.Labels, core.GetAPMessageCommonFieldAsString(m, "Label")), reason, nil
		},
		"RequireRegexMatches": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent, err := RequireNRegexMatches(f.RequireRegexMatches.Terms, mt, f.RequireRegexMatches.Count)
			return !requiredTermsPresent, reason, err
		},
		"DuplicateWindowSeconds": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			key, ok := duplicateKey(m)
			if !ok {
				return false, "message had no text or number", core.ErrNoData
			}
			if f.duplicates == nil {
				return false, "", errors.New("duplicate memory was not set up")
			}
			return f.duplicates.SeenBefore(key, f.duplicateWindow()), "", nil
		},
		"MaxAgeSeconds": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			sent := core.GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp")
			if sent == 0 {
				return false, fmt.Sprintf(fieldWasEmpty, "UnixTimestamp"), core.ErrNoData
			}
			if core.AgeUnknown {
				return false, "", errAgeUnknown
			}
			return core.FilterNow().Sub(time.Unix(sent, 0)) > time.Duration(f.MaxAgeSeconds)*time.Second, "", nil
		},
		"RequireAllRegexMatches": func(f BuiltinFilter, m core.APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := core.GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent, err := RequireAllRegexMatches(f.RequireAllRegexMatches, mt)
			return !requiredTermsPresent, reason, err
		},
	}
)

// filterDirection filters unless "sent from sender" is what is wanted.
func filterDirection(m core.APMessage, sender string, wanted bool) (filter bool, reason string, err error) {
	from := core.GetAPMessageCommonFieldAsString(m, "From")
	if from == "" {
		return false, fmt.Sprintf(fieldWasEmpty, "From"), core.ErrNoData
	}
	return (from == sender) != wanted, "", nil
}

// EmergencyStatus reads what the annotators added. known is false when none of
// them reported an emergency state or a squawk.
func EmergencyStatus(m core.APMessage) (emergency, known bool) {
	for key, value := range m {
		s, _ := value.(string)
		if s == "" {
			continue
		}
		switch {
		case strings.HasSuffix(key, ".Emergency"):
			emergency = emergency || s != "none"
		case strings.HasSuffix(key, ".Squawk"):
			emergency = emergency || s == "7500" || s == "7600" || s == "7700"
		default:
			continue
		}
		known = true
	}
	return emergency, known
}

// Compares the message to a list of "Freetext" terms that are more likely to
// be present in human-initiated communication.
func FreetextTermPresent(m string) (present bool) {
	// Some messages have DISP somewhere in them but are automated,
	// but messages that start with DISP are usually freetext
	return RequireNTerms(freetextTerms, m, 1) || strings.HasPrefix(m, "DISP")
}

// Checks that every item in a string slice is present in a string,
// if not it returns true to filter
func RequireAllTerms(sl []string, m string) (present bool) {
	present = true
	for _, term := range sl {
		// If the message does not contain the string, filter.
		if !strings.Contains(m, term) {
			present = false
			break
		}
	}
	return present
}

// N terms from the string slice must be present in string. If so, return true
func RequireNTerms(sl []string, m string, count int) (present bool) {
	termsFound := 0
	for _, term := range sl {
		if strings.Contains(m, term) {
			termsFound += 1
		}
		if termsFound >= count {
			present = true
			break
		}
	}
	return present
}

// N regexes from the string slice must be present in string. If so, return true
func RequireNRegexMatches(sl []string, m string, count int) (present bool, err error) {
	termsFound := 0
	regexesMatched := []string{}
	for _, compiledRegex := range sl {
		crex := core.CompiledRegexes[compiledRegex]
		if crex == nil {
			return false, fmt.Errorf("regex %q was not compiled", compiledRegex)
		}
		if crex.MatchString(m) {
			termsFound += 1
			regexesMatched = append(regexesMatched, core.Note(crex.String()))
		}
		if termsFound >= count {
			present = true
			log.Debug(core.Aside("regexes that matched: %s", strings.Join(regexesMatched, ",")))
			break
		}
	}
	return present, nil
}

// All regexes from the string slice must be present in string. If so, return true
func RequireAllRegexMatches(sl []string, m string) (present bool, err error) {
	present = true
	for _, compiledRegex := range sl {
		crex := core.CompiledRegexes[compiledRegex]
		if crex == nil {
			return false, fmt.Errorf("regex %q was not compiled", compiledRegex)
		}
		if !crex.MatchString(m) {
			present = false
			break
		}
	}
	return present, nil
}

// Compares current message to the newest MaximumLookBehind processed messages
// (half ACARS, half VDLM2) using Hamming distance. If similarity is at least
// Similarity, filter out the message.
func (d BuiltinFilter) FilterSimilarAPMessage(m core.APMessage) (filter bool, reason string, err error) {
	// Don't filter if 0 similarity or unset
	if d.PreviousMessageSimilarity.Similarity == 0.0 {
		return false, "similarity was 0.0", nil
	}
	mt := core.NormalizeText(core.GetAPMessageCommonFieldAsString(m, "MessageText"))
	if mt == "" {
		return false, "message had no text", core.ErrNoData
	}
	lookBehind := d.PreviousMessageSimilarity.MaximumLookBehind
	if lookBehind <= 0 {
		lookBehind = DefaultMaxLookbehind
	}
	// Nice way to grab just the "MessageText" field in the next queries
	var am, vm []MessageText
	for model, rows := range map[any]*[]MessageText{&core.ACARSMessage{}: &am, &core.VDLM2Message{}: &vm} {
		if err := core.DB.Model(model).
			Where("processed = ?", true).
			Order("id DESC").
			Limit((lookBehind + 1) / 2).
			Find(rows).Error; err != nil {
			return false, "", fmt.Errorf("reading previous messages: %w", err)
		}
	}
	for _, mcmp := range append(am, vm...) {
		previous := core.NormalizeText(mcmp.MessageText)
		similarity := hamming.Compare(mt, previous)
		if similarity < d.PreviousMessageSimilarity.Similarity {
			continue
		}
		pctSimilar := int(similarity * 100)
		if len(mt) > len(previous) && d.PreviousMessageSimilarity.DontFilterIfLonger {
			log.Debug(core.Aside("%s: message is greater than %d%% similarity(%.2f%%) but not filtering due to DontFilterIfLonger",
				d.Name(), pctSimilar, d.PreviousMessageSimilarity.Similarity*100))
			continue
		}
		// Message is too similar, filter it out
		return true, fmt.Sprintf("message is %d%% similar to a previous message", pctSimilar), nil
	}
	return false, "", nil
}

// NonZeroFields returns all struct field names that are non-zero.
func NonZeroFields(v interface{}) []string {
	val := reflect.ValueOf(v)
	if val.Kind() == reflect.Pointer {
		val = val.Elem()
	}
	if val.Kind() != reflect.Struct {
		return nil
	}

	typ := val.Type()
	var fields []string
	for i := 0; i < val.NumField(); i++ {
		if typ.Field(i).IsExported() && !val.Field(i).IsZero() {
			fields = append(fields, typ.Field(i).Name)
		}
	}
	return fields
}

// llmNumber is the number an LLM annotator gave the message. 0 is no number. The
// annotator adds an int64, which a recording gives back as a float64.
func llmNumber(m core.APMessage) (int64, bool) {
	n, ok := core.ToFloat(m[core.ACARSProcessorPrefix+"LLMProcessedNumber"])
	return int64(n), ok && n != 0
}
