package annotators

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// FetchDataset is the watchlist's download. It downloads address to path, unless the server says the copy there
// is current. The copy is replaced only by a whole reply that valid accepts, so
// a failure keeps the last good one.
func FetchDataset(address, path string, limit int64, valid func([]byte) error) error {
	req, err := core.NewRequest(http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	tagPath := path + etagSuffix
	// The ETag is sent only for a copy that can be used: a damaged one has to be
	// downloaded again, not confirmed.
	if cached, err := os.ReadFile(path); err == nil && valid(cached) == nil {
		if tag, err := os.ReadFile(tagPath); err == nil && len(tag) > 0 {
			req.Header.Set("If-None-Match", string(tag))
		}
	}
	body, header, status, err := core.DoRequestStatus(req, limit)
	if status == http.StatusNotModified {
		return nil
	}
	if err != nil {
		return err
	}
	if err := valid(body); err != nil {
		return fmt.Errorf("the download is not usable: %w", err)
	}
	// The old ETag must not outlive the copy it belongs to.
	if err := os.Remove(tagPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := writeAtomic(path, body); err != nil {
		return err
	}
	if tag := header.Get("ETag"); tag != "" {
		return writeAtomic(tagPath, []byte(tag))
	}
	return nil
}

// writeAtomic writes data to a new file beside path and then puts it in its
// place, so that a reader never sees part of it.
func writeAtomic(path string, data []byte) (err error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	_, err = f.Write(data)
	if err == nil {
		// On disk before it takes the old copy's place.
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
