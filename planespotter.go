// https://github.com/vvanouytsel/jetspotter/blob/79e729862e5468fed4512e8478e7b9eb1595a008/internal/planespotter/planespotter.go
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"time"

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
	// Far more aircraft than a day brings, so this only bounds memory.
	photoCacheSize = 10000
)

type cachedImage struct {
	image   *Image // nil if there is none
	expires time.Time
}

type photoCache struct {
	lock    sync.Mutex
	entries map[string]cachedImage
	now     func() time.Time
}

type photoKey struct{}

func newPhotoCache() *photoCache {
	return &photoCache{entries: map[string]cachedImage{}, now: time.Now}
}

func (c *photoCache) get(key string) (*Image, bool) {
	c.lock.Lock()
	defer c.lock.Unlock()
	entry, ok := c.entries[key]
	return entry.image, ok && c.now().Before(entry.expires)
}

func (c *photoCache) put(key string, image *Image, lifetime time.Duration) {
	c.lock.Lock()
	defer c.lock.Unlock()
	if len(c.entries) >= photoCacheSize {
		clear(c.entries)
	}
	c.entries[key] = cachedImage{image, c.now().Add(lifetime)}
}

// getImage returns a planespotters.net photo of the aircraft, by ICAO address
// first and by registration if that finds none. Either may be empty.
func (c *photoCache) getImage(icao, registration string) *Image {
	if image := c.cachedLookup("hex", icaoAddress(icao)); image != nil {
		return image
	}
	return c.getImageByRegistration(registration)
}

// getImageByRegistration returns a photo of the aircraft, or nil if there is
// none or it cannot be had.
func (c *photoCache) getImageByRegistration(registration string) *Image {
	return c.cachedLookup("reg", outboundID(registration))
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
	if image, ok := c.get(key); ok {
		return image
	}
	image, err := requestImage(kind, id)
	lifetime := photoFound
	switch {
	case err != nil:
		log.Debug(Aside("planespotters: %s", err))
		lifetime = photoFailed
	case image == nil:
		lifetime = photoMissing
	}
	c.put(key, image, lifetime)
	return image
}

func requestImage(kind, id string) (*Image, error) {
	address := fmt.Sprintf("https://api.planespotters.net/pub/photos/%s/%s", kind, url.PathEscape(id))
	req, err := newRequest(http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(req.Context(), photoTimeout)
	defer cancel()
	body, _, err := doRequest(req.WithContext(ctx), replyLimit)
	if err != nil {
		return nil, err
	}
	var images ImagesData
	if err := json.Unmarshal(body, &images); err != nil || len(images.Images) == 0 {
		return nil, err
	}
	return &images.Images[0], nil
}

// addPhotoLinks fills the photo links of a message that is about to be sent, so
// that only messages that pass the filters cause a lookup.
func addPhotoLinks(s *store, m APMessage) {
	var wanted []string
	for _, key := range []string{ACARSProcessorPrefix + "ThumbnailLink", ACARSProcessorPrefix + "ImageLink"} {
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
	image := keep(s, photoKey{}, newPhotoCache).getImage(GetAPMessageCommonFieldAsString(m, "ICAO"), GetAPMessageCommonFieldAsString(m, "TailCode"))
	if image == nil {
		return
	}
	for _, key := range wanted {
		if key == ACARSProcessorPrefix+"ThumbnailLink" {
			m[key] = image.ThumbnailLarge.Src
		} else {
			m[key] = image.Link
		}
	}
}

func selectingFields() bool {
	hub := config.ACARSProcessorSettings.ACARSHub
	if len(hub.ACARS.SelectedFields) > 0 || len(hub.VDLM2.SelectedFields) > 0 {
		return true
	}
	for _, step := range config.Steps {
		if len(step.Filter.SelectedFields) > 0 {
			return true
		}
	}
	return false
}
