package main

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/adrg/strutil/metrics"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/words"
)

type StringMetric interface {
	Compare(a, b string) float64
}

// Used to just grab the message text from a
// ACARS or VDLM2 message
type MessageText struct {
	MessageText string
}

const (
	fieldWasEmpty = "%s field was empty"
	signalField   = "SignalLeveldB"
)

// A filter function returns errNoData when the message does not carry what it
// needs. Like any other error it means "cannot decide": FilterOnFailure applies
// and Invert does not.
var errNoData = errors.New("no data")

// Used when MaximumLookBehind is not set.
const defaultMaxLookbehind = 1000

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
	// Inverse logic (for example, Inverse: true, HasText: true means messages with text are FILTERED).
	// It does not apply to an option that cannot be checked.
	Invert bool `json:",omitempty" default:"false"`
	// Turn the result of all the options together around: filter the message only if it would otherwise have passed. Unlike Invert, which turns each option around on its own. If an option cannot be checked and none of the others filters, FilterOnFailure decides.
	InvertResult bool `json:",omitempty" default:"false"`
	// Generic Filters
	//
	// Only process messages with text included (false: only messages without text).
	HasText *bool `json:",omitempty" default:"false"`
	// Only process messages whose text has at least this many characters (0: off).
	MinTextLength int `json:",omitempty" jsonschema:"minimum=0" default:"10"`
	// Only process messages whose text has at most this many characters (0: off).
	MaxTextLength int `json:",omitempty" jsonschema:"minimum=0" default:"2000"`
	// Only process messages that have this tail code.
	TailCode string `json:",omitempty" default:"N999AP"`
	// Only process messages that have one of these labels. group:link, group:oooi, group:atc and group:freetext stand for sets of them.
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
	// Only process messages for which this expression (https://expr-lang.org) is true. It reads Text, Label, TailCode, FlightNumber, ICAO, StationID, From, Kind, DistanceNm, DistanceMi, SignalLeveldB, FrequencyMHz, Emergency and fields["any field"].
	Expression string `json:",omitempty" default:"Label == \"H1\" or Emergency"`
	// Only process messages that have this ASS Status (ACARS only).
	ASSStatus string `json:",omitempty" default:"anything"`
	// Only process messages with a signal level of at least this. The level is in
	// decibels relative to the decoder's own reference (not dBm), so it is not
	// comparable between ACARS and VDLM2. A level of 0 counts as not reported.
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
	FromTower *bool `json:",omitempty" default:"true"`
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
	// Filter a message whose text is at least this similar (ex: 0.8 for 80 percent) to one of the newest MaximumLookBehind processed messages.
	PreviousMessageSimilarity struct {
		Similarity         float64 `default:"0.9"`
		MaximumLookBehind  int     `default:"100"`
		DontFilterIfLonger bool    `default:"true"`
	}
	// Only process messages in which at least one of these word alerts finds something.
	WordAlerts []WordAlert `json:",omitempty"`
	// Require all of these terms to be present or else filter the message.
	RequireAllTerms []string `jsonschema:"example=[LAV,COFFEE]" default:"[LAV,COFFEE]"`
	// Require at least a certain number of these terms to be present or else filter the message.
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
	// number and text, ignoring line endings. Kept in memory, so it needs no
	// database and starts empty.
	DuplicateWindowSeconds int `json:",omitempty" default:"60"`
	// Filter a message whose timestamp is more than this many seconds old (0: off).
	MaxAgeSeconds int `json:",omitempty" default:"300"`

	// Only process messages whose ACARSProcessor.LLMProcessedNumber, from an LLM annotator in an earlier step, is greater than this (0: off).
	LLMProcessedNumberAbove int `json:",omitempty" jsonschema:"example=1" default:"1"`
	// Only process messages whose ACARSProcessor.LLMProcessedNumber is less than this (0: off).
	LLMProcessedNumberBelow int `json:",omitempty" jsonschema:"example=80" default:"80"`

	duplicates *duplicateMemory
}

func (a BuiltinFilter) Name() string {
	return reflect.TypeOf(a).Name()
}

func (f BuiltinFilter) Configured() bool {
	return !reflect.ValueOf(f).IsZero()
}

func (f BuiltinFilter) info() moduleInfo {
	info := moduleInfo{block: "Builtin", problems: checkFilter(f)}
	// Warns about a name no message can have.
	for _, c := range f.Fields {
		info.fields = append(info.fields, fieldSetting{"Fields", []string{c.Field}})
	}
	return info
}

// checkFilter reports built-in filter settings that cannot do what they say: a
// check that can never run, or that filters every message or none.
func checkFilter(b BuiltinFilter) (errs []error) {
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
		if err := checkLabels(labels); err != nil {
			fail("%s: %w", name, err)
		}
	}
	for name, terms := range b.listOptions() {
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
		if !slices.ContainsFunc(messageKinds, func(k string) bool { return strings.EqualFold(k, kind) }) {
			fail("Kinds: %q is not one of %s", kind, strings.Join(messageKinds, ", "))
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
	return errs
}

// The fields of a filter that say how checks behave; the others are checks.
var filterSettings = map[string]bool{"FilterOnFailure": true, "Invert": true, "InvertResult": true}

// Filter returns true if a message is to be dropped.
func (f BuiltinFilter) Filter(_ *store, m APMessage) (filterThisMessage bool, reason string, errs error) {
	filterThisMessage, _, reason, errs = f.evaluate(m)
	return filterThisMessage, reason, errs
}

// evaluate is Filter. unchecked means some option could not be checked.
func (f BuiltinFilter) evaluate(m APMessage) (filterThisMessage, unchecked bool, reason string, errs error) {
	// Whether an option that could be checked filters the message.
	var failed bool
	configuredFields := NonZeroFields(f)
	var reasons []string
	var inverted string
	var filterResult bool
	for _, field := range configuredFields {
		// These are not functions but settings, so we skip them
		if filterSettings[field] {
			continue
		}
		if _, ok := BuiltinFilterFunctions[field]; !ok {
			errs = errors.Join(errs, fmt.Errorf("%s: tried to call %s but it is not a built-in filter function", f.Name(), field))
			filterThisMessage = filterThisMessage || f.FilterOnFailure
			unchecked = true
		} else {
			var err error
			var filterReason string
			filterResult, filterReason, err = BuiltinFilterFunctions[field](f, m)
			if err != nil {
				filterResult = f.FilterOnFailure
				unchecked = true
				// Missing data is normal, so it is not reported.
				if !errors.Is(err, errNoData) {
					errs = errors.Join(errs, err)
				}
			} else {
				if f.Invert {
					filterResult = !filterResult
					inverted = "_INVERTED_"
				}
				failed = failed || filterResult
			}
			filterThisMessage = filterThisMessage || filterResult
			if filterReason == "" {
				reasons = append(reasons, field)
			} else {
				reasons = append(reasons, fmt.Sprintf("%s:%s", field, filterReason))
			}
		}
	}
	if f.InvertResult {
		inverted += "_RESULT_INVERTED_"
		filterThisMessage = !failed && (!unchecked || f.FilterOnFailure)
	}
	return filterThisMessage, unchecked, strings.Join(reasons, ",") + inverted, errs
}

var (
	BuiltinFilterFunctions = map[string]func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error){
		"HasText": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			mt := GetAPMessageCommonFieldAsString(m, "MessageText")
			hasText := strings.TrimSpace(mt) != ""
			return hasText != *f.HasText, reason, nil
		},
		"TailCode": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			tc := GetAPMessageCommonFieldAsString(m, "TailCode")
			tailCodeMatches := f.TailCode == tc
			return !tailCodeMatches, reason, nil
		},
		"Kinds": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			kind := GetAPMessageCommonFieldAsString(m, "Kind")
			if kind == "" {
				return false, fmt.Sprintf(fieldWasEmpty, "Kind"), errNoData
			}
			return !slices.ContainsFunc(f.Kinds, func(k string) bool { return strings.EqualFold(k, kind) }), reason, nil
		},
		"FlightNumber": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			fn := GetAPMessageCommonFieldAsString(m, "FlightNumber")
			flightNumberMatches := f.FlightNumber == fn
			return !flightNumberMatches, reason, nil
		},
		"Frequency": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			mhz := frequencyMHz(m)
			if mhz == 0.0 {
				return false, "FrequencyMHz and FrequencyHz were empty", errNoData
			}
			// Half a kilohertz, far closer than any two channels.
			return math.Abs(mhz-f.Frequency) > 0.0005, reason, nil
		},
		"StationID": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			stationIDMatches := f.StationID == GetAPMessageCommonFieldAsString(m, "StationId")
			return !stationIDMatches, reason, nil
		},
		"AboveSignaldB": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			level := GetAPMessageCommonFieldAsFloat64(m, signalField)
			if level == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, signalField), errNoData
			}
			return level < *f.AboveSignaldB, reason, nil
		},
		"BelowSignaldB": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			level := GetAPMessageCommonFieldAsFloat64(m, signalField)
			if level == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, signalField), errNoData
			}
			return level > *f.BelowSignaldB, reason, nil
		},
		"Emergency": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			emergency, known := emergencyStatus(m)
			if !known {
				return false, fmt.Sprintf(fieldWasEmpty, "Emergency and Squawk"), errNoData
			}
			return emergency != *f.Emergency, reason, nil
		},
		"ASSStatus": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			// Only ACARS carries this.
			ass, _ := m["ACARSMessage.ASSStatus"].(string)
			if ass == "" {
				return false, fmt.Sprintf(fieldWasEmpty, "ASSStatus"), errNoData
			}
			assMatches := f.ASSStatus == ass
			return !assMatches, reason, nil
		},
		"FromTower": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			return filterDirection(m, "Tower", *f.FromTower)
		},
		"FromAircraft": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			return filterDirection(m, "Aircraft", *f.FromAircraft)
		},
		"More": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			for _, key := range []string{"ACARSMessage.More", "VDLM2Message.VDL2.AVLC.ACARS.More"} {
				if more, ok := m[key].(bool); ok {
					return more != *f.More, reason, nil
				}
			}
			return false, fmt.Sprintf(fieldWasEmpty, "More"), errNoData
		},
		"AboveDistanceNm": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceNm"
			distance := GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), errNoData
			}
			distanceAbove := distance >= f.AboveDistanceNm
			return !distanceAbove, reason, nil
		},
		"BelowDistanceNm": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceNm"
			distance := GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), errNoData
			}
			distanceBelow := distance <= f.BelowDistanceNm
			return !distanceBelow, reason, nil
		},
		"AboveDistanceMi": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceMi"
			distance := GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), errNoData
			}
			distanceAbove := distance >= f.AboveDistanceMi
			return !distanceAbove, reason, nil
		},
		"BelowDistanceMi": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "AircraftDistanceMi"
			distance := GetAPMessageCommonFieldAsFloat64(m, field)
			if distance == 0.0 {
				return false, fmt.Sprintf(fieldWasEmpty, field), errNoData
			}
			distanceBelow := distance <= f.BelowDistanceMi
			return !distanceBelow, reason, nil
		},
		"PreviousMessageSimilarity": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			filter, reason, err = f.FilterSimilarAPMessage(m)
			if err != nil {
				return false, "error checking message similarity", err
			}
			return filter, reason, nil
		},
		"DictionaryPhraseLengthMinimum": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			length, dictionaryReason := LongestDictionaryWordPhraseLength(mt)
			lengthSufficient := length >= int64(f.DictionaryPhraseLengthMinimum)
			reason = dictionaryReason
			return !lengthSufficient, reason, nil
		},
		"FreetextTermPresent": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			freetextTermPresent := *f.FreetextTermPresent == FreetextTermPresent(mt)
			return !freetextTermPresent, reason, nil
		},
		"RequireAllTerms": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent := RequireAllTerms(f.RequireAllTerms, mt)
			return !requiredTermsPresent, reason, nil
		},
		"RequireTerms": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent := RequireNTerms(f.RequireTerms.Terms, mt, f.RequireTerms.Count)
			return !requiredTermsPresent, reason, nil
		},
		"LLMProcessedNumberAbove": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			number, ok := llmNumber(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, "LLMProcessedNumber"), errNoData
			}
			return number <= int64(f.LLMProcessedNumberAbove), reason, nil
		},
		"LLMProcessedNumberBelow": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			number, ok := llmNumber(m)
			if !ok {
				return false, fmt.Sprintf(fieldWasEmpty, "LLMProcessedNumber"), errNoData
			}
			return number >= int64(f.LLMProcessedNumberBelow), reason, nil
		},
		"Labels": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			return !hasLabel(f.Labels, GetAPMessageCommonFieldAsString(m, "Label")), reason, nil
		},
		"RequireRegexMatches": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent, err := RequireNRegexMatches(f.RequireRegexMatches.Terms, mt, f.RequireRegexMatches.Count)
			return !requiredTermsPresent, reason, err
		},
		"DuplicateWindowSeconds": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			key, ok := duplicateKey(m)
			if !ok {
				return false, "message had no text or number", errNoData
			}
			if f.duplicates == nil {
				return false, "", errors.New("duplicate memory was not set up")
			}
			window := time.Duration(f.DuplicateWindowSeconds) * time.Second
			return f.duplicates.seenBefore(key, window), "", nil
		},
		"MaxAgeSeconds": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			sent := GetAPMessageCommonFieldAsInt64(m, "UnixTimestamp")
			if sent == 0 {
				return false, fmt.Sprintf(fieldWasEmpty, "UnixTimestamp"), errNoData
			}
			return filterNow().Sub(time.Unix(sent, 0)) > time.Duration(f.MaxAgeSeconds)*time.Second, "", nil
		},
		"RequireAllRegexMatches": func(f BuiltinFilter, m APMessage) (filter bool, reason string, err error) {
			field := "MessageText"
			mt := GetAPMessageCommonFieldAsString(m, field)
			requiredTermsPresent, err := RequireAllRegexMatches(f.RequireAllRegexMatches, mt)
			return !requiredTermsPresent, reason, err
		},
	}
)

// filterDirection filters unless "sent from sender" is what is wanted.
func filterDirection(m APMessage, sender string, wanted bool) (filter bool, reason string, err error) {
	from := GetAPMessageCommonFieldAsString(m, "From")
	if from == "" {
		return false, fmt.Sprintf(fieldWasEmpty, "From"), errNoData
	}
	return (from == sender) != wanted, "", nil
}

// frequencyMHz is the message's frequency, or 0 if it has none. FrequencyHz is
// an integer, which the float getter does not read.
func frequencyMHz(m APMessage) float64 {
	if mhz := GetAPMessageCommonFieldAsFloat64(m, "FrequencyMHz"); mhz != 0.0 {
		return mhz
	}
	switch hz := m[ACARSProcessorPrefix+"FrequencyHz"].(type) {
	case int:
		return float64(hz) / 1e6
	case int64:
		return float64(hz) / 1e6
	case float64:
		return hz / 1e6
	}
	return 0
}

// emergencyStatus reads what the annotators added. known is false when none of
// them reported an emergency state or a squawk.
func emergencyStatus(m APMessage) (emergency, known bool) {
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
		crex := CompiledRegexes[compiledRegex]
		if crex == nil {
			return false, fmt.Errorf("regex %q was not compiled", compiledRegex)
		}
		if crex.MatchString(m) {
			termsFound += 1
			regexesMatched = append(regexesMatched, Note(crex.String()))
		}
		if termsFound >= count {
			present = true
			log.Debug(Aside("regexes that matched: %s", strings.Join(regexesMatched, ",")))
			break
		}
	}
	return present, nil
}

// All regexes from the string slice must be present in string. If so, return true
func RequireAllRegexMatches(sl []string, m string) (present bool, err error) {
	present = true
	for _, compiledRegex := range sl {
		crex := CompiledRegexes[compiledRegex]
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
func (d BuiltinFilter) FilterSimilarAPMessage(m APMessage) (filter bool, reason string, err error) {
	// Don't filter if 0 similarity or unset
	if d.PreviousMessageSimilarity.Similarity == 0.0 {
		return false, "similarity was 0.0", nil
	}
	mt := normalizeText(GetAPMessageCommonFieldAsString(m, "MessageText"))
	if mt == "" {
		return false, "message had no text", errNoData
	}
	lookBehind := d.PreviousMessageSimilarity.MaximumLookBehind
	if lookBehind <= 0 {
		lookBehind = defaultMaxLookbehind
	}
	// Nice way to grab just the "MessageText" field in the next queries
	var am, vm []MessageText
	for model, rows := range map[any]*[]MessageText{&ACARSMessage{}: &am, &VDLM2Message{}: &vm} {
		if err := db.Model(model).
			Where("processed = ?", true).
			Order("id DESC").
			Limit((lookBehind + 1) / 2).
			Find(rows).Error; err != nil {
			return false, "", fmt.Errorf("reading previous messages: %w", err)
		}
	}
	for _, mcmp := range append(am, vm...) {
		previous := normalizeText(mcmp.MessageText)
		similarity := hamming.Compare(mt, previous)
		if similarity < d.PreviousMessageSimilarity.Similarity {
			continue
		}
		pctSimilar := int(similarity * 100)
		if len(mt) > len(previous) && d.PreviousMessageSimilarity.DontFilterIfLonger {
			log.Debug(Aside("%s: message is greater than %d%% similarity(%.2f%%) but not filtering due to DontFilterIfLonger",
				d.Name(), pctSimilar, d.PreviousMessageSimilarity.Similarity*100))
			continue
		}
		// Message is too similar, filter it out
		return true, fmt.Sprintf("%s: message is %d%% similar to a previous message", d.Name(), pctSimilar), nil
	}
	return false, "", nil
}

// normalizeText gives text one kind of line ending and no control characters
// but line breaks and tabs, without space around it. Messages are cleaned with
// it when received; the filters use it again for what was stored before that.
func normalized(s string) (text, original string) {
	if text = normalizeText(s); text != s {
		original = s
	}
	return text, original
}

func normalizeText(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// The dictionary as a set of lower-case words, built on first use.
var dictionary = sync.OnceValue(func() map[string]struct{} {
	set := make(map[string]struct{}, len(words.Words))
	for _, word := range words.Words {
		set[strings.ToLower(word)] = struct{}{}
	}
	return set
})

// Reads the string and finds the longest unbroken chain of dictionary words.
func LongestDictionaryWordPhraseLength(messageText string) (wc int64, reason string) {
	// Split on space and comma as those are both used in real messages.
	wordSlice := strings.FieldsFunc(messageText, SplitOnCommonWordSeparators)
	var start, bestStart, bestEnd int
	for idx, word := range wordSlice {
		if _, found := dictionary()[strings.ToLower(word)]; !found {
			start = idx + 1
			continue
		}
		if idx+1-start > bestEnd-bestStart {
			bestStart, bestEnd = start, idx+1
		}
	}

	wc = int64(bestEnd - bestStart)
	reason = fmt.Sprintf("message had %d consecutive dictionary words in it", wc)
	if wc > 0 {
		// This follows the string above so the period is intentional.
		reason = reason + fmt.Sprintf(". longest dictionary word phrase found: %s", strings.Join(wordSlice[bestStart:bestEnd], " "))
	}
	return wc, reason
}

func SplitOnCommonWordSeparators(r rune) bool {
	return r == ' ' || r == ',' || r == '.' || r == '\r' || r == '\n' || r == '\t'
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

// llmNumber is the number an LLM annotator gave the message. 0 is no number.
func llmNumber(m APMessage) (int64, bool) {
	n, ok := m[ACARSProcessorPrefix+"LLMProcessedNumber"].(int64)
	return n, ok && n != 0
}
