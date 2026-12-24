// https://github.com/vvanouytsel/jetspotter/blob/79e729862e5468fed4512e8478e7b9eb1595a008/internal/planespotter/planespotter.go
package receivers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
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

// credit names who took the photo and where it is from.
func (i Image) credit() string {
	if name := strings.TrimSpace(core.CleanRemoteText(i.Photographer)); name != "" {
		return core.Trunc(100, name) + ", planespotters.net"
	}
	return "planespotters.net"
}

type ImagesData struct {
	Images []Image `json:"photos"`
}

const photosURL = "https://api.planespotters.net/pub/photos"

// A photo is extra: do not hold the message long for it.
const photoTimeout = 5 * time.Second

// How long an answer is remembered: a photo, and that there is none.
const (
	photoFound   = 24 * time.Hour
	photoMissing = time.Hour
)

// getImage returns a planespotters.net photo of the aircraft, by ICAO address
// first and by registration if that finds none, or nil if there is none. Either
// may be empty.
func getImage(s *core.Store, icao, registration string) (*Image, error) {
	image, err := requestImage(s, "hex", core.ICAOAddress(icao))
	if image != nil || err != nil {
		return image, err
	}
	return requestImage(s, "reg", core.OutboundID(registration))
}

// requestImage asks for the photo of one aircraft, kind being how id names it.
func requestImage(s *core.Store, kind, id string) (image *Image, err error) {
	// Nothing to look up. This also keeps schema and docs generation, which
	// build messages with empty fields, from calling the network.
	if id == "" {
		return nil, nil
	}
	req, err := core.NewRequest(http.MethodGet, photosURL+"/"+kind+"/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), photoTimeout)
	defer cancel()
	pace := core.LimiterFor(s, photosURL)
	_, err = core.Lookup{
		Req: req.WithContext(ctx), Lifetime: photoFound, MissingLifetime: photoMissing, NothingLifetime: photoMissing,
		Gate: func() error { return pace.Wait(0, 0) },
	}.Get(s, func(body []byte) error {
		// Empty is what a 404 leaves.
		if len(body) == 0 {
			return core.ErrNothing
		}
		var images ImagesData
		if err := json.Unmarshal(body, &images); err != nil {
			return err
		}
		if len(images.Images) == 0 {
			return core.ErrNothing
		}
		image = &images.Images[0]
		image.Link, image.ThumbnailLarge.Src = core.WebLink(image.Link), core.WebLink(image.ThumbnailLarge.Src)
		return nil
	})
	if err != nil {
		pace.Failed(err)
	}
	return image, err
}

// AddPhotoLinks fills the photo links of a message that is about to be sent, so
// that only messages that pass the filters cause a lookup.
func AddPhotoLinks(s *core.Store, m core.APMessage) {
	if on := core.Settings.PhotoLookup; on != nil && !*on {
		return
	}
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
	image, err := getImage(s, core.GetAPMessageCommonFieldAsString(m, "ICAO"), core.GetAPMessageCommonFieldAsString(m, "TailCode"))
	if err != nil {
		log.Debug(core.Aside("planespotters: %s", err))
	}
	if image == nil {
		return
	}
	// It goes with the photo, so also when only the links are selected.
	m[core.ACARSProcessorPrefix+"ImageCredit"] = image.credit()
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
