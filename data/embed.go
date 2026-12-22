// Package data holds the reference tables built into the program. See
// docs/THIRD_PARTY_DATA.md for where they come from.
package data

import _ "embed"

// The open airports of OurAirports (public domain), trimmed by
// data/ourairports/trim.go. See docs/THIRD_PARTY_DATA.md for the commit.
//
//go:embed ourairports/airports.csv
var AirportsCSV []byte

// The airlines of Virtual Radar Server's standing data (CC0), see
// docs/THIRD_PARTY_DATA.md for the commit it was taken from.
//
//go:embed vrs/airlines.csv
var AirlinesCSV []byte
