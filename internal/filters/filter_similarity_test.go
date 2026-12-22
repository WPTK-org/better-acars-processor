package main

import "testing"

func similarity(lookBehind int, dontFilterIfLonger bool) BuiltinFilter {
	f := BuiltinFilter{}
	f.PreviousMessageSimilarity.Similarity = 0.9
	f.PreviousMessageSimilarity.MaximumLookBehind = lookBehind
	f.PreviousMessageSimilarity.DontFilterIfLonger = dontFilterIfLonger
	return f
}

func storeACARS(t *testing.T, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if err := db.Create(&ACARSMessage{MessageText: text, Processed: true}).Error; err != nil {
			t.Fatal(err)
		}
	}
}

func text(s string) APMessage { return APMessage{ACARSProcessorPrefix + "MessageText": s} }

func TestSimilarityLooksAtTheNewestMessages(t *testing.T) {
	newTestDB(t)
	storeACARS(t, "old message number one", "old message number two", "old message number six",
		"PLEASE SEND THE GATE")
	vdlm2 := VDLM2Message{Processed: true}
	vdlm2.VDL2.AVLC.ACARS.MessageText = "NEED A WHEELCHAIR"
	if err := db.Create(&vdlm2).Error; err != nil {
		t.Fatal(err)
	}
	checkFilters(t, map[string]filterCase{
		"newest ACARS":      {similarity(4, false), text("PLEASE SEND THE GATE"), true},
		"newest VDLM2":      {similarity(4, false), text("NEED A WHEELCHAIR"), true},
		"one row is enough": {similarity(1, false), text("PLEASE SEND THE GATE"), true},
		"too old":           {similarity(4, false), text("old message number one"), false},
		"line endings":      {similarity(4, false), text("PLEASE SEND THE GATE\r\n"), true},
		"different":         {similarity(4, false), text("0000 1111 2222"), false},
		"no text":           {similarity(4, false), text(""), false},
	})
}

// A shorter earlier message that DontFilterIfLonger lets past must not hide a
// later exact match.
func TestSimilarityKeepsLookingAfterAShorterMatch(t *testing.T) {
	newTestDB(t)
	storeACARS(t, "REQUEST GATE ASSIGNMENT NOW", "REQUEST GATE ASSIGNMENT NO")
	checkFilters(t, map[string]filterCase{
		"match behind a shorter one": {similarity(100, true), text("REQUEST GATE ASSIGNMENT NOW"), true},
		"only longer":                {similarity(100, true), text("REQUEST GATE ASSIGNMENT NOW1"), false},
	})
}

func TestSimilarityDatabaseErrorFollowsFilterOnFailure(t *testing.T) {
	openDB(t, "") // no tables, so the query fails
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
	newTestDB(t)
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
