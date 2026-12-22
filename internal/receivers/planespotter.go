// https://github.com/vvanouytsel/jetspotter/blob/79e729862e5468fed4512e8478e7b9eb1595a008/internal/planespotter/planespotter.go
package receivers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	log "github.com/sirupsen/logrus"
)

type Size struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

type Thumbnail struct {
	Src  string `json:"src"`
	Size Size   `json:"size"`
}

type Image struct {
	ID             string    `json:"id"`
	Thumbnail      Thumbnail `json:"thumbnail"`
	ThumbnailLarge Thumbnail `json:"thumbnail_large"`
	Link           string    `json:"link"`
	Photographer   string    `json:"photographer"`
}

type ImagesData struct {
	Images []Image `json:"photos"`
}

// A photo is extra: do not hold the message long for it.
const photoTimeout = 5 * time.Second

const (
	// How long a lookup is remembered: a photo, no photo, and a failure.
	photoFound   = 24 * time.Hour
	photoMissing = time.Hour
	photoFailed  = 5 * time.Minute
)

// photoCache keeps the answers; a nil image is "there is none".
type photoCache struct{ *core.TTLCache[*Image] }

type photoKey struct{}

func NewPhotoCache() *photoCache { return &photoCache{core.NewTTLCache[*Image]()} }

// getImage returns a planespotters.net photo of the aircraft, by ICAO address
// first and by registration if that finds none. Either may be empty.
func (c *photoCache) getImage(icao, registration string) *Image {
	if image := c.cachedLookup("hex", core.ICAOAddress(icao)); image != nil {
		return image
	}
	return c.GetImageByRegistration(registration)
}

// GetImageByRegistration returns a photo of the aircraft, or nil if there is
// none or it cannot be had.
func (c *photoCache) GetImageByRegistration(registration string) *Image {
	return c.cachedLookup("reg", core.OutboundID(registration))
}

// cachedLookup asks for the photo of one aircraft, kind being how id names it.
// shortcut: workers asking for the same new aircraft at once each send a request.
func (c *photoCache) cachedLookup(kind, id string) *Image {
	// Nothing to look up. This also keeps schema and docs generation, which
	// build messages with empty fields, from calling the network.
	if id == "" {
		return nil
	}
	key := kind + "/" + id
	if image, ok := c.Get(key); ok {
		return image
	}
	image, err := requestImage(kind, id)
	lifetime := photoFound
	switch {
	case err != nil:
		log.Debug(core.Aside("planespotters: %s", err))
		lifetime = photoFailed
	case image == nil:
		lifetime = photoMissing
	}
	c.Put(key, image, lifetime)
	return image
}

func requestImage(kind, id string) (*Image, error) {
	address := fmt.Sprintf("https://api.planespotters.net/pub/photos/%s/%s", kind, url.PathEscape(id))
	req, err := core.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), photoTimeout)
	defer cancel()
	body, _, err := core.DoRequest(req.WithContext(ctx), core.ReplyLimit)
	if err != nil {
		return nil, err
	}
	var images ImagesData
	if err := json.Unmarshal(body, &images); err != nil || len(images.Images) == 0 {
		return nil, err
	}
	image := images.Images[0]
	image.Link, image.ThumbnailLarge.Src = core.WebLink(image.Link), core.WebLink(image.ThumbnailLarge.Src)
	return &image, nil
}

// AddPhotoLinks fills the photo links of a message that is about to be sent, so
// that only messages that pass the filters cause a lookup.
func AddPhotoLinks(s *core.Store, m core.APMessage) {
	var wanted []string
	for _, key := range []string{core.ACARSProcessorPrefix + "ThumbnailLink", core.ACARSProcessorPrefix + "ImageLink"} {
		value, present := m[key]
		// An absent field was either not made or removed by SelectedFields;
		// only add it if nothing selects fields.
		if value == "" || (!present && !selectingFields()) {
			wanted = append(wanted, key)
		}
	}
	if len(wanted) == 0 {
		return
	}
	image := core.Keep(s, photoKey{}, NewPhotoCache).getImage(core.GetAPMessageCommonFieldAsString(m, "ICAO"), core.GetAPMessageCommonFieldAsString(m, "TailCode"))
	if image == nil {
		return
	}
	for _, key := range wanted {
		if key == core.ACARSProcessorPrefix+"ThumbnailLink" {
			m[key] = image.ThumbnailLarge.Src
		} else {
			m[key] = image.Link
		}
	}
}

func selectingFields() bool {
	hub := core.Settings.ACARSHub
	if len(hub.ACARS.SelectedFields) > 0 || len(hub.VDLM2.SelectedFields) > 0 {
		return true
	}
	for _, step := range filters.FilterSteps() {
		if len(step.SelectedFields) > 0 {
			return true
		}
	}
	return false
}
