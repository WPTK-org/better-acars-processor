package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jftuga/geodist"
)

// footer is the line Discord messages without a template end with.
const footer = "-# Message generated with [better-acars-processor](<https://github.com/WPTK-org/better-acars-processor>)"

// toFloat reads a number of any of the types a field can hold.
func toFloat(v any) (f float64, ok bool) {
	switch n := v.(type) {
	case int:
		f = float64(n)
	case int64:
		f = float64(n)
	case uint64:
		f = float64(n)
	case float64:
		f = n
	case string:
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(n), 64); err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return f, !math.IsNaN(f)
}

func upperTrimmed(s string) string {
	return strings.ToUpper(strings.TrimSpace(s))
}

// hasFieldName tells whether key is the field name of an annotator.
func hasFieldName(key, name string) bool {
	return strings.HasSuffix(key, "."+name)
}

func NormalizeAircraftRegistration(reg string) string {
	s := []string{
		".",
		" ",
		"-",
	}
	for _, r := range s {
		reg = strings.ReplaceAll(reg, r, "")
	}
	return strings.ToLower(reg)
}

// parseLatLon reads "LAT,LON".
func parseLatLon(s string) (c geodist.Coord, err error) {
	lat, lon, ok := strings.Cut(s, ",")
	if ok {
		c.Lat, err = strconv.ParseFloat(strings.TrimSpace(lat), 64)
		if err == nil {
			c.Lon, err = strconv.ParseFloat(strings.TrimSpace(lon), 64)
		}
	}
	// Written so that NaN is out of range too.
	if !ok || err != nil || !(math.Abs(c.Lat) <= 90 && math.Abs(c.Lon) <= 180) {
		return c, fmt.Errorf("ReferenceGeolocation %q is not in the format 'LAT,LON'", s)
	}
	return c, nil
}

// outboundID prepares a tail code or aircraft address from a message to be sent
// to an outside service. It returns "" for one that must not be sent: empty, or
// starting with ~, which marks an address that is not a real ICAO one. Escape
// the result when it goes into a URL.
func outboundID(id string) string {
	// Leading dots are padding in ACARS, and ".." would change a URL's path.
	id = strings.TrimLeft(strings.TrimSpace(id), ".")
	if strings.HasPrefix(id, "~") {
		return ""
	}
	return id
}

const kmPerNauticalMile = 1.852
