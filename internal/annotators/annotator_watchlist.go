package annotators

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

const (
	// Put in the Credit field of a hit.
	WatchlistCredit = "plane-alert-db (ODbL) https://github.com/sdr-enthusiasts/plane-alert-db" //nolint:gosec // a credit line, not a credential
	// The list is under 3 MB today.
	watchlistLimit = 32 << 20
	// Used when RefreshHours is unset.
	watchlistRefresh = 7 * 24 * time.Hour
	// How long to leave a list that could not be had before trying again.
	watchlistRetry     = 15 * time.Minute
	watchlistCacheFile = "plane-alert-db.csv"
	// Added to the name of a list for the file that holds its ETag.
	etagSuffix = ".etag"
)

// WatchlistAnnotator marks aircraft that are in a list in the format of
// plane-alert-db.
type WatchlistAnnotator struct {
	// Path of the list, a CSV file. A relative path that is not in the working folder is taken from the config file's folder. Set this or URL.
	Path string `json:",omitempty" path:"true"`
	// Address to download the list from, such as https://raw.githubusercontent.com/sdr-enthusiasts/plane-alert-db/main/plane-alert-db.csv. The list is under its own licence: see docs/THIRD_PARTY_DATA.md.
	URL string `json:",omitempty" default:"https://raw.githubusercontent.com/sdr-enthusiasts/plane-alert-db/main/plane-alert-db.csv" secret:"true" sendsto:"true"`
	// Where a downloaded list is kept, so that it is there after a restart and when the service is not. Unset means plane-alert-db.csv beside the config file. A mark of the URL is added to the name, as in plane-alert-db-1a2b3c4d.csv.
	CacheFile string `json:",omitempty" default:"plane-alert-db.csv" path:"true" writes:"true"`
	// How often to look for a new list, in hours. Unset means 168, a week.
	RefreshHours int `json:",omitempty" jsonschema:"default=168,minimum=0" default:"168"`
	// Only provide these fields to future steps.
	SelectedFields []string
}

// watchlistFields are what a listed aircraft adds. A miss adds Hit alone.
type watchlistFields struct {
	Hit                            bool
	Operator, Type, CMPG, Category string
	Tag1, Tag2, Tag3, Link, Credit string
	// The row's own, which are not added to a message but are hidden in it.
	registration, icao string
}

func (a WatchlistAnnotator) Name() string { return reflect.TypeOf(a).Name() }

func (a WatchlistAnnotator) Configured() bool { return a.Path != "" || a.URL != "" }

func (a WatchlistAnnotator) Info() core.ModuleInfo {
	info := core.ModuleInfo{
		Block:     "Watchlist",
		Required:  nil,
		Addresses: []core.TextSetting{{Name: "URL", Value: a.URL}},
		Fields:    []core.FieldSetting{{Name: "SelectedFields", Fields: a.SelectedFields}},
	}
	if a.Path != "" && a.URL != "" {
		info.Problems = append(info.Problems, errors.New("set either Path or URL of Watchlist, not both"))
	}
	if a.RefreshHours < 0 {
		info.Problems = append(info.Problems, errors.New("the Watchlist RefreshHours cannot be negative"))
	}
	return info
}

func (a *WatchlistAnnotator) Secrets() []core.SecretSetting {
	return []core.SecretSetting{{Name: "URL", Value: &a.URL}}
}

func (a WatchlistAnnotator) Samples() []any { return []any{watchlistFields{}} }

func (a WatchlistAnnotator) GetDefaultFields() []string {
	return core.FieldNames(a.Name(), a.Samples()...)
}

// watchlist is a parsed list, by ICAO address and by registration.
type watchlist struct {
	byICAO, byRegistration map[string]*watchlistFields
}

// size is how many addresses and tail codes are listed.
func (l *watchlist) size() int { return len(l.byICAO) + len(l.byRegistration) }

// parseWatchlist reads a plane-alert-db CSV. The $ and # the columns start
// with say how that project uses them and are ignored.
func parseWatchlist(data []byte) (*watchlist, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	r.FieldsPerRecord = -1
	r.LazyQuotes = true
	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("unable to read the header: %w", err)
	}
	columns := map[string]int{}
	for i, name := range header {
		columns[strings.ToLower(strings.NewReplacer("$", "", "#", "", " ", "").Replace(name))] = i
	}
	if _, ok := columns["icao"]; !ok {
		if _, ok := columns["registration"]; !ok {
			return nil, errors.New("there is no ICAO or Registration column")
		}
	}
	list := &watchlist{map[string]*watchlistFields{}, map[string]*watchlistFields{}}
	for {
		record, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		get := func(column string) string {
			if i, ok := columns[column]; ok && i < len(record) {
				return strings.TrimSpace(record[i])
			}
			return ""
		}
		entry := &watchlistFields{
			Hit: true, Operator: get("operator"), Type: get("type"), CMPG: get("cmpg"), Category: get("category"),
			Tag1: get("tag1"), Tag2: get("tag2"), Tag3: get("tag3"), Link: core.WebLink(get("link")), Credit: WatchlistCredit,
		}
		entry.registration, entry.icao = get("registration"), get("icao")
		if icao := core.ICAOAddress(get("icao")); icao != "" {
			list.byICAO[icao] = entry
		}
		if reg := core.NormalizeAircraftRegistration(get("registration")); reg != "" {
			list.byRegistration[reg] = entry
		}
	}
	if len(list.byICAO)+len(list.byRegistration) == 0 {
		return nil, errors.New("there are no aircraft in it")
	}
	return list, nil
}

// watchlistState is the list in use and its refreshing.
type watchlistState struct {
	source WatchlistAnnotator

	mu   sync.Mutex
	list *watchlist
	// When to look for a new one.
	due        time.Time
	refreshing sync.WaitGroup
	busy       bool
}

type watchlistKey struct {
	path, url, cache string
	hours            int
}

// Close waits for a refresh under way.
func (w *watchlistState) Close() error {
	w.refreshing.Wait()
	return nil
}

// fileName is the name of the file the list is read from and, when there is an
// address, written to, before it is placed beside the config. A downloaded list's
// name carries a mark of its address, so that a list from one is never taken for
// another's.
func (a WatchlistAnnotator) fileName() string {
	if a.Path != "" {
		return a.Path
	}
	name := cmp.Or(a.CacheFile, watchlistCacheFile)
	ext := filepath.Ext(name)
	mark := sha256.Sum256([]byte(a.URL))
	return strings.TrimSuffix(name, ext) + "-" + hex.EncodeToString(mark[:4]) + ext
}

// File is where the list is read from.
func (a WatchlistAnnotator) File() string { return core.BesideConfig(a.fileName()) }

// Written is the names, as fileName gives them, of the files the program makes or
// replaces to keep a downloaded list: the list and the ETag beside it. It is
// nil when there is no address to download from, and when there is a Path too:
// that config is not valid, and the list at the Path is the owner's file. It is
// the one place that knows them, for the download (see update) and for the
// check of what a request makes the program write. The list is the first name.
func (a WatchlistAnnotator) Written() []string {
	if a.URL == "" || a.Path != "" {
		return nil
	}
	name := a.fileName()
	return []string{name, name + etagSuffix}
}

func (a WatchlistAnnotator) refresh() time.Duration {
	if a.RefreshHours > 0 {
		return time.Duration(a.RefreshHours) * time.Hour
	}
	return watchlistRefresh
}

func (a WatchlistAnnotator) Read() (*watchlist, error) {
	data, err := os.ReadFile(a.File())
	if err != nil {
		return nil, err
	}
	return parseWatchlist(data)
}

// update downloads the list if a URL is set, and reads it. A failed download
// leaves the copy there was, which is still read.
func (a WatchlistAnnotator) update() (list *watchlist, err error) {
	// Only what Written names is written: a list given as a Path is the owner's
	// file and is never downloaded over, also in a config that names both.
	if len(a.Written()) > 0 {
		// A download that was cut off can still be a list. The copy on disk, if
		// there is a usable one, tells: a much shorter one does not replace it.
		had := 0
		if copied, err := a.Read(); err == nil {
			had = copied.size()
		}
		err = FetchDataset(a.URL, a.File(), watchlistLimit, func(b []byte) error {
			list, err := parseWatchlist(b)
			if err == nil && list.size() < had*4/5 {
				err = fmt.Errorf("it lists %d addresses and tail codes, far fewer than the %d in use; to accept it, delete %s", list.size(), had, a.File())
			}
			return err
		})
	}
	list, readErr := a.Read()
	return list, errors.Join(err, readErr)
}

// errNoListYet is what the messages between two tries to load the list get. The
// try that failed was a warning, so it is none for each of them.
var errNoListYet = errors.New("there is no list yet")

// current is the list to use, nil if there is none. Only the first load waits;
// later ones happen beside the messages.
func (w *watchlistState) current() (*watchlist, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	var err error
	// A copy on disk is used at once, whatever its age.
	if w.list == nil && w.due.IsZero() {
		if list, readErr := w.source.Read(); readErr == nil {
			w.list = list
			if info, statErr := os.Stat(w.source.File()); statErr == nil && w.source.URL != "" {
				w.due = info.ModTime().Add(w.source.refresh())
			} else {
				w.due = now.Add(w.source.refresh())
			}
		}
	}
	switch {
	case now.Before(w.due) || w.busy:
	case w.list == nil:
		w.list, err = w.source.update()
		w.schedule(w.list, err)
	default:
		w.busy = true
		w.refreshing.Go(func() {
			list, err := w.source.update()
			if err != nil {
				log.Warn(core.Attention("Watchlist: keeping the list there was: %v", err))
			}
			w.mu.Lock()
			defer w.mu.Unlock()
			w.busy = false
			if list != nil {
				w.list = list
			}
			w.schedule(list, err)
		})
	}
	if w.list == nil && err == nil {
		err = errNoListYet
	}
	return w.list, err
}

// schedule sets when to look again. The lock is held.
func (w *watchlistState) schedule(list *watchlist, err error) {
	wait := w.source.refresh()
	if list == nil || err != nil {
		wait = min(wait, watchlistRetry)
	}
	w.due = time.Now().Add(wait)
}

func (a WatchlistAnnotator) Annotate(s *core.Store, m core.APMessage) (core.APMessage, error) {
	icao := core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
	reg := core.NormalizeAircraftRegistration(core.GetAPMessageCommonFieldAsString(m, "TailCode"))
	if icao == "" && reg == "" {
		return core.APMessage{}, nil
	}
	state := core.Keep(s, watchlistKey{a.Path, a.URL, a.CacheFile, a.RefreshHours}, func() *watchlistState {
		return &watchlistState{source: a}
	})
	list, err := state.current()
	if list == nil {
		return core.APMessage{}, fmt.Errorf("no watchlist: %w", err)
	}
	if err != nil {
		log.Warn(core.Attention("Watchlist: using the list there was: %v", err))
	}
	entry := list.byICAO[icao]
	if entry == nil {
		entry = list.byRegistration[reg]
	}
	if entry == nil {
		entry = &watchlistFields{}
	}
	core.NoteIdentities(m, core.Identity{Tail: entry.registration, ICAO: entry.icao})
	added := core.FormatAsAPMessage(*entry, a.Name())
	for key, value := range added {
		if value == "" {
			delete(added, key)
		}
	}
	core.SelectAnnotated(m, added, a.SelectedFields)
	return added, nil
}
