package core

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// What common ACARS labels are for. Labels are defined in ARINC 620, which is
// not free to read, and airlines use some as they like, so treat these as a
// guide.
var labelDescriptions = map[string]string{
	"_d": "Demand mode, no content", "Q0": "Link test", "SQ": "Ground station squitter",
	"H1": "Message to or from an aircraft system", "SA": "Media advisory (link change)",
	"H2": "Weather observations from the aircraft", "HX": "Uplink that was not delivered", "MA": "Compressed message (MIAM)",
	"00": "Emergency report", "2S": "Weather request", "2U": "Weather", "4M": "Cargo information",
	"51": "Ground time request or answer", "52": "Ground time request", "54": "Voice contact request",
	"57": "Position report by the crew", "5D": "ATIS request", "5P": "Temporary suspension of ACARS",
	"5R": "Position report by the crew", "5U": "Weather request", "5V": "Data link switch advisory",
	"5Y": "Change to the estimated arrival", "5Z": "Airline designated downlink",
	"7A": "Engine data by the crew", "7B": "Message entered by the crew", "80": "Airline defined downlink",
	"C0": "Uplink to every cockpit printer", "C1": "Uplink to the cockpit printer", ":;": "Frequency change",
	"RA": "Command to the aircraft to send data", "RB": "Answer to a command from the ground",
	"M1": "Airline departure message", "M2": "Airline arrival message", "M3": "Airline return to ramp message",
	"M4": "Airline return from the air message", "S1": "Network statistics", "S2": "Radio performance report",
	"S3": "Avionics configuration report",

	"A0": "Logon to air traffic control data link, uplink",
	"A1": "Oceanic clearance", "A3": "Departure clearance", "A5": "Position report request", "A6": "ADS-C uplink",
	"A7": "Free text from air traffic control", "A8": "Departure slot", "A9": "ATIS delivery", "AA": "CPDLC uplink",
	"AB": "Terminal weather", "AC": "Pushback clearance", "AD": "Expected taxi clearance",
	"B0": "Logon to air traffic control data link", "B1": "Oceanic clearance request", "B2": "Oceanic clearance readback",
	"B3": "Departure clearance request", "B4": "Departure clearance readback", "B5": "Position report to air traffic control",
	"B6": "ADS-C downlink", "B7": "Free text to air traffic control", "B8": "Departure slot request", "B9": "ATIS request",
	"BA": "CPDLC downlink", "BB": "Terminal weather request", "BC": "Pushback clearance request",
	"BD": "Expected taxi clearance request",

	"Q1": "Departure and arrival report", "Q2": "Estimated arrival report", "Q3": "Clock update",
	"Q4": "Voice circuit busy", "Q5": "Unable to process the uplink", "Q6": "Change from voice to ACARS", "Q7": "Delay report",
	"QA": "Out and fuel report", "QB": "Off report", "QC": "On report", "QD": "In and fuel report",
	"QE": "Out, fuel and destination report", "QF": "Off and destination report", "QG": "Out and return in report",
	"QH": "Out report", "QK": "Landing report", "QL": "Arrival report", "QM": "Arrival information report",
	"QN": "Diversion report", "QP": "Out report", "QQ": "Off report", "QR": "On report", "QS": "In report",
	"QT": "Out and return in report",
}

// Labels 10 to 4Z are for each airline to use as it likes, and 81 to 8Z for
// its downlinks.
var (
	airlineLabel    = regexp.MustCompile(`^[1-4][0-9A-Z]$`)
	airlineDownlink = regexp.MustCompile(`^8[0-9A-Z]$`)
)

// LabelDescription says what a label is for, or "".
func LabelDescription(label string) string {
	label = NormalLabel(label)
	if known, ok := labelDescriptions[label]; ok {
		return known
	}
	// Positions are what one receiver heard on these from every airline.
	position := slices.Contains(labelGroups["position"], label)
	switch {
	case airlineLabel.MatchString(label) && position:
		return "Airline defined, mostly position reports"
	case airlineLabel.MatchString(label):
		return "Airline defined"
	case airlineDownlink.MatchString(label) && position:
		return "Airline defined downlink, mostly position reports"
	case airlineDownlink.MatchString(label):
		return "Airline defined downlink"
	}
	return ""
}

// Names for sets of labels, given in a list of labels as group:NAME.
var labelGroups = map[string][]string{
	// Carry no content.
	"link": {"_d", "Q0", "SQ"},
	// Out, off, on and in reports.
	"oooi": {"Q1", "QA", "QB", "QC", "QD", "QE", "QF", "QG", "QH", "QK", "QL", "QP", "QQ", "QR", "QS", "QT"},
	// Clearances, ATIS, CPDLC and ADS-C.
	"atc": {"A0", "A1", "A3", "A5", "A6", "A7", "A8", "A9", "AA", "AC", "AD", "B0", "B1", "B2", "B3", "B4", "B5", "B6", "B7", "B8", "B9", "BA", "BC", "BD"},
	// Where crews' own words were mostly seen on one receiver.
	"freetext": {"30", "41", "4R", "5Z", "80", "81"},
	// Where four of five messages or more gave a position on one receiver.
	"position": {"10", "12", "15", "16", "21", "22", "37", "44", "4A", "4N", "4T", "80", "83"},
	// Requests for weather, and weather.
	"weather": {"2S", "2U", "31", "5U", "AB", "BB", "H2"},
}

const labelGroupPrefix = "group:"

// HasLabel reports whether label is in list, whose entries are labels and
// groups.
func HasLabel(list []string, label string) bool {
	label = NormalLabel(label)
	return slices.ContainsFunc(list, func(entry string) bool {
		if name, group := strings.CutPrefix(entry, labelGroupPrefix); group {
			return slices.Contains(labelGroups[name], label)
		}
		return NormalLabel(entry) == label
	})
}

// CheckLabels reports groups there are none of.
func CheckLabels(list []string) error {
	for _, entry := range list {
		if name, group := strings.CutPrefix(entry, labelGroupPrefix); group && labelGroups[name] == nil {
			return fmt.Errorf("there is no label group %q, use one of %s", name, strings.Join(slices.Sorted(maps.Keys(labelGroups)), ", "))
		}
	}
	return nil
}
