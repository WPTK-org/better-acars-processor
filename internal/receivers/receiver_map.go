package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Largest map image fetched to be uploaded.
const mapImageLimit = 8 << 20

// Longest fetching a map and uploading it may take, shorter than the post's own
// limit. Tests lower it.
var mapTimeout = 10 * time.Second

// StaticMap adds a map of where the aircraft is to a post.
type StaticMap struct {
	// Address of a map image, with {lat} and {lon} where the position goes. Used when an annotator or the message itself has given a position. The map service you name is told the positions of aircraft. Discord shows it only with Embed on and fetches the address itself, so a key in it can be seen by whoever reads the channel. Mastodon's picture is fetched by this program and uploaded.
	MapURL string `json:",omitempty" default:"https://maps.example.com/map.png?lat={lat}&lon={lon}"`
}

func (s StaticMap) mapProblems(block string) []error {
	if s.MapURL != "" && (!strings.Contains(s.MapURL, "{lat}") || !strings.Contains(s.MapURL, "{lon}")) {
		// The value is not repeated: it can hold a key.
		return []error{fmt.Errorf("%s: MapURL needs both {lat} and {lon}", block)}
	}
	return nil
}

// mapFor is the address of the map for m and the position in words, both ""
// without a MapURL or a position.
func (s StaticMap) mapFor(m APMessage) (address, position string) {
	lat, latOK := toFloat(m[ACARSProcessorPrefix+"AircraftLatitude"])
	lon, lonOK := toFloat(m[ACARSProcessorPrefix+"AircraftLongitude"])
	// Without an annotator's position, the message may have said one.
	if !latOK || !lonOK {
		lat, latOK = toFloat(m[ACARSProcessorPrefix+"DecodedLatitude"])
		lon, lonOK = toFloat(m[ACARSProcessorPrefix+"DecodedLongitude"])
	}
	if s.MapURL == "" || !latOK || !lonOK {
		return "", ""
	}
	y, x := strconv.FormatFloat(lat, 'f', -1, 64), strconv.FormatFloat(lon, 'f', -1, 64)
	return strings.NewReplacer("{lat}", y, "{lon}", x).Replace(s.MapURL), y + ", " + x
}
