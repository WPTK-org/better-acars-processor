package main

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// What common ACARS labels are for. Labels are defined in ARINC 620, which is
// not free to read, and airlines use some as they like, so treat these as a
// guide.
var labelDescriptions = map[string]string{
	"_d": "Demand mode, no content", "Q0": "Link test", "SQ": "Ground station squitter",
	"H1": "Message to or from an aircraft system", "SA": "Media advisory (link change)",
	"5U": "Weather request", "5Z": "Airline designated downlink", "80": "Airline defined downlink",
	"54": "Voice contact request", "C1": "Uplink to the cockpit printer", ":;": "Frequency change",
	"A1": "Oceanic clearance", "A3": "Departure clearance", "A6": "ADS-C uplink", "A9": "ATIS delivery",
	"AA": "CPDLC uplink", "B1": "Oceanic clearance request", "B2": "Oceanic clearance readback",
	"B3": "Departure clearance request", "B6": "ADS-C downlink", "B9": "ATIS request", "BA": "CPDLC downlink",
	"Q1": "Departure and arrival report", "Q2": "Estimated arrival report", "QA": "Out and fuel report",
	"QB": "Off report", "QC": "On report", "QD": "In and fuel report", "QE": "Out, fuel and destination report",
	"QF": "Off and destination report", "QG": "Out and return in report", "QH": "Out report",
	"QK": "Landing report", "QL": "Arrival report", "QN": "Diversion report", "QP": "Out report",
	"QQ": "Off report", "QR": "On report", "QS": "In report", "QT": "Out and return in report",
}

// Names for sets of labels, given in a list of labels as group:NAME.
var labelGroups = map[string][]string{
	// Carry no content.
	"link": {"_d", "Q0", "SQ"},
	// Out, off, on and in reports.
	"oooi": {"Q1", "QA", "QB", "QC", "QD", "QE", "QF", "QG", "QH", "QK", "QL", "QP", "QQ", "QR", "QS", "QT"},
	// Clearances, ATIS, CPDLC and ADS-C.
	"atc": {"A1", "A3", "A6", "A9", "AA", "B1", "B2", "B3", "B6", "B9", "BA"},
	// Where crews' own words were mostly seen on one receiver.
	"freetext": {"30", "41", "4R", "5Z", "80", "81"},
}

const labelGroupPrefix = "group:"

// hasLabel reports whether label is in list, whose entries are labels and
// groups.
func hasLabel(list []string, label string) bool {
	label = normalLabel(label)
	return slices.ContainsFunc(list, func(entry string) bool {
		if name, group := strings.CutPrefix(entry, labelGroupPrefix); group {
			return slices.Contains(labelGroups[name], label)
		}
		return normalLabel(entry) == label
	})
}

// checkLabels reports groups there are none of.
func checkLabels(list []string) error {
	for _, entry := range list {
		if name, group := strings.CutPrefix(entry, labelGroupPrefix); group && labelGroups[name] == nil {
			return fmt.Errorf("there is no label group %q, use one of %s", name, strings.Join(slices.Sorted(maps.Keys(labelGroups)), ", "))
		}
	}
	return nil
}

// LabelAnnotator says what a message's label is for.
type LabelAnnotator struct {
	// Add LabelDescription to messages whose label is known.
	Enabled bool `json:",omitempty" jsonschema:"default=false" default:"true"`
	// Your own descriptions by label, which add to or replace the built-in ones.
	Descriptions map[string]string `json:",omitempty"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

type labelFields struct {
	LabelDescription string `ap:"LabelDescription"`
}

func (a LabelAnnotator) Name() string { return reflect.TypeOf(a).Name() }

func (a LabelAnnotator) Configured() bool { return a.Enabled }

func (a LabelAnnotator) info() moduleInfo {
	return moduleInfo{block: "Label", required: []string{"Enabled"}, fields: []fieldSetting{{"SelectedFields", a.SelectedFields}}}
}

func (a LabelAnnotator) samples() []any { return []any{labelFields{}} }

func (a LabelAnnotator) GetDefaultFields() []string { return fieldNames(a.Name(), a.samples()...) }

func (a LabelAnnotator) Annotate(_ *store, m APMessage) (APMessage, error) {
	label := GetAPMessageCommonFieldAsString(m, "Label")
	description, ok := a.Descriptions[label]
	if !ok {
		if description, ok = a.Descriptions[normalLabel(label)]; !ok {
			description, ok = labelDescriptions[normalLabel(label)]
		}
	}
	if !ok {
		return APMessage{}, nil
	}
	added := FormatAsAPMessage(labelFields{description}, a.Name())
	selectFields(added, a.SelectedFields)
	return added, nil
}
