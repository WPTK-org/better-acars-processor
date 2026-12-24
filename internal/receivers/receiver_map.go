package receivers

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Largest map image fetched to be uploaded.
const mapImageLimit = 8 << 20

// Longest fetching a map and uploading it may take, shorter than the post's own
// limit. Tests lower it.
var MapTimeout = 10 * time.Second

// StaticMap adds a map of where the aircraft is to a post.
type StaticMap struct {
	// Address of a map image, with {lat} and {lon} where the position goes. Used when an annotator, or a message from the aircraft, has given a position. The map service you name is told the positions of aircraft. Discord shows it only with Embed on and fetches the address itself, so a key in it can be seen by whoever reads the channel. Mastodon's picture is fetched by this program and uploaded.
	MapURL string `json:",omitempty" default:"https://maps.example.com/map.png?lat={lat}&lon={lon}" secret:"true" sendsto:"true"`
}

func (s StaticMap) mapProblems(block string) []error {
	if s.MapURL != "" && (!strings.Contains(s.MapURL, "{lat}") || !strings.Contains(s.MapURL, "{lon}")) {
		// The value is not repeated: it can hold a key.
		return []error{fmt.Errorf("%s: MapURL needs both {lat} and {lon}", block)}
	}
	return nil
}

// MapFor is the address of the map for d and the position in words, both ""
// without a MapURL or a position. The position is the one the message still has:
// what was redacted or not selected is not drawn.
func (s StaticMap) MapFor(d core.Delivery) (address, position string) {
	seen := core.Sighting{From: d.From}
	seen.Read(d.Message)
	at := seen.Position()
	if s.MapURL == "" || at == nil {
		return "", ""
	}
	y, x := strconv.FormatFloat(at.Latitude, 'f', -1, 64), strconv.FormatFloat(at.Longitude, 'f', -1, 64)
	return strings.NewReplacer("{lat}", y, "{lon}", x).Replace(s.MapURL), y + ", " + x
}
