package filters_test

import (
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
	"gorm.io/gorm"
)

func similarity(lookBehind int, dontFilterIfLonger bool) filters.BuiltinFilter {
	f := filters.BuiltinFilter{}
	f.PreviousMessageSimilarity.Similarity = 0.9
	f.PreviousMessageSimilarity.MaximumLookBehind = lookBehind
	f.PreviousMessageSimilarity.DontFilterIfLonger = dontFilterIfLonger
	return f
}

func storeACARS(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if err := core.DB.Create(&core.ACARSMessage{MessageText: text, Processed: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func text(s string) core.APMessage {
	return core.APMessage{core.ACARSProcessorPrefix + "MessageText": s}
}

func TestSimilarityLooksAtTheNewestMessages(t *testing.T) {
	testutil.NewTestDB(t)
	storeACARS(t, "old message number one", "old message number two", "old message number six",
		"PLEASE SEND THE GATE")
	vdlm2 := core.VDLM2Message{Processed: true}
	vdlm2.VDL2.AVLC.ACARS.MessageText = "NEED A WHEELCHAIR"
	if err := core.DB.Create(&vdlm2).Error; err != nil {
		t.Fatal(err)
	}
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"newest ACARS":      {Filter: similarity(4, false), M: text("PLEASE SEND THE GATE"), Want: true},
		"newest VDLM2":      {Filter: similarity(4, false), M: text("NEED A WHEELCHAIR"), Want: true},
		"one row is enough": {Filter: similarity(1, false), M: text("PLEASE SEND THE GATE"), Want: true},
		"too old":           {Filter: similarity(4, false), M: text("old message number one"), Want: false},
		"line endings":      {Filter: similarity(4, false), M: text("PLEASE SEND THE GATE\r\n"), Want: true},
		"different":         {Filter: similarity(4, false), M: text("0000 1111 2222"), Want: false},
		"no text":           {Filter: similarity(4, false), M: text(""), Want: false},
	})
}

// A shorter earlier message that DontFilterIfLonger lets past must not hide a
// later exact match.
func TestSimilarityKeepsLookingAfterAShorterMatch(t *testing.T) {
	testutil.NewTestDB(t)
	storeACARS(t, "REQUEST GATE ASSIGNMENT NOW", "REQUEST GATE ASSIGNMENT NO")
	testutil.CheckFilters(t, map[string]testutil.FilterCase{
		"match behind a shorter one": {Filter: similarity(100, true), M: text("REQUEST GATE ASSIGNMENT NOW"), Want: true},
		"only longer":                {Filter: similarity(100, true), M: text("REQUEST GATE ASSIGNMENT NOW1"), Want: false},
	})
}

func TestSimilarityDatabaseErrorFollowsFilterOnFailure(t *testing.T) {
	testutil.OpenDB(t, "") // no tables, so the query fails
	for _, onFailure := range []bool{false, true} {
		f := similarity(10, false)
		f.FilterOnFailure, f.Invert = onFailure, true
		got, _, err := f.Filter(nil, text("made up"))
		if err == nil || got != onFailure {
			t.Errorf("FilterOnFailure %t: filtered = %t, err = %v", onFailure, got, err)
		}
	}
}

// A message with no text cannot be compared, so Invert leaves it alone.
func TestSimilarityNoText(t *testing.T) {
	testutil.NewTestDB(t)
	for _, onFailure := range []bool{false, true} {
		for _, invert := range []bool{false, true} {
			f := similarity(10, false)
			f.FilterOnFailure, f.Invert = onFailure, invert
			got, reason, err := f.Filter(nil, text(" \r\n"))
			if err != nil || got != onFailure {
				t.Errorf("FilterOnFailure %t, Invert %t: filtered = %t (%s, %v)", onFailure, invert, got, reason, err)
			}
		}
	}
}

// The database is only read for a message that every other option keeps.
func TestSimilarityDoesNotReadForADroppedMessage(t *testing.T) {
	testutil.NewTestDB(t)
	queries := 0
	if err := core.DB.Callback().Query().After("gorm:query").Register("count", func(*gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	f := similarity(4, false)
	f.MaxTextLength = 10
	for _, c := range []struct {
		text    string
		dropped bool
		queries int
	}{{"MADE UP TEXT", true, 0}, {"MADE UP", false, 2}} {
		queries = 0
		if got, by, err := f.Filter(nil, text(c.text)); got != c.dropped || err != nil || queries != c.queries {
			t.Errorf("%q: filtered = %t by %s (%v) after %d queries, want %t after %d", c.text, got, by, err, queries, c.dropped, c.queries)
		}
	}
}
