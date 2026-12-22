package main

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

	log "github.com/sirupsen/logrus"
)

const (
	defaultReferenceDirectory = "reference-data"
	// The data is tens of megabytes, more than httpTimeout allows for.
	downloadTimeout = 10 * time.Minute
	// How soon a download that failed is tried again.
	downloadRetry = 6 * time.Hour
)

// referenceDirectory is where downloaded data is kept.
func referenceDirectory() string {
	dir := config.ACARSProcessorSettings.ReferenceDataDirectory
	if dir == "" {
		dir = defaultReferenceDirectory
	}
	return besideConfig(dir)
}

// datasetSource says where one set of reference data comes from.
type datasetSource struct {
	// As the log names it.
	name string
	// The address to download, unless file is set.
	url string
	// A file the user keeps up to date, read instead of downloading.
	file string
	// The name of the copy in the reference directory.
	cacheName string
	// How old the copy may get before it is asked for again.
	refresh time.Duration
	// The largest download that is kept.
	maxBytes int64
}

// dataset holds the parsed form of a source, reloading it in the background.
type dataset[T any] struct {
	datasetSource
	path    string
	parse   func(path string) (*T, error)
	current atomic.Pointer[T]
	cancel  context.CancelFunc
	done    chan struct{}
	// When file was last read, for a source that is one.
	loaded time.Time
}

// sized is data whose number of entries tells whether a new file is whole.
type sized interface{ size() int }

// read parses a new file, and refuses one with far fewer entries than what is
// in use.
func (d *dataset[T]) read(path string) (*T, error) {
	data, err := d.parse(path)
	if err != nil {
		return nil, err
	}
	if had, ok := any(d.get()).(sized); ok && d.get() != nil {
		if now := any(data).(sized).size(); now < had.size()*4/5 {
			return nil, fmt.Errorf("it holds %d entries, far fewer than the %d in use", now, had.size())
		}
	}
	return data, nil
}

// startDataset loads the copy on disk, if there is one, and keeps it fresh until
// Close. It returns at once.
func startDataset[T any](source datasetSource, parse func(string) (*T, error)) *dataset[T] {
	ctx, cancel := context.WithCancel(shutdownContext) //nolint:gosec // Close calls it
	d := &dataset[T]{datasetSource: source, parse: parse, cancel: cancel, done: make(chan struct{})}
	if source.file == "" {
		// Another address is other data, which must not be taken for this.
		sum := sha256.Sum256([]byte(source.url))
		d.path = filepath.Join(referenceDirectory(), fmt.Sprintf("%x-%s", sum[:4], source.cacheName))
	}
	go d.run(ctx)
	return d
}

// get is the data in hand, nil while there is none.
func (d *dataset[T]) get() *T { return d.current.Load() }

// halt tells the refreshing to stop, without waiting for it.
func (d *dataset[T]) halt() { d.cancel() }

// Close stops the refreshing. A file being read cannot be interrupted, so it
// is not waited for longer than cancelGrace.
func (d *dataset[T]) Close() error {
	d.halt()
	select {
	case <-d.done:
		return nil
	case <-time.After(cancelGrace):
		return fmt.Errorf("%s: a load did not end", d.name)
	}
}

func (d *dataset[T]) run(ctx context.Context) {
	defer close(d.done)
	if d.file == "" {
		d.loadCopy()
	}
	for {
		wait, err := d.update(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			had := "there is no data until that works"
			if d.get() != nil {
				had = "the old copy stays in use"
			}
			log.Warn(Attention("%s: %s; %s", d.name, err, had))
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
	if _, err := os.Stat(d.path); err != nil {
		return
	}
	data, err := d.parse(d.path)
	if err != nil {
		// Kept: it may only be unreadable for now, and a good download
		// replaces it.
		log.Warn(Attention("%s: the saved copy cannot be read, downloading it again: %s", d.name, err))
		return
	}
	d.current.Store(data)
}

// update brings the data up to date if it is due and says when to look again.
func (d *dataset[T]) update(ctx context.Context) (time.Duration, error) {
	if d.file != "" {
		// Often, as the user may replace it at any time.
		const look = 10 * time.Minute
		info, err := os.Stat(d.file)
		if err != nil {
			return look, fmt.Errorf("cannot read the file: %w", errors.Unwrap(err))
		}
		if info.ModTime().Equal(d.loaded) {
			return look, nil
		}
		data, err := d.read(d.file)
		if err != nil {
			return look, err
		}
		d.current.Store(data)
		d.loaded = info.ModTime()
		return look, nil
	}
	sweepDownloads(filepath.Dir(d.path))
	if info, err := os.Stat(d.path); err == nil && d.get() != nil {
		if age := time.Since(info.ModTime()); age < d.refresh {
			return d.refresh - age, nil
		}
	}
	if err := d.download(ctx); err != nil {
		return min(downloadRetry, d.refresh), err
	}
	return d.refresh, nil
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
		if info, err := entry.Info(); err == nil && time.Since(info.ModTime()) > 2*downloadTimeout {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// download fetches the source, and replaces the copy and the data in hand only
// if what came can be parsed.
func (d *dataset[T]) download(ctx context.Context) error {
	if err := secureDownloadURL(d.url); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.url, nil)
	if err != nil {
		return redactError(err)
	}
	req.Header.Set("User-Agent", WebhookUserAgent)
	// What the server called the copy we have, so it need not send it again.
	meta := d.path + ".meta"
	if d.get() != nil {
		saved, _ := os.ReadFile(meta)
		etag, modified, _ := strings.Cut(string(saved), "\n")
		if etag != "" {
			req.Header.Set("If-None-Match", etag)
		}
		if modified != "" {
			req.Header.Set("If-Modified-Since", modified)
		}
	}
	client := *httpClient
	client.Timeout = downloadTimeout
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download failed: %w", redactError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotModified && d.get() != nil {
		now := time.Now()
		return os.Chtimes(d.path, now, now)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download failed: %w", &statusError{method: req.Method, host: req.URL.Host, code: resp.StatusCode})
	}
	if err := os.MkdirAll(filepath.Dir(d.path), 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(d.path), "download-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, d.maxBytes+1))
	err = errors.Join(err, tmp.Close())
	switch {
	case err != nil:
		return fmt.Errorf("download failed: %w", redactError(err))
	case n > d.maxBytes:
		return fmt.Errorf("the download is larger than %d bytes", d.maxBytes)
	}
	data, err := d.read(tmp.Name())
	if err != nil {
		return fmt.Errorf("the download cannot be used: %w", err)
	}
	if err := os.Rename(tmp.Name(), d.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	d.current.Store(data)
	err = os.WriteFile(meta, []byte(resp.Header.Get("ETag")+"\n"+resp.Header.Get("Last-Modified")), 0o600)
	log.Info(Content("%s: downloaded %d bytes", d.name, n))
	return err
}

// secureDownloadURL requires https, except to this machine.
func secureDownloadURL(address string) error {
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

// boundedReader fails, rather than ending, when there is more than limit bytes
// to read: what a download decompresses to is bounded.
type boundedReader struct {
	r     io.Reader
	limit int64
}

var errTooLarge = errors.New("it decompresses to more than is allowed")

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.limit < 0 {
		return 0, errTooLarge
	}
	n, err := b.r.Read(p[:min(int64(len(p)), b.limit+1)])
	b.limit -= int64(n)
	if b.limit < 0 {
		return n, errTooLarge
	}
	return n, err
}

// starter is a module with work that starts with the program, such as loading
// its data.
type starter interface{ start(*store) }

// startModules starts the configured annotators that have something to start.
func startModules(s *store) {
	for _, step := range config.Steps {
		for _, a := range step.Annotate.modules() {
			if module, ok := a.(starter); ok && a.Configured() {
				module.start(s)
			}
		}
	}
}
