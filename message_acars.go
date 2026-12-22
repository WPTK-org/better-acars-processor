package main

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

func (a ACARSMessage) Name() string {
	return "ACARSMessage"
}

func (a ACARSMessage) GetDefaultFields() APMessage {
	return ACARSMessage{}.Prepare()
}

// This is the format ACARSHub sends for ACARS messages
type ACARSMessage struct {
	gorm.Model
	ProcessingStartedAt  time.Time
	ProcessingFinishedAt time.Time
	Processed            bool `gorm:"index"`

	// Worked out when the message is decoded, and stored so that a saved
	// message still has them.
	HasACARS bool   `json:"-"`
	Kind     string `json:"-" ap:"Kind"`
	From     string `json:"-" ap:"From" gorm:"column:direction"`
	Partial  bool   `json:"-" ap:"Partial"`

	// The rest of the struct is the actual message from ACARSHub
	FrequencyMHz float64 `json:"freq" ap:"FrequencyMHz"`
	Channel      int     `json:"channel"`
	ErrorCode    int     `json:"error"`
	SignaldBm    float64 `json:"level" ap:"SignalLeveldBm"`
	Timestamp    float64 `json:"timestamp"`
	App          struct {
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
	a.Kind = kindACARS
	a.From = direction(a.BlockID, a.FlightNumber, a.MessageNumber)
	// acarsdec's "end" says nothing about this; only the status does.
	a.Partial = isPartial(a.ASSStatus, false)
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
	}{plain: (*plain)(a)}
	if err := json.Unmarshal(b, &decoded); err != nil {
		return err
	}
	a.AircraftTailCode = string(decoded.AircraftTailCode)
	a.MessageNumber = string(decoded.MessageNumber)
	a.ICAO = string(decoded.ICAO)
	a.derive()
	return nil
}

func (a ACARSMessage) Prepare() (result APMessage) {
	// Chop off leading periods
	a.AircraftTailCode, _ = strings.CutPrefix(a.AircraftTailCode, ".")
	result = FormatAsAPMessage(a, a.Name())

	// Sometimes tail numbers lead with periods, chop them off
	result[ACARSProcessorPrefix+"TailCode"] = strings.TrimLeft(a.AircraftTailCode, ".")

	// Extra helper or common fields
	result[ACARSProcessorPrefix+"TrackingLink"] = FlightAwareRoot + a.AircraftTailCode
	result[ACARSProcessorPrefix+"PhotosLink"] = FlightAwarePhotos + a.AircraftTailCode
	// Photos are looked up after the filters, not for every message.
	result[ACARSProcessorPrefix+"ThumbnailLink"] = ""
	result[ACARSProcessorPrefix+"ImageLink"] = ""
	result[ACARSProcessorPrefix+"TranslateLink"] = fmt.Sprintf(GoogleTranslateLink, url.QueryEscape(a.MessageText))
	result[ACARSProcessorPrefix+"ACARSDramaTailNumberLink"] = fmt.Sprintf(ACARSDramaTailNumberLink, a.AircraftTailCode)
	result[ACARSProcessorPrefix+"UnixTimestamp"] = int64(a.Timestamp)
	millis := int64(math.Round(a.Timestamp * 1000))
	result[ACARSProcessorPrefix+"UnixTimestampMs"] = millis
	result[ACARSProcessorPrefix+"ReceivedAtISO8601"] = receivedAt(millis)
	result[ACARSProcessorPrefix+"FrequencyHz"] = int(math.Round(a.FrequencyMHz * 1000000))
	var libacars struct {
		ARINC622 json.RawMessage `json:"arinc622"`
	}
	// No libacars data, or none of this kind, leaves it empty.
	_ = json.Unmarshal([]byte(a.Libacars), &libacars)
	result[ACARSProcessorPrefix+"ARINC622"] = string(libacars.ARINC622)

	selectedFields := config.ACARSProcessorSettings.ACARSHub.ACARS.SelectedFields
	// Remove all but any selected fields
	if len(selectedFields) > 0 {
		for field := range result {
			if !slices.Contains(selectedFields, field) {
				delete(result, field)
			}
		}
	}
	return result
}
