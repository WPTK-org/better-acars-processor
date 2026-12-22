package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"reflect"
)

// RedactStep takes out of a message what could name a person or an aircraft.
// Only a short list of fields is left, so everything else is gone, whatever
// added it: the source, an annotator or a decoder. It applies to what this and
// later steps send.
type RedactStep struct {
	// Redact messages that pass this step's filters, after its annotators. The message text is removed.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"true"`
	// What happens to the tail code, flight number and ICAO address: remove (the default), or hash, which puts the same made-up value for the same aircraft.
	Identifiers string `json:",omitempty" jsonschema:"default=remove,enum=remove,enum=hash" default:"remove"`
	// Secret for hash, at least 16 characters, so that the values cannot be worked out from the list of aircraft. May be file:PATH.
	Salt string `json:",omitempty"`
}

// Shortest Salt taken.
const saltLength = 16

func (r RedactStep) Name() string { return reflect.TypeOf(r).Name() }

func (r RedactStep) Configured() bool { return r.Enabled }

func (r RedactStep) info() moduleInfo {
	info := moduleInfo{block: "Redact", required: []string{"Enabled"}}
	fail := func(format string, args ...any) {
		info.problems = append(info.problems, fmt.Errorf("Redact: "+format, args...))
	}
	// Someone who set these expects redaction.
	if !r.Enabled && !reflect.ValueOf(r).IsZero() {
		fail("it has settings but Enabled is not set")
	}
	if r.Identifiers != "" && r.Identifiers != "remove" && r.Identifiers != "hash" {
		fail("Identifiers %q is not remove or hash", r.Identifiers)
	}
	if r.Identifiers == "hash" && len(r.Salt) < saltLength {
		fail("hash needs a Salt of at least %d characters", saltLength)
	}
	return info
}

func (r *RedactStep) secrets() []secretSetting { return []secretSetting{{"Salt", &r.Salt}} }

// The only fields a redacted message keeps as they are: none of them can hold
// anything from the text or name the aircraft. A value of another type than the
// program makes is dropped.
func safeFields(m APMessage) APMessage {
	out := APMessage{}
	for _, name := range []string{"UnixTimestamp", "UnixTimestampMs", "FrequencyMHz", "FrequencyHz"} {
		switch v := m[ACARSProcessorPrefix+name].(type) {
		case int, int64, float64:
			out[ACARSProcessorPrefix+name] = v
		}
	}
	// Short values the program sets, or a label.
	for name, most := range map[string]int{"Label": 2, "From": 8, "Kind": 5, "ReceivedAtISO8601": 35, "LabelDescription": 80} {
		if v, ok := m[ACARSProcessorPrefix+name].(string); ok && len(v) <= most {
			out[ACARSProcessorPrefix+name] = v
		}
	}
	return out
}

// Fields a redacted message has even when empty, so that templates naming them
// print nothing.
var emptiedFields = []string{"TailCode", "FlightNumber", "ICAO", "MessageText", "TrackingLink", "PhotosLink",
	"ACARSDramaTailNumberLink", "TranslateLink", "ThumbnailLink", "ImageLink"}

// apply returns the redacted copy of m.
func (r RedactStep) apply(m APMessage) APMessage {
	out := safeFields(m)
	for _, name := range emptiedFields {
		out[ACARSProcessorPrefix+name] = ""
	}
	tail := GetAPMessageCommonFieldAsString(m, "TailCode")
	flight := GetAPMessageCommonFieldAsString(m, "FlightNumber")
	icao := GetAPMessageCommonFieldAsString(m, "ICAO")
	if r.Identifiers == "hash" {
		for name, value := range map[string]string{
			"TailCode": NormalizeAircraftRegistration(tail), "FlightNumber": upperTrimmed(flight), "ICAO": icaoAddress(icao),
		} {
			if value != "" {
				out[ACARSProcessorPrefix+name] = r.hash(name, value)
			}
		}
	}
	return out
}

func (r RedactStep) hash(kind, value string) string {
	mac := hmac.New(sha256.New, []byte(r.Salt))
	mac.Write([]byte(kind + "\x00" + value))
	return hex.EncodeToString(mac.Sum(nil)[:6])
}
