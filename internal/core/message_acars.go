package core

import (
	"cmp"
	"encoding/json"
	"math"
	"strings"
	"time"

	"gorm.io/gorm"
)

func (a ACARSMessage) Name() string {
	return "ACARSMessage"
}

func (a ACARSMessage) GetDefaultFields() APMessage {
	example := 0.0
	m := WithoutOldNames(ACARSMessage{SignaldB: &example, NoiseLevel: &example}.AllFields())
	addExampleFacts(m)
	return m
}

// This is the format ACARSHub sends for ACARS messages
type ACARSMessage struct {
	// The database's own columns. A line has none of them: with one it could name
	// another message's row.
	gorm.Model           `json:"-"`
	ProcessingStartedAt  *time.Time `json:"-"`
	ProcessingFinishedAt *time.Time `json:"-"`
	Processed            bool       `json:"-" gorm:"index"`
	// Starts at which a send of it failed and was worth trying again.
	SendAttempts int `json:"-" ap:"-"`
	// The receivers that have it while it waits for another: the name of each, with a
	// space after it.
	SentTo string `json:"-" ap:"-"`
	// The line as received, kept only when a Forward receiver is configured.
	// Never read from the input.
	RawLine string `json:"-" ap:"-"`
	// MessageText as received, when normalizing changed it: the decoders need
	// its line endings.
	OriginalText string `json:"-" ap:"-"`

	// Worked out when the message is decoded, and stored so that a saved
	// message still has them.
	HasACARS bool   `json:"-"`
	Kind     string `json:"-" ap:"Kind"`
	From     string `json:"-" ap:"From" gorm:"column:direction"`
	Partial  bool   `json:"-" ap:"Partial"`
	// The Tag of the additional connection it came from.
	SourceTag string `json:"-" ap:"SourceTag"`

	// The rest of the struct is the actual message from ACARSHub
	FrequencyMHz float64 `json:"freq" ap:"FrequencyMHz"`
	Channel      int     `json:"channel"`
	ErrorCode    int     `json:"error"`
	// nil when the decoder sent no level: 0 dB is a level. The column has the name
	// the field had before.
	SignaldB  *float64 `json:"level" ap:"SignalLeveldB" gorm:"column:signald_bm"`
	Timestamp float64  `json:"timestamp"`
	// Of acarsdec, nil from the others. Not stored: a message that waits in the
	// database for a restart has none after it.
	NoiseLevel *float64 `json:"noise" ap:"NoiseLevel" gorm:"-"`
	App        struct {
		Name               string `json:"name"`
		Version            string `json:"ver"`
		Proxied            bool   `json:"proxied"`
		ProxiedBy          string `json:"proxied_by"`
		ACARSRouterVersion string `json:"acars_router_version"`
		ACARSRouterUUID    string `json:"acars_router_uuid"`
	} `json:"app" gorm:"embedded"`
	StationID        string   `json:"station_id" ap:"StationId"`
	ASSStatus        string   `json:"assstat"`
	Mode             string   `json:"mode" ap:"Mode"`
	Label            string   `json:"label" ap:"Label"`
	BlockID          string   `json:"block_id" ap:"BlockID"`
	Acknowledge      Ack      `json:"ack" gorm:"type:text"`
	AircraftTailCode string   `json:"tail" ap:"TailCode"`
	MessageText      string   `json:"text" ap:"MessageText"`
	MessageNumber    string   `json:"msgno" ap:"MessageNumber"`
	FlightNumber     string   `json:"flight" ap:"FlightNumber"`
	ICAO             string   `json:"icao" ap:"ICAO"`
	Sublabel         string   `json:"sublabel" ap:"Sublabel"`
	MFI              string   `json:"mfi" ap:"MFI"`
	More             bool     `json:"more"`
	Departure        string   `json:"depa" ap:"DepartureAirport"`
	Destination      string   `json:"dsta" ap:"DestinationAirport"`
	ETA              string   `json:"eta" ap:"ETA"`
	GateOut          string   `json:"gtout" ap:"GateOutTime"`
	WheelsOff        string   `json:"wloff" ap:"WheelsOffTime"`
	WheelsOn         string   `json:"wlin" ap:"WheelsOnTime"`
	GateIn           string   `json:"gtin" ap:"GateInTime"`
	Libacars         jsonText `json:"libacars" ap:"Libacars"`
}

// derive fills in the fields worked out from the rest of the message.
func (a *ACARSMessage) derive() {
	a.HasACARS = true
	a.Kind = KindACARS
	a.From = direction(a.BlockID, a.FlightNumber, a.MessageNumber)
	sequence := ""
	if len(a.MessageNumber) == 4 {
		sequence = a.MessageNumber[3:]
	}
	a.Partial = isPartial(a.ASSStatus, a.More) || endAlone(a.ASSStatus, a.More, a.From, sequence, cmp.Or(a.OriginalText, a.MessageText))
}

// UnmarshalJSON accepts a number for the fields that some decoders send as one.
func (a *ACARSMessage) UnmarshalJSON(b []byte) error {
	type plain ACARSMessage
	// These shadow the fields of the same name in the message.
	decoded := struct {
		*plain
		AircraftTailCode flexString `json:"tail"`
		MessageNumber    flexString `json:"msgno"`
		ICAO             flexICAO   `json:"icao"`
		// acarsdec's name for "more": the block ends as one that others follow.
		End bool `json:"end"`
	}{plain: (*plain)(a)}
	if err := json.Unmarshal(b, &decoded); err != nil {
		return err
	}
	a.AircraftTailCode = string(decoded.AircraftTailCode)
	a.MessageNumber = string(decoded.MessageNumber)
	a.ICAO = string(decoded.ICAO)
	a.More = a.More || decoded.End
	a.MessageText, a.OriginalText = normalized(a.MessageText)
	a.derive()
	return nil
}

func (a ACARSMessage) Prepare() APMessage {
	m, _ := a.prepare()
	return m
}

func (a ACARSMessage) prepare() (APMessage, Sighting) {
	result := a.AllFields()
	seen := SightingOf(result)
	// Only messages from additional connections have a tag.
	if a.SourceTag == "" {
		delete(result, a.Name()+".SourceTag")
		delete(result, ACARSProcessorPrefix+"SourceTag")
	}
	SelectFields(result, Settings.ACARSHub.ACARS.SelectedFields)
	return result, seen
}

// AllFields is the message with every field, selected or not.
func (a ACARSMessage) AllFields() (result APMessage) {
	// Chop off leading periods
	a.AircraftTailCode, _ = strings.CutPrefix(a.AircraftTailCode, ".")
	result = FormatAsAPMessage(a, a.Name())

	millis := int64(math.Round(a.Timestamp * 1000))
	addCommonFields(result, a.AircraftTailCode, a.MessageText, int64(a.Timestamp), millis)
	result[ACARSProcessorPrefix+"FrequencyHz"] = int(math.Round(a.FrequencyMHz * 1000000))
	result[ACARSProcessorPrefix+"ARINC622"] = a.arinc622()
	AddDecoding(result, Translate(a.Label, cmp.Or(a.OriginalText, a.MessageText), a.From, a.arinc622()))
	return result
}

// arinc622 is the CPDLC or ADS-C part of the libacars output, if any.
func (a ACARSMessage) arinc622() string {
	var libacars struct {
		ARINC622 json.RawMessage `json:"arinc622"`
	}
	// No libacars data, or none of this kind, leaves it empty.
	_ = json.Unmarshal([]byte(a.Libacars), &libacars)
	return string(libacars.ARINC622)
}

func (a *ACARSMessage) Acknowledgement() bool {
	return isCPDLCAcknowledgement(a.Label, a.From, cmp.Or(a.OriginalText, a.MessageText), a.arinc622())
}

func (a *ACARSMessage) Summary() Summary {
	return Summary{"acars", a.Kind, blockStatus(a.ASSStatus, a.More, a.Partial), a.Label, a.MessageText, a.Partial, a.ASSStatus == "", blockName(a.AircraftTailCode, a.Label, a.MessageNumber), receivedTime(a.Timestamp, 0)}
}

func (a *ACARSMessage) Row() row {
	return row{RowRef{ID: a.ID}, &a.ID, &a.CreatedAt, &a.ProcessingStartedAt, &a.ProcessingFinishedAt, &a.Processed, &a.SendAttempts, &a.SentTo, &a.RawLine}
}

func (a *ACARSMessage) Restore() {
	if a.Kind == "" {
		a.derive()
	}
}
