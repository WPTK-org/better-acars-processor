package annotators

// Reference data that may not be shipped with the program is downloaded while it
// runs, into a folder on the data volume. A download that fails changes
// nothing, and nothing waits for one.

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

const (
	defaultReferenceDirectory = "reference-data"
	// The data is tens of megabytes, more than httpTimeout allows for.
	DownloadTimeout = 10 * time.Minute
	// How soon a download that failed is tried again.
	downloadRetry = 6 * time.Hour
)

// referenceDirectory is where downloaded data is kept.
func referenceDirectory() string {
	dir := core.Settings.ReferenceDataDirectory
	if dir == "" {
		dir = defaultReferenceDirectory
	}
	return core.BesideConfig(dir)
}

// DatasetSource says where one set of reference data comes from.
type DatasetSource struct {
	// As the log names it.
	Name string
	// The address to download, unless file is set.
	URL string
	// A file the user keeps up to date, read instead of downloading.
	File string
	// The name of the copy in the reference directory.
	CacheName string
	// How old the copy may get before it is asked for again.
	Refresh time.Duration
	// The largest download that is kept.
	MaxBytes int64
}

// dataset holds the parsed form of a source, reloading it in the background.
type dataset[T any] struct {
	DatasetSource
	Path    string
	parse   func(path string) (*T, error)
	current atomic.Pointer[T]
	cancel  context.CancelFunc
	Done    chan struct{}
	// When file was last read, for a source that is one.
	loaded time.Time
}

// sized is data whose number of entries tells whether a new file is whole.
type sized interface{ Size() int }

// Read parses a new file, and refuses one with far fewer entries than what is
// in use.
func (d *dataset[T]) Read(path string) (*T, error) {
	data, err := d.parse(path)
	if err != nil {
		return nil, err
	}
	if had, ok := any(d.Get()).(sized); ok && d.Get() != nil {
		if now := any(data).(sized).Size(); now < had.Size()*4/5 {
			return nil, fmt.Errorf("it holds %d entries, far fewer than the %d in use", now, had.Size())
		}
	}
	return data, nil
}

// StartDataset loads the copy on disk, if there is one, and keeps it fresh until
// Close. It returns at once.
func StartDataset[T any](source DatasetSource, parse func(string) (*T, error)) *dataset[T] {
	ctx, cancel := context.WithCancel(core.Shutdown()) //nolint:gosec // Close calls it
	d := &dataset[T]{DatasetSource: source, parse: parse, cancel: cancel, Done: make(chan struct{})}
	if source.File == "" {
		// Another address is other data, which must not be taken for this.
		sum := sha256.Sum256([]byte(source.URL))
		d.Path = filepath.Join(referenceDirectory(), fmt.Sprintf("%x-%s", sum[:4], source.CacheName))
	}
	go d.Run(ctx)
	return d
}

// Get is the data in hand, nil while there is none.
func (d *dataset[T]) Get() *T { return d.current.Load() }

// halt tells the refreshing to stop, without waiting for it.
func (d *dataset[T]) Halt() { d.cancel() }

// Close stops the refreshing. A file being read cannot be interrupted, so it
// is not waited for longer than cancelGrace.
func (d *dataset[T]) Close() error {
	d.Halt()
	select {
	case <-d.Done:
		return nil
	case <-time.After(core.CancelGrace):
		return fmt.Errorf("%s: a load did not end", d.Name)
	}
}

func (d *dataset[T]) Run(ctx context.Context) {
	defer close(d.Done)
	if d.File == "" {
		d.loadCopy()
	}
	for {
		wait, err := d.update(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			had := "there is no data until that works"
			if d.Get() != nil {
				had = "the old copy stays in use"
			}
			log.Warn(core.Attention("%s: %s; %s", d.Name, err, had))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// loadCopy reads what an earlier run downloaded.
func (d *dataset[T]) loadCopy() {
	if _, err := os.Stat(d.Path); err != nil {
		return
	}
	data, err := d.parse(d.Path)
	if err != nil {
		// Kept: it may only be unreadable for now, and a good download
		// replaces it.
		log.Warn(core.Attention("%s: the saved copy cannot be read, downloading it again: %s", d.Name, err))
		return
	}
	d.current.Store(data)
}

// update brings the data up to date if it is due and says when to look again.
func (d *dataset[T]) update(ctx context.Context) (time.Duration, error) {
	if d.File != "" {
		// Often, as the user may replace it at any time.
		const look = 10 * time.Minute
		info, err := os.Stat(d.File)
		if err != nil {
			return look, fmt.Errorf("cannot read the file: %w", errors.Unwrap(err))
		}
		if info.ModTime().Equal(d.loaded) {
			return look, nil
		}
		data, err := d.Read(d.File)
		if err != nil {
			return look, err
		}
		d.current.Store(data)
		d.loaded = info.ModTime()
		return look, nil
	}
	sweepDownloads(filepath.Dir(d.Path))
	if info, err := os.Stat(d.Path); err == nil && d.Get() != nil {
		if age := time.Since(info.ModTime()); age < d.Refresh {
			return d.Refresh - age, nil
		}
	}
	if err := d.Download(ctx); err != nil {
		return min(downloadRetry, d.Refresh), err
	}
	return d.Refresh, nil
}

// sweepDownloads removes what downloads that never ended left behind. One still
// running, here or in another process, has been written to more recently than
// a download may take.
func sweepDownloads(dir string) {
	entries, _ := os.ReadDir(dir) // none before the first download
	for _, entry := range entries {
		if ok, _ := filepath.Match("download-*.tmp", entry.Name()); !ok {
			continue
		}
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 2*DownloadTimeout {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// Download fetches the source, and replaces the copy and the data in hand only
// if what came can be parsed.
func (d *dataset[T]) Download(ctx context.Context) error {
	if err := SecureDownloadURL(d.URL); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, DownloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.URL, nil)
	if err != nil {
		return core.RedactError(err)
	}
	req.Header.Set("User-Agent", core.WebhookUserAgent)
	// What the server called the copy we have, so it need not send it again.
	meta := d.Path + ".meta"
	if d.Get() != nil {
		saved, _ := os.ReadFile(meta)
		etag, modified, _ := strings.Cut(string(saved), "\n")
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if modified != "" {
			req.Header.Set("If-Modified-Since", modified)
		}
	}
	client := *core.HTTPClient
	client.Timeout = DownloadTimeout
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %w", core.RedactError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified && d.Get() != nil {
		now := time.Now()
		return os.Chtimes(d.Path, now, now)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %w", &core.StatusError{Method: req.Method, Host: core.ShownHost(req.URL), Code: resp.StatusCode})
	}
	if err := os.MkdirAll(filepath.Dir(d.Path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(d.Path), "download-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, d.MaxBytes+1))
	err = errors.Join(err, tmp.Close())
	switch {
	case err != nil:
		return fmt.Errorf("download failed: %w", core.RedactError(err))
	case n > d.MaxBytes:
		return fmt.Errorf("the download is larger than %d bytes", d.MaxBytes)
	}
	data, err := d.Read(tmp.Name())
	if err != nil {
		return fmt.Errorf("the download cannot be used: %w", err)
	}
	if err := os.Rename(tmp.Name(), d.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	d.current.Store(data)
	err = os.WriteFile(meta, []byte(resp.Header.Get("ETag")+"\n"+resp.Header.Get("Last-Modified")), 0o600)
	log.Info(core.Content("%s: downloaded %d bytes", d.Name, n))
	return err
}

// SecureDownloadURL requires https, except to this machine.
func SecureDownloadURL(address string) error {
	u, err := url.Parse(address)
	if err != nil {
		return errors.New("invalid URL")
	}
	if u.Scheme == "https" {
		return nil
	}
	ip := net.ParseIP(u.Hostname())
	if u.Scheme == "http" && (u.Hostname() == "localhost" || ip != nil && ip.IsLoopback()) {
		return nil
	}
	return errors.New("reference data is only downloaded over https")
}

// BoundedReader fails, rather than ending, when there is more than limit bytes
// to read: what a download decompresses to is bounded.
type BoundedReader struct {
	R     io.Reader
	Limit int64
}

var ErrTooLarge = errors.New("it decompresses to more than is allowed")

func (b *BoundedReader) Read(p []byte) (int, error) {
	if b.Limit < 0 {
		return 0, ErrTooLarge
	}
	n, err := b.R.Read(p[:min(int64(len(p)), b.Limit+1)])
	b.Limit -= int64(n)
	if b.Limit < 0 {
		return n, ErrTooLarge
	}
	return n, err
}
