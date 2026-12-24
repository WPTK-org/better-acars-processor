package core

import (
	"math"
	"strings"
	"time"
)

// Message is a decoded message of either kind: *ACARSMessage or *VDLM2Message.
// What differs between the kinds is behind it.
type Message interface {
	// Prepare makes the fields the steps work on.
	Prepare() APMessage
	// prepare also says where the message puts its aircraft.
	prepare() (APMessage, Sighting)
	// Acknowledgement tells whether it is a CPDLC WILCO or ROGER and no more.
	Acknowledgement() bool
	// Summary is what intake and the log need to know.
	Summary() Summary
	// Row is the message as saved in the database.
	Row() row
	// Restore fills in what a row saved by an earlier release lacks.
	Restore()
	// Identity names the aircraft and flight, whatever fields are selected.
	Identity() Identity
}

type Summary struct {
	Source, Kind, Status, Label, Text string
	Partial                           bool
	// NoStatus is set when the decoder gave the block no status. Status may
	// still say what was found out about it.
	NoStatus bool
	// Block names the aircraft's block, so that copies of it can be told, and is
	// empty when the message does not say enough.
	Block string
	// At is when the message was received, zero if it does not say.
	At time.Time
}

// lastTime is the start of 9999-12-31 UTC, in seconds. JSON has no time after
// that year, whatever the zone.
const lastTime = 253402214400

// receivedTime is the time a decoder gave, zero when it gave none or one that
// cannot be, such as milliseconds where seconds belong.
func receivedTime(seconds float64, micros int64) time.Time {
	if seconds <= 0 || seconds >= lastTime {
		return time.Time{}
	}
	return time.UnixMilli(int64(math.Round(seconds * 1000))).Add(time.Duration(min(max(micros, 0), 999_999)) * time.Microsecond)
}

// row is a message's saved row. The pointers are to the message's own fields.
type row struct {
	// Ref.id is 0 for a message that was not saved.
	Ref               RowRef
	ID                *uint
	Created           *time.Time
	Started, Finished **time.Time
	Processed         *bool
	SendAttempts      *int
	SentTo, Raw       *string
}

// RowRef names a saved message.
type RowRef struct {
	VDLM2 bool
	ID    uint
}

// Empty is a message of the referred kind, to read a row into.
func (r RowRef) Empty() Message {
	if r.VDLM2 {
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
	Since time.Time `json:"-" yaml:"-" ap:"-"`
	// From before SelectedFields.
	Seen Sighting `json:"-" yaml:"-" ap:"-"`
	// The database that has the message's row, if it was saved.
	SavedIn *Database `json:"-" yaml:"-" ap:"-"`
	// What happened to the message, step by step. Made with the item.
	Trace *Trace `json:"-" yaml:"-" ap:"-"`
}

// NewItem prepares a message to go through the steps.
func NewItem(message Message) APMessageQeueueItem {
	m, seen := message.prepare()
	return APMessageQeueueItem{Message: message, APMessage: m, Seen: seen, Trace: NewTrace()}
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
	m[ACARSProcessorPrefix+"ImageCredit"] = ""
	addLinks(m, tail, text)
	m[ACARSProcessorPrefix+"UnixTimestamp"] = seconds
	m[ACARSProcessorPrefix+"UnixTimestampMs"] = millis
	m[ACARSProcessorPrefix+"ReceivedAtISO8601"] = receivedAt(millis)
	AddOldNames(m)
}

// Identity is what names a message's aircraft, its flight, and who owns or
// flies it.
type Identity struct{ Tail, Flight, ICAO, Owner string }

func (a *ACARSMessage) Identity() Identity {
	return Identity{Tail: a.AircraftTailCode, Flight: a.FlightNumber, ICAO: a.ICAO}
}

func (v *VDLM2Message) Identity() Identity {
	acars := v.VDL2.AVLC.ACARS
	return Identity{Tail: acars.Registration, Flight: acars.FlightNumber, ICAO: v.ICAO}
}
