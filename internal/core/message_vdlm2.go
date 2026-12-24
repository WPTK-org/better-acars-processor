package core

import (
	"cmp"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"
)

func (v VDLM2Message) Name() string {
	return "VDLM2Message"
}

func (v VDLM2Message) GetDefaultFields() APMessage {
	// The names of what a message may have, so the level is given a value.
	example := VDLM2Message{}
	level := 0.0
	example.VDL2.SignalLevel = &level
	m := WithoutOldNames(example.AllFields())
	addExampleFacts(m)
	return m
}

// This is the format VDLM2Hub sends
type VDLM2Message struct {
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
	// The message text as received, when normalizing changed it: the decoders
	// need its line endings.
	OriginalText string `json:"-" ap:"-"`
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
			} `json:"dst" gorm:"embedded;embeddedPrefix:dst_"`
			FrameType string `json:"frame_type"`
			Source    struct {
				Address string `json:"addr"`
				Type    string `json:"type"`
				Status  string `json:"status"`
			} `json:"src" gorm:"embedded;embeddedPrefix:src_"`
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
		BurstLengthOctets    int      `json:"burst_len_octets"`
		FrequencyHz          int      `json:"freq" ap:"FrequencyHz"`
		Index                int      `json:"idx"`
		FrequencySkew        float64  `json:"freq_skew"`
		HDRBitsFixed         int      `json:"hdr_bits_fixed"`
		NoiseLevel           float64  `json:"noise_level" ap:"NoiseLevel"`
		OctetsCorrectedByFEC int      `json:"octets_corrected_by_fec"`
		SignalLevel          *float64 `json:"sig_level" ap:"SignalLeveldB"` // nil when the decoder sent none
		Station              string   `json:"station" ap:"StationId"`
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
	v.VDL2.AVLC.ACARS.MessageText, v.OriginalText = normalized(v.VDL2.AVLC.ACARS.MessageText)
	v.derive()
	return nil
}

// derive fills in the fields worked out from the rest of the message.
func (v *VDLM2Message) derive() {
	avlc := &v.VDL2.AVLC
	switch {
	case v.HasACARS:
		v.Kind = KindACARS
	case avlc.X25 != "":
		v.Kind = x25Kind(avlc.X25)
	case avlc.XID != "":
		v.Kind = kindXID
	}
	switch avlc.Source.Type {
	case "Aircraft":
		v.From = FromAircraft
	case "Ground station":
		v.From = FromGroundStation
	default:
		v.From = direction(avlc.ACARS.BlockID, avlc.ACARS.FlightNumber, avlc.ACARS.MessageNumber)
	}
	switch {
	case avlc.Source.Type == "Aircraft":
		v.ICAO = ICAOAddress(avlc.Source.Address)
	case avlc.Destination.Type == "Aircraft":
		v.ICAO = ICAOAddress(avlc.Destination.Address)
	}
	acars := avlc.ACARS
	v.Partial = isPartial(acars.ReassemblyStatus, acars.More) || endAlone(acars.ReassemblyStatus, acars.More, v.From, acars.MessageNumberSequence, cmp.Or(v.OriginalText, acars.MessageText))
}

func (v VDLM2Message) Prepare() APMessage {
	m, _ := v.prepare()
	return m
}

func (v VDLM2Message) prepare() (APMessage, Sighting) {
	result := v.AllFields()
	seen := SightingOf(result)
	SelectFields(result, Settings.ACARSHub.VDLM2.SelectedFields)
	return result, seen
}

// AllFields is the message with every field, selected or not.
func (v VDLM2Message) AllFields() (result APMessage) {
	// Chop off leading periods
	v.VDL2.AVLC.ACARS.Registration, _ = strings.CutPrefix(v.VDL2.AVLC.ACARS.Registration, ".")
	result = FormatAsAPMessage(v, v.Name())

	at := v.VDL2.Timestamp
	millis := at.UnixTimestamp*1000 + at.Microseconds/1000
	addCommonFields(result, v.VDL2.AVLC.ACARS.Registration, v.VDL2.AVLC.ACARS.MessageText, at.UnixTimestamp, millis)
	result[ACARSProcessorPrefix+"FrequencyMHz"] = float64(v.VDL2.FrequencyHz) / 1000000
	result[ACARSProcessorPrefix+"MessageNumber"] = v.VDL2.AVLC.ACARS.MessageNumber + v.VDL2.AVLC.ACARS.MessageNumberSequence
	acars := v.VDL2.AVLC.ACARS
	AddDecoding(result, Translate(acars.Label, cmp.Or(v.OriginalText, acars.MessageText), v.From, string(acars.ARINC622)))
	return result
}

func (v *VDLM2Message) Acknowledgement() bool {
	acars := v.VDL2.AVLC.ACARS
	return isCPDLCAcknowledgement(acars.Label, v.From, cmp.Or(v.OriginalText, acars.MessageText), string(acars.ARINC622))
}

func (v *VDLM2Message) Summary() Summary {
	acars := v.VDL2.AVLC.ACARS
	at := receivedTime(float64(v.VDL2.Timestamp.UnixTimestamp), v.VDL2.Timestamp.Microseconds)
	return Summary{"vdlm2", v.Kind, blockStatus(acars.ReassemblyStatus, acars.More, v.Partial), acars.Label, acars.MessageText, v.Partial, acars.ReassemblyStatus == "", blockName(acars.Registration, acars.Label, acars.MessageNumber+acars.MessageNumberSequence), at}
}

func (v *VDLM2Message) Row() row {
	return row{RowRef{VDLM2: true, ID: v.ID}, &v.ID, &v.CreatedAt, &v.ProcessingStartedAt, &v.ProcessingFinishedAt, &v.Processed, &v.SendAttempts, &v.SentTo, &v.RawLine}
}

func (v *VDLM2Message) Restore() {
	if v.Kind == "" {
		// Rows from v2.0.3 do not say whether there was ACARS data.
		acars := v.VDL2.AVLC.ACARS
		v.HasACARS = acars.Label != "" || acars.MessageText != "" || acars.Registration != ""
		v.derive()
	}
}
