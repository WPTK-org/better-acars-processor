package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// flexString reads a JSON string or number as text.
type flexString string

func (s *flexString) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(s))
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return errors.New("expected text or a number")
	}
	*s = flexString(n)
	return nil
}

// jsonText is a part of the message kept as compact JSON text.
type jsonText string

func (j *jsonText) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*j = ""
		return nil
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, b); err != nil {
		return err
	}
	*j = jsonText(compact.String())
	return nil
}

// flexICAO reads a 24-bit aircraft address, as hex text or a number, as six
// upper case hex digits. Anything else is read as unknown ("").
type flexICAO string

func (i *flexICAO) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*i = flexICAO(ICAOAddress(s))
		return nil
	}
	if n, err := strconv.ParseUint(string(b), 10, 24); err == nil {
		*i = flexICAO(fmt.Sprintf("%06X", n))
	}
	return nil
}

// ICAOAddress returns s in upper case if it is six hex digits, and "" if not.
func ICAOAddress(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) != 6 || strings.Trim(s, "0123456789ABCDEF") != "" {
		return ""
	}
	return s
}

// The values of the Kind field. A frame that carries nothing has no kind.
const (
	KindACARS = "ACARS"
	KindCPDLC = "CPDLC"
	KindADSC  = "ADS-C"
	kindXID   = "XID"
	kindX25   = "X25"
)

var MessageKinds = []string{KindACARS, KindCPDLC, KindADSC, kindXID, kindX25}

// The values of the From field.
const (
	FromAircraft      = "Aircraft"
	FromGroundStation = "Ground station"
)

// direction tells who sent a block: aircraft number theirs with a digit and
// ground stations with a letter. Without a block ID, only aircraft send both a
// flight and a message number.
func direction(blockID, flight, messageNumber string) string {
	if blockID != "" {
		switch r := rune(blockID[0]); {
		case unicode.IsDigit(r):
			return FromAircraft
		case unicode.IsLetter(r):
			return FromGroundStation
		}
	}
	if flight != "" && messageNumber != "" {
		return FromAircraft
	}
	return FromGroundStation
}

const outOfSequence = "out of sequence"

// isPartial tells whether a block's text is less than a whole message, from the
// reassembly status and, without a usable status, the "more blocks" flag.
func isPartial(status string, more bool) bool {
	switch status {
	case "in progress", "duplicate", outOfSequence:
		return true
	case "complete":
		return false
	}
	return more
}

// Characters that the first of several blocks has at least.
// shortcut: seen on one receiver; ask acars_router to pass the reassembly status
// on, and drop this, if a network has shorter ones.
const firstBlockLength = 190

// endAlone tells whether a block without a status is the last of several that
// were not joined: joined, it would have the text of the first one too. sequence
// is the letter that numbers an aircraft's blocks, from A.
func endAlone(status string, more bool, from, sequence, text string) bool {
	return status == "" && !more && from == FromAircraft && sequence > "A" && len(text) < firstBlockLength
}

// blockStatus is the status a block is kept or dropped by. The end of a message
// that endAlone found is out of sequence, though the decoder did not say so.
func blockStatus(status string, more, partial bool) string {
	if status == "" && partial && !more {
		return outOfSequence
	}
	return status
}

// x25Kind names what the decoder found in an X.25 packet.
func x25Kind(x25 jsonText) string {
	var tree any
	if err := json.Unmarshal([]byte(x25), &tree); err != nil {
		return kindX25
	}
	found := map[string]bool{}
	var walk func(any)
	walk = func(node any) {
		switch n := node.(type) {
		case []any:
			for _, v := range n {
				walk(v)
			}
		case map[string]any:
			for key, v := range n {
				// "err" means the decoder could not read it.
				if object, ok := v.(map[string]any); !ok || object["err"] != true {
					switch {
					case strings.HasPrefix(key, "cpdlc"):
						found[KindCPDLC] = true
					case strings.HasPrefix(key, "adsc"):
						found[KindADSC] = true
					}
				}
				walk(v)
			}
		}
	}
	walk(tree)
	for _, kind := range []string{KindCPDLC, KindADSC} {
		if found[kind] {
			return kind
		}
	}
	return kindX25
}
