package main

import (
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
)

type VDLM2 struct {
}

func (v VDLM2Message) Name() string {
	return "VDLM2Message"
}

func (v VDLM2Message) GetDefaultFields() APMessage {
	return VDLM2Message{}.Prepare()
}

// This is the format VDLM2Hub sends
type VDLM2Message struct {
	gorm.Model
	ProcessingStartedAt  time.Time
	ProcessingFinishedAt time.Time
	Processed            bool `gorm:"index"`
	// Worked out when the message is decoded, and stored so that a saved
	// message still has them.
	HasACARS bool   `json:"-"`
	Kind     string `json:"-" ap:"Kind"`
	From     string `json:"-" ap:"From" gorm:"column:direction"`
	ICAO     string `json:"-" ap:"ICAO"`
	Partial  bool   `json:"-" ap:"Partial"`
	// The rest of the struct is the actual message from ACARSHub
	VDL2 struct {
		App struct {
			Name               string `json:"name"`
			Version            string `json:"ver"`
			Proxied            bool   `json:"proxied"`
			ProxiedBy          string `json:"proxied_by"`
			ACARSRouterVersion string `json:"acars_router_version"`
			ACARSRouterUUID    string `json:"acars_router_uuid"`
		} `json:"app" gorm:"embedded"`
		AVLC struct {
			CR          string `json:"cr"`
			Destination struct {
				Address string `json:"addr"`
				Type    string `json:"type"`
			} `json:"dst" gorm:"embedded"`
			FrameType string `json:"frame_type"`
			Source    struct {
				Address string `json:"addr"`
				Type    string `json:"type"`
				Status  string `json:"status"`
			} `json:"src" gorm:"embedded"`
			RSequence int  `json:"rseq"`
			SSequence int  `json:"sseq"`
			Poll      bool `json:"poll"`
			ACARS     struct {
				Error                 bool     `json:"err"`
				CRCOK                 bool     `json:"crc_ok"`
				More                  bool     `json:"more"`
				Registration          string   `json:"reg" ap:"TailCode"`
				Mode                  string   `json:"mode"  ap:"Mode"`
				Label                 string   `json:"label"  ap:"Label"`
				BlockID               string   `json:"blk_id" ap:"BlockID"`
				Acknowledge           Ack      `json:"ack" gorm:"type:text"`
				FlightNumber          string   `json:"flight" ap:"FlightNumber"`
				MessageNumber         string   `json:"msg_num"`
				MessageNumberSequence string   `json:"msg_num_seq"`
				MessageText           string   `json:"msg_text" ap:"MessageText"`
				Sublabel              string   `json:"sublabel" ap:"Sublabel"`
				MFI                   string   `json:"mfi" ap:"MFI"`
				ReassemblyStatus      string   `json:"reassembly"`
				ARINC622              jsonText `json:"arinc622" ap:"ARINC622"`
			} `json:"acars" gorm:"embedded"`
			XID jsonText `json:"xid" ap:"XID"`
			X25 jsonText `json:"x25" ap:"X25"`
		} `json:"avlc" gorm:"embedded"`
		BurstLengthOctets    int     `json:"burst_len_octets"`
		FrequencyHz          int     `json:"freq" ap:"FrequencyHz"`
		Index                int     `json:"idx"`
		FrequencySkew        float64 `json:"freq_skew"`
		HDRBitsFixed         int     `json:"hdr_bits_fixed"`
		NoiseLevel           float64 `json:"noise_level" ap:"NoiseLevel"`
		OctetsCorrectedByFEC int     `json:"octets_corrected_by_fec"`
		SignalLevel          float64 `json:"sig_level" ap:"SignalLeveldBm"`
		Station              string  `json:"station" ap:"StationId"`
		Timestamp            struct {
			UnixTimestamp int64 `json:"sec" ap:"UnixTimestamp"`
			Microseconds  int64 `json:"usec"`
		} `json:"t" gorm:"embedded"`
	} `json:"vdl2" gorm:"embedded"`
}

// UnmarshalJSON decodes the message and works out what it is.
func (v *VDLM2Message) UnmarshalJSON(b []byte) error {
	type plain VDLM2Message
	if err := json.Unmarshal(b, (*plain)(v)); err != nil {
		return err
	}
	var present struct {
		VDL2 struct {
			AVLC struct {
				ACARS json.RawMessage `json:"acars"`
			} `json:"avlc"`
		} `json:"vdl2"`
	}
	if err := json.Unmarshal(b, &present); err != nil {
		return err
	}
	acars := present.VDL2.AVLC.ACARS
	v.HasACARS = len(acars) > 0 && string(acars) != "null"
	v.derive()
	return nil
}

// derive fills in the fields worked out from the rest of the message.
func (v *VDLM2Message) derive() {
	avlc := &v.VDL2.AVLC
	switch {
	case v.HasACARS:
		v.Kind = kindACARS
	case avlc.X25 != "":
		v.Kind = x25Kind(avlc.X25)
	case avlc.XID != "":
		v.Kind = kindXID
	}
	switch avlc.Source.Type {
	case "Aircraft":
		v.From = fromAircraft
	case "Ground station":
		v.From = fromTower
	default:
		v.From = direction(avlc.ACARS.BlockID, avlc.ACARS.FlightNumber, avlc.ACARS.MessageNumber)
	}
	switch {
	case avlc.Source.Type == "Aircraft":
		v.ICAO = icaoAddress(avlc.Source.Address)
	case avlc.Destination.Type == "Aircraft":
		v.ICAO = icaoAddress(avlc.Destination.Address)
	}
	v.Partial = isPartial(avlc.ACARS.ReassemblyStatus, avlc.ACARS.More)
}

func (v VDLM2Message) Prepare() (result APMessage) {
	// Chop off leading periods
	v.VDL2.AVLC.ACARS.Registration, _ = strings.CutPrefix(v.VDL2.AVLC.ACARS.Registration, ".")
	result = FormatAsAPMessage(v, v.Name())

	// Sometimes tail numbers lead with periods, chop them off
	result[ACARSProcessorPrefix+"TailCode"] = strings.TrimPrefix(v.VDL2.AVLC.ACARS.Registration, ".")

	// Extra helper or common fields
	result[ACARSProcessorPrefix+"TrackingLink"] = FlightAwareRoot + v.VDL2.AVLC.ACARS.Registration
	result[ACARSProcessorPrefix+"PhotosLink"] = FlightAwarePhotos + v.VDL2.AVLC.ACARS.Registration
	// Photos are looked up after the filters, not for every message.
	result[ACARSProcessorPrefix+"ThumbnailLink"] = ""
	result[ACARSProcessorPrefix+"ImageLink"] = ""
	result[ACARSProcessorPrefix+"TranslateLink"] = fmt.Sprintf(GoogleTranslateLink, url.QueryEscape(v.VDL2.AVLC.ACARS.MessageText))
	result[ACARSProcessorPrefix+"ACARSDramaTailNumberLink"] = fmt.Sprintf(ACARSDramaTailNumberLink, v.VDL2.AVLC.ACARS.Registration)
	result[ACARSProcessorPrefix+"UnixTimestamp"] = int64(v.VDL2.Timestamp.UnixTimestamp)
	at := v.VDL2.Timestamp
	millis := at.UnixTimestamp*1000 + at.Microseconds/1000
	result[ACARSProcessorPrefix+"UnixTimestampMs"] = millis
	result[ACARSProcessorPrefix+"ReceivedAtISO8601"] = receivedAt(millis)
	result[ACARSProcessorPrefix+"FrequencyMHz"] = float64(v.VDL2.FrequencyHz) / 1000000
	result[ACARSProcessorPrefix+"MessageNumber"] = v.VDL2.AVLC.ACARS.MessageNumber + v.VDL2.AVLC.ACARS.MessageNumberSequence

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
