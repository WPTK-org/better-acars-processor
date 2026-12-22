package main

import (
	"strings"
	"time"
)

// Message is a decoded message of either kind: *ACARSMessage or *VDLM2Message.
// What differs between the kinds is behind it.
type Message interface {
	// Prepare makes the fields the steps work on.
	Prepare() APMessage
	// prepare also says where the message puts its aircraft.
	prepare() (APMessage, sighting)
	// acknowledgement tells whether it is a CPDLC WILCO or ROGER and no more.
	acknowledgement() bool
	// summary is what intake and the log need to know.
	summary() summary
	// row is the message as saved in the database.
	row() row
	// restore fills in what a row saved by an earlier release lacks.
	restore()
	// identity names the aircraft and flight, whatever fields are selected.
	identity() identity
}

type summary struct {
	source, kind, status, label, text string
	partial                           bool
	// block names the aircraft's block, so that copies of it can be told, and is
	// empty when the message does not say enough.
	block string
	// at is when the message was received, zero if it does not say.
	at time.Time
}

// row is a message's saved row. The pointers are to the message's own fields.
type row struct {
	// ref.id is 0 for a message that was not saved.
	ref               rowRef
	created           *time.Time
	started, finished *time.Time
	processed         *bool
	sendAttempts      *int
	raw               *string
}

// rowRef names a saved message.
type rowRef struct {
	vdlm2 bool
	id    uint
}

// empty is a message of the referred kind, to read a row into.
func (r rowRef) empty() Message {
	if r.vdlm2 {
		return &VDLM2Message{}
	}
	return &ACARSMessage{}
}

// APMessageQeueueItem is a message on its way through the steps.
type APMessageQeueueItem struct {
	Message Message
	APMessage
	// The line the message came from, as received.
	Raw []byte
	// When this run received the message. Zero for one that may wait: it was
	// left over from an earlier run or send attempt, or a replay reads it.
	since time.Time
	// From before SelectedFields.
	seen sighting
}

// newItem prepares a message to go through the steps.
func newItem(message Message) APMessageQeueueItem {
	m, seen := message.prepare()
	return APMessageQeueueItem{Message: message, APMessage: m, seen: seen}
}

// addCommonFields adds what both kinds have, from each kind's own values.
// blockName is summary.block: aircraft, label and message number.
func blockName(tail, label, number string) string {
	if tail == "" || number == "" {
		return ""
	}
	return tail + "/" + label + "/" + number
}

func addCommonFields(m APMessage, tail, text string, seconds, millis int64) {
	// Sometimes tail numbers lead with periods, chop them off
	m[ACARSProcessorPrefix+"TailCode"] = strings.TrimLeft(tail, ".")
	// Photos are looked up after the filters, not for every message.
	m[ACARSProcessorPrefix+"ThumbnailLink"] = ""
	m[ACARSProcessorPrefix+"ImageLink"] = ""
	addLinks(m, tail, text)
	m[ACARSProcessorPrefix+"UnixTimestamp"] = seconds
	m[ACARSProcessorPrefix+"UnixTimestampMs"] = millis
	m[ACARSProcessorPrefix+"ReceivedAtISO8601"] = receivedAt(millis)
	addOldNames(m)
}

// identity is what names a message's aircraft and flight.
type identity struct{ tail, flight, icao string }

func (a *ACARSMessage) identity() identity {
	return identity{a.AircraftTailCode, a.FlightNumber, a.ICAO}
}

func (v *VDLM2Message) identity() identity {
	acars := v.VDL2.AVLC.ACARS
	return identity{acars.Registration, acars.FlightNumber, v.ICAO}
}
