package main

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"

	log "github.com/sirupsen/logrus"
)

const (
	FlightAwareRoot          = "https://flightaware.com/live/flight/"
	FlightAwarePhotos        = "https://www.flightaware.com/photos/aircraft/"
	WebhookUserAgent         = "github.com/WPTK-org/better-acars-processor"
	GoogleTranslateLink      = "https://translate.google.com/?sl=auto&tl=en&text=%s&op=translate"
	ACARSDramaTailNumberLink = "https://live.acarsdrama.com/tags/%s"
)

// altitude is a number of feet, or "ground" for an aircraft on the surface,
// which leaves it 0 and dropAbsent then removes it.
type altitude int64

func (a *altitude) UnmarshalJSON(b []byte) error {
	if string(b) == `"ground"` || string(b) == "null" {
		return nil
	}
	var feet float64
	if err := json.Unmarshal(b, &feet); err != nil {
		return err
	}
	*a = altitude(math.Round(feet))
	return nil
}

// dropAbsent removes the fields that FormatAsAPMessage made for values the
// service did not send, so that a missing number is not read as 0. source is
// the object the struct of type t was read from and prefix its key prefix.
func dropAbsent(m APMessage, t reflect.Type, prefix string, source map[string]json.RawMessage) {
	for i := range t.NumField() {
		field := t.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		value := string(source[name])
		ground := field.Type == reflect.TypeFor[altitude]() && value == `"ground"`
		if value != "" && value != "null" && !ground {
			continue
		}
		delete(m, prefix+"."+field.Name)
		if tag := field.Tag.Get("ap"); tag != "" {
			delete(m, ACARSProcessorPrefix+tag)
		}
	}
}

func (as AnnotateStep) Annotate(m APMessage) APMessage {
	annotators := []Annotator{
		as.ADSB,
		as.Tar1090,
	}
	for _, a := range annotators {
		if !a.Configured() {
			continue
		}
		nm, err := a.Annotate(m)
		if err != nil {
			log.Warn(Attention(fmt.Sprintf("%s: %s", a.Name(), err)))
		}
		m = MergeAPMessages(m, nm)
	}
	return m
}
