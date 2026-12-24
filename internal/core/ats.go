package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// CPDLC and ADS-C, the air traffic services messages, are read from the
// Airframes decoder's answer about the text, and from the libacars output the
// receiving decoder sends as arinc622 when the text does not say.

// atsMessage is what a CPDLC or ADS-C message says.
type atsMessage struct {
	// kindCPDLC or kindADSC.
	Kind  string
	Lines []string
	// A CPDLC reply of which WILCO or ROGER is the whole content.
	Acknowledgement bool
	Position        *Position

	// The rest is of a CPDLC message with a good checksum that reads one way, as
	// going the way it was sent: its number, the number it answers, the ground
	// station and the words of its elements. intact also says all of it was
	// read.
	Number, Reference *int
	Facility          string
	Elements          []string
	Intact            bool
}

// The element that is only a version number.
const versionLabel = "[versionnumber]"

// The way a message goes, by who sent its block.
var SentDirection = map[string]string{FromAircraft: "downlink", FromGroundStation: "uplink"}

var cpdlcFrom = map[string]string{"downlink": "from the aircraft", "uplink": "from air traffic control"}

// ReadATS reads a CPDLC or ADS-C message from the Airframes answer, which may
// be nil, or the arinc622 JSON, which may be empty. from is who sent the block.
func ReadATS(from string, airframes *AirframesResult, arinc622 string) (atsMessage, bool) {
	if airframes != nil && airframes.Decoded {
		if cpdlc, ok := airframes.Raw["cpdlc"].(map[string]any); ok {
			if m, ok := readCPDLC(from, cpdlc); ok {
				return m, true
			}
		}
	}
	return readLibacars(from, arinc622)
}

// cpdlcReading is one way of reading the bytes of a CPDLC message.
type cpdlcReading struct {
	Direction string `json:"direction"`
	MIN       *int   `json:"min"`
	MRN       *int   `json:"mrn"`
	Elements  []struct {
		Label string `json:"label"`
		Text  string `json:"text"`
	} `json:"elements"`
}

func (r cpdlcReading) texts() (texts []string) {
	for _, e := range r.Elements {
		if e.Label == versionLabel {
			e.Text = "CPDLC version " + e.Text
		}
		texts = append(texts, e.Text)
	}
	return texts
}

func readCPDLC(from string, raw map[string]any) (atsMessage, bool) {
	var c struct {
		cpdlcReading
		Kind        string        `json:"kind"`
		Facility    string        `json:"facility"`
		CRCOK       bool          `json:"crc_ok"`
		Complete    bool          `json:"complete"`
		Ambiguous   bool          `json:"ambiguous"`
		Alternative *cpdlcReading `json:"alternative"`
	}
	b, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(b, &c) != nil {
		return atsMessage{}, false
	}
	reading, other := c.cpdlcReading, c.Alternative
	// Some bytes read both as a message from the aircraft and as one to it.
	// Who sent the block settles that.
	if c.Ambiguous && other != nil {
		sent := SentDirection[from]
		if sent == other.Direction {
			reading, other = *other, &c.cpdlcReading
		}
		if sent == reading.Direction {
			other = nil
		}
	} else {
		other = nil
	}
	if len(reading.Elements) == 0 && (c.Kind == "message" || c.Kind == "") {
		return atsMessage{}, false
	}
	name := "CPDLC"
	if c.Kind != "message" && c.Kind != "" {
		name += " " + strings.ReplaceAll(c.Kind, "_", " ")
	}
	m := atsMessage{Kind: KindCPDLC}
	add := func(r cpdlcReading) {
		m.Lines = append(m.Lines, strings.TrimSpace(name+" "+cpdlcFrom[r.Direction]))
		if r.MRN != nil {
			m.Lines = append(m.Lines, fmt.Sprintf("In reply to message %d", *r.MRN))
		}
		m.Lines = append(m.Lines, r.texts()...)
	}
	add(reading)
	if other != nil {
		m.Lines = append(m.Lines, "or:")
		add(*other)
	}
	if !c.CRCOK {
		m.Lines = append(m.Lines, "(damaged: the checksum does not match)")
	}
	if c.CRCOK && other == nil && SentDirection[from] == reading.Direction {
		m.Number, m.Reference, m.Facility, m.Elements = reading.MIN, reading.MRN, c.Facility, reading.texts()
		m.Intact = c.Complete
	}
	m.Acknowledgement = m.Intact && isAcknowledgement(m.Elements)
	return m, true
}

func isAcknowledgement(elements []string) bool {
	return len(elements) == 1 && (elements[0] == "WILCO" || elements[0] == "ROGER")
}

type libacarsElement struct {
	ChoiceLabel string `json:"choice_label"`
	Data        any    `json:"data"`
}

type libacarsCPDLC struct {
	Header struct {
		MIN *int `json:"msg_id"`
		MRN *int `json:"msg_ref"`
	} `json:"header"`
	Down    *libacarsElement `json:"atc_downlink_msg_element_id"`
	DownSeq []struct {
		Element libacarsElement `json:"atc_downlink_msg_element_id"`
	} `json:"atc_downlink_msg_element_id_seq"`
	Up    *libacarsElement `json:"atc_uplink_msg_element_id"`
	UpSeq []struct {
		Element libacarsElement `json:"atc_uplink_msg_element_id"`
	} `json:"atc_uplink_msg_element_id_seq"`
}

func readLibacars(from, arinc622 string) (atsMessage, bool) {
	var l struct {
		CRCOK    bool   `json:"crc_ok"`
		Facility string `json:"gs_addr"`
		CPDLC    struct {
			Down *libacarsCPDLC `json:"atc_downlink_msg"`
			Up   *libacarsCPDLC `json:"atc_uplink_msg"`
		} `json:"cpdlc"`
		ADSC struct {
			Tags []map[string]json.RawMessage `json:"tags"`
		} `json:"adsc"`
	}
	if arinc622 == "" || json.Unmarshal([]byte(arinc622), &l) != nil {
		return atsMessage{}, false
	}
	message, direction := l.CPDLC.Down, "downlink"
	if message == nil {
		message, direction = l.CPDLC.Up, "uplink"
	}
	var m atsMessage
	switch {
	case message != nil:
		var elements []libacarsElement
		if message.Down != nil {
			elements = append(elements, *message.Down)
		}
		if message.Up != nil {
			elements = append(elements, *message.Up)
		}
		for _, e := range message.DownSeq {
			elements = append(elements, e.Element)
		}
		for _, e := range message.UpSeq {
			elements = append(elements, e.Element)
		}
		var texts []string
		for _, e := range elements {
			if e.ChoiceLabel != "" {
				texts = append(texts, libacarsText(e))
			}
		}
		if len(texts) == 0 {
			return atsMessage{}, false
		}
		m = atsMessage{Kind: KindCPDLC, Lines: []string{"CPDLC " + cpdlcFrom[direction]}}
		if l.CRCOK && SentDirection[from] == direction {
			m.Number, m.Reference, m.Facility, m.Elements = message.Header.MIN, message.Header.MRN, l.Facility, texts
			m.Intact = true
		}
		m.Acknowledgement = m.Intact && isAcknowledgement(texts)
		if ref := message.Header.MRN; ref != nil {
			m.Lines = append(m.Lines, fmt.Sprintf("In reply to message %d", *ref))
		}
		m.Lines = append(m.Lines, texts...)
	case len(l.ADSC.Tags) > 0:
		m = atsMessage{Kind: KindADSC, Lines: []string{"ADS-C report from the aircraft"}}
		for _, tag := range l.ADSC.Tags {
			for name, value := range tag {
				// Projections and predicted routes say where it will be.
				if !strings.HasSuffix(name, "_report") && !strings.HasSuffix(name, "_event") {
					continue
				}
				var report struct {
					Latitude  *float64 `json:"lat"`
					Longitude *float64 `json:"lon"`
					Altitude  *int     `json:"alt"`
				}
				if json.Unmarshal(value, &report) != nil || report.Latitude == nil || report.Longitude == nil {
					continue
				}
				p := NewPosition(*report.Latitude, *report.Longitude, KindADSC)
				if p == nil {
					continue
				}
				line := fmt.Sprintf("Position: %.3f, %.3f", p.Latitude, p.Longitude)
				if report.Altitude != nil && possibleAltitude(float64(*report.Altitude)) {
					p.AltitudeFeet = report.Altitude
					line += fmt.Sprintf(", %d feet", *p.AltitudeFeet)
				}
				m.Lines = append(m.Lines, line)
				if l.CRCOK {
					m.Position = p
				}
			}
		}
	default:
		return atsMessage{}, false
	}
	if !l.CRCOK {
		m.Lines = append(m.Lines, "(damaged: the checksum does not match)")
	}
	return m, true
}

var placeholderForm = regexp.MustCompile(`\[[a-z]+\]`)

// libacarsText is an element's words with its value in them. libacars leaves
// some values out, such as altitudes, and those are said not to be shown.
func libacarsText(e libacarsElement) string {
	text := e.ChoiceLabel
	found := placeholderForm.FindAllString(text, -1)
	if value, ok := onlyValue(e.Data); ok && len(found) == 1 &&
		(found[0] == versionLabel || found[0] == "[freetext]" || found[0] == "[errorinformation]") {
		if text == versionLabel {
			value = "CPDLC version " + value
		}
		return strings.Replace(text, found[0], value, 1)
	}
	return placeholderForm.ReplaceAllStringFunc(text, func(p string) string {
		return "(" + strings.Trim(p, "[]") + " not shown)"
	})
}

// onlyValue is the single text or number in data.
func onlyValue(data any) (string, bool) {
	switch v := data.(type) {
	case string:
		return v, true
	case float64:
		return fmt.Sprint(v), true
	case map[string]any:
		if len(v) == 1 {
			for _, inner := range v {
				return onlyValue(inner)
			}
		}
	}
	return "", false
}

// The CPDLC application in a message's text, the only text worth decoding to
// know whether it is an acknowledgement.
const CPDLCApplication = ".AT1"

// isCPDLCAcknowledgement tells whether a message is a CPDLC reply with nothing
// but WILCO or ROGER in it.
func isCPDLCAcknowledgement(label, from, text, arinc622 string) bool {
	m, ok := ReadCPDLCMessage(label, from, text, arinc622)
	return ok && m.Acknowledgement
}

// ReadCPDLCMessage is readATS of a message's text, decoded only if it may be
// CPDLC.
func ReadCPDLCMessage(label, from, text, arinc622 string) (atsMessage, bool) {
	var result *AirframesResult
	if strings.Contains(text, CPDLCApplication) {
		// A message the decoder cannot read is left to libacars, and not dropped.
		if r, err := decodeAirframes(label, text); err == nil {
			result = &r
		}
	}
	return ReadATS(from, result, arinc622)
}
