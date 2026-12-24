package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// The config files. config.yaml has config.draft.yaml, the changes being made
// to it, and config.previous.yaml, what it was before the last apply. This file
// is the one place that knows their names and what the program keeps of them.

// configSibling is the path of the file beside the config that is named after
// it: kind "draft" gives config.draft.yaml for config.yaml.
func configSibling(path, kind string) string { return config.ConfigSibling(path, kind) }

// revOf is the revision of a config text: its SHA-256 as hex.
func revOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (h *Host) draftPath() string    { return configSibling(core.ConfigFilePath, "draft") }
func (h *Host) previousPath() string { return configSibling(core.ConfigFilePath, "previous") }

// runningConfig is the text the running config was loaded from, with its
// revision and which running config it is. It is not read again from disk: a
// file that was changed after the start is not what runs.
func (h *Host) runningConfig() (data []byte, rev string, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running, revOf(h.running), h.configGen
}

// configFiles is what the Host keeps of the draft: its text and which of its
// steps is which. A mutex of its own is held for a whole op, so ops are done
// one at a time and read the file once. It is taken before the Host's own.
type configFiles struct {
	mu     sync.Mutex
	loaded bool
	// gen is the running config the draft was read for.
	gen uint64
	// data is the text of the draft, nil when there is none. table is which of its
	// steps is which; it stays when the draft goes, so that the numbers of added
	// steps go on (see config.StepTable).
	data    []byte
	table   *config.StepTable
	savedAt time.Time
	// stamp is what the draft file was when the program last read or wrote it, to
	// see that it was changed from outside.
	stamp fileStamp
	// changed is that load found another draft than was known, and no page has
	// been told yet.
	changed bool
	// view is the last view built of the draft, for the key viewKey.
	view    *DraftView
	viewKey string

	// refused is why a draft file that is there is not used, empty when it is;
	// tooBig says that it is the size. They are read by the status without mu.
	refusedMu sync.Mutex
	refused   string
	tooBig    bool

	probeMu     sync.Mutex
	probedAt    time.Time
	probeReason string

	folderMu      sync.Mutex
	folderAt      time.Time
	folderWarning string
}

func (f *configFiles) refuse(reason string, tooBig bool) {
	f.refusedMu.Lock()
	f.refused, f.tooBig = reason, tooBig
	f.refusedMu.Unlock()
}

// refusal is why the draft file is not used, empty when it is.
func (f *configFiles) refusal() (reason string, tooBig bool) {
	f.refusedMu.Lock()
	defer f.refusedMu.Unlock()
	return f.refused, f.tooBig
}

// fileStamp is how a file is told to have changed: whether it is there, its
// size and when it was last written.
type fileStamp struct {
	exists bool
	size   int64
	mod    time.Time
}

func stampOf(path string) fileStamp {
	info, err := os.Stat(path)
	if err != nil {
		return fileStamp{}
	}
	return fileStamp{exists: true, size: info.Size(), mod: info.ModTime()}
}

// firstAdded is the number of the first step that a draft adds after the program
// was started, for the StepTable: the seconds since 2026. A run that starts later
// starts higher, so a page that is still open from before a restart does not find
// the id of an added step it knows on another one.
func firstAdded(start time.Time) int {
	return max(1, int(start.Unix()-time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Unix()))
}

// draftState is what a page would be told of the draft file: its text, or why it
// is not used.
func (f *configFiles) draftState() string {
	reason, _ := f.refusal()
	return reason + "\x00" + revOf(f.data) + fmt.Sprint(f.data == nil)
}

// load reads the draft file, once for each running config and again when the
// file has been changed from outside (another size, or another time of writing),
// and works out which step is which. The caller holds f.mu. A draft file the
// program does not read is left alone: it is not written over, and ops are
// refused until it is removed. A draft that is the running config, comments
// included, is not a draft; its file is removed by the next write, not here.
// When what is known of the draft is not what it was, f.changed keeps that for
// noticeDraft, whichever route looked first.
func (h *Host) load(running []byte, gen uint64) {
	f := &h.files
	if f.loaded && f.gen == gen && stampOf(h.draftPath()) == f.stamp {
		return
	}
	// What is read for the first time is not a change: the page asks for it.
	first, was := !f.loaded, f.draftState()
	defer func() { f.changed = f.changed || !first && f.draftState() != was }()
	before, sameRun := f.data, f.gen == gen
	f.loaded, f.gen, f.data = true, gen, nil
	f.refuse("", false)
	path := h.draftPath()
	diskLock.RLock()
	defer diskLock.RUnlock()
	f.stamp = stampOf(path)
	file, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn(core.Attention("the draft %s cannot be read: %v", path, err))
			f.refuse("the draft file cannot be read", false)
		}
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, config.MaxDraft+1))
	switch {
	case err != nil:
		log.Warn(core.Attention("the draft %s cannot be read: %v", path, err))
		f.refuse("the draft file cannot be read", false)
		return
	case len(data) > config.MaxDraft:
		log.Warn(core.Attention("the draft %s is not used: it is larger than 1 MiB", path))
		f.refuse("the draft file is larger than 1 MiB", true)
		return
	case config.Equivalent(running, data):
		return
	}
	f.data = data
	// A file that was only written again, by a backup or a sync, has the steps it had.
	if !sameRun || before == nil || !bytes.Equal(before, data) {
		f.table = config.RebuildStepTable(config.StepNodes(running), config.StepNodes(data), config.StepNodes(before), f.table, sameRun)
	}
	f.savedAt = time.Now()
	if info, err := file.Stat(); err == nil {
		f.savedAt = info.ModTime()
	}
}

// ViewYAML is the YAML of each step of a config.
type ViewYAML struct {
	Steps []string `json:"steps"`
}

// CheckView is what the check says of a config.
type CheckView struct {
	OK    bool     `json:"ok"`
	Exit  int      `json:"exit"`
	Lines []string `json:"lines"`
}

// DraftView is the draft as the page is shown it. The names are part of the
// HTTP API.
type DraftView struct {
	Rev          string            `json:"rev"`
	File         any               `json:"file"`
	Effective    any               `json:"effective"`
	Unexpanded   bool              `json:"unexpanded"`
	YAML         ViewYAML          `json:"yaml"`
	Steps        []config.StepView `json:"steps"`
	SavedAt      time.Time         `json:"savedAt"`
	DeletedSteps []string          `json:"deletedSteps"`
	Changes      []config.Change   `json:"changes"`
	Check        CheckView         `json:"check"`
}

// checkDraft runs the check the program's -check does on the text of a draft.
// What an environment variable stands for is shown as the reference that names
// it: a session is not to read the environment through the check.
func (h *Host) checkDraft(data []byte) CheckView {
	// The draft is called by its name: a session is not told where the folder is.
	lines, exit := CheckDraftBytes(data, filepath.Dir(core.ConfigFilePath), filepath.Base(h.draftPath()))
	return CheckView{OK: exit == 0, Exit: exit, Lines: lines}
}

// draftView builds what the page is told of the draft, or says it again when the
// draft and the running config are as they were. The caller holds f.mu.
func (h *Host) draftView(running []byte, gen uint64) *DraftView {
	f := &h.files
	key := fmt.Sprintf("%d %s %d", gen, revOf(f.data), f.savedAt.UnixNano())
	if f.view == nil || f.viewKey != key {
		f.view, f.viewKey = h.buildDraftView(running), key
	}
	return f.view
}

func (h *Host) buildDraftView(running []byte) *DraftView {
	f := &h.files
	view := config.View(f.data, filepath.Dir(core.ConfigFilePath))
	deleted := append([]string{}, f.table.Deleted...)
	return &DraftView{
		Rev:          revOf(f.data),
		File:         view.File,
		Effective:    view.Effective,
		Unexpanded:   view.Unexpanded,
		YAML:         ViewYAML{Steps: view.Steps},
		Steps:        f.table.Views(config.StepNodes(running), config.StepNodes(f.data)),
		SavedAt:      f.savedAt.UTC(),
		DeletedSteps: deleted,
		Changes:      config.Changes(running, f.data, f.table),
		Check:        h.checkDraft(f.data),
	}
}

// currentDraft is the view of the draft, nil when there is none. A draft file
// that was changed from outside is read again, and the pages are told.
func (h *Host) currentDraft() *DraftView {
	h.files.mu.Lock()
	defer h.files.mu.Unlock()
	return h.noticeDraft()
}

// noticeDraft reads the draft file if it was changed from outside, and sends the
// draft event if what is known of it changed. The caller holds f.mu.
func (h *Host) noticeDraft() *DraftView {
	running, _, gen := h.runningConfig()
	h.load(running, gen)
	var view *DraftView
	if h.files.data != nil {
		view = h.draftView(running, gen)
	}
	if h.files.changed {
		h.files.changed = false
		h.publishDraft(view)
	}
	return view
}

// watchDraft is noticeDraft for the status, which must not wait for an op that
// is being done.
func (h *Host) watchDraft() {
	if !h.files.mu.TryLock() {
		return
	}
	defer h.files.mu.Unlock()
	h.noticeDraft()
}

// probeName is the name of a file the write probe makes: .bap-probe- and the
// digits CreateTemp puts in place of the star.
var probeName = regexp.MustCompile(`^` + regexp.QuoteMeta(config.ProbePrefix) + `[0-9]+$`)

// writeName is the name of the file that core.Prepare writes beside the one it is
// to replace, whose name is the first group.
var writeName = regexp.MustCompile(`^\.(.+)\.[0-9]+\.tmp$`)

// leftover tells the name of a file that lasts a moment: a probe's, or that of a
// write of one of the program's own files, which holds what that file does. ofConfig
// is that the file is config.yaml or config.previous.yaml.
func leftover(name string) (ok, ofConfig bool) {
	if probeName.MatchString(name) {
		return true, false
	}
	m := writeName.FindStringSubmatch(name)
	if m == nil {
		return false, false
	}
	ofConfig = m[1] == filepath.Base(core.ConfigFilePath) || m[1] == filepath.Base(configSibling(core.ConfigFilePath, "previous"))
	return ofConfig || slices.Contains([]string{
		filepath.Base(configSibling(core.ConfigFilePath, "draft")), authFileName, setupCodeFileName, core.SignInFile,
	}, m[1]), ofConfig
}

// replaceWasCut tells whether the config files may be as a replace of both that
// was cut short leaves them. A Restore renames config.previous.yaml and then
// config.yaml. Between the two, and until the first is put back when the second
// fails, both hold the config that ran (or there is no config.yaml, if it had been
// removed), and the one to be brought back is in the hidden file of its write only.
// The next Apply makes the two differ.
//
// It reads without diskLock, which who asks may hold, and tells yes of a file that
// cannot be read. On Windows a rename that meets one of these reads is tried again.
func replaceWasCut() bool {
	current, existed, err := readConfigFile(core.ConfigFilePath)
	if err != nil || !existed {
		return true
	}
	previous, existed, err := readConfigFile(configSibling(core.ConfigFilePath, "previous"))
	return err != nil || existed && bytes.Equal(current, previous)
}

// leftoverStale is how old such a file is before it is taken away: one that is
// older was left by a crash or a power cut.
const leftoverStale = time.Minute

// sweepLeftovers removes what a crash left in the config folder: regular files
// only, named exactly as leftover knows them, and untouched for olderThan.
// Nothing in a folder below it, nothing else, and no link is followed. What may be
// the only copy of a config stays.
func sweepLeftovers(dir string, olderThan time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	onlyCopy := sync.OnceValue(replaceWasCut)
	for _, entry := range entries {
		ok, ofConfig := leftover(entry.Name())
		if !ok {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) < olderThan || ofConfig && onlyCopy() {
			continue
		}
		_ = os.Remove(path)
	}
}

// writeProbe makes and removes a file in dir, to see whether the folder can be
// written. It first takes away what an earlier probe left. A test replaces it.
var writeProbe = func(dir string) error {
	sweepLeftovers(dir, leftoverStale)
	f, err := os.CreateTemp(dir, config.ProbePrefix+"*")
	if err != nil {
		return err
	}
	name := f.Name()
	err = errors.Join(f.Close(), os.Remove(name))
	return err
}

// configBlock says why a config file at path cannot be changed here, empty
// when it can: it is a link (which is never written through), it is mounted on
// its own (a replacement cannot take its place), or its folder cannot be written.
func configBlock(path string) string {
	if path == "" {
		return ""
	}
	if info, err := os.Lstat(path); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		return "the config file is a symbolic link"
	}
	dir := filepath.Dir(path)
	if file, ok := deviceOf(path); ok {
		if folder, ok := deviceOf(dir); ok && file != folder {
			return "the config file is a mount of its own"
		}
	}
	if err := writeProbe(dir); err != nil {
		return "the config folder cannot be written"
	}
	return ""
}

// probeEvery is how long the status goes on with the answer of the last probe.
var probeEvery = 10 * time.Second

// readOnlyReason is why the config cannot be changed, empty when it can. The
// probe is not repeated at every status.
func (h *Host) readOnlyReason(fresh bool) string {
	if h.opts.Interactive {
		return "reading standard input"
	}
	f := &h.files
	f.probeMu.Lock()
	defer f.probeMu.Unlock()
	if fresh || time.Since(f.probedAt) > probeEvery {
		f.probeReason, f.probedAt = configBlock(core.ConfigFilePath), time.Now()
	}
	return f.probeReason
}

// usersCanRead tells whether the folder can be read by the machine's other
// users. Only the Windows build looks.
var usersCanRead = func(string) bool { return false }

// folderWarning is the warning about a config folder that others can read,
// which holds the login and the draft: empty if there is none. The folder is
// looked at again every probeEvery, so that the warning goes when the access
// list is mended.
func (h *Host) folderWarning() string {
	f := &h.files
	f.folderMu.Lock()
	defer f.folderMu.Unlock()
	if !f.folderAt.IsZero() && time.Since(f.folderAt) < probeEvery {
		return f.folderWarning
	}
	f.folderAt, f.folderWarning = time.Now(), ""
	if path := core.ConfigFilePath; path != "" {
		if dir := filepath.Dir(path); usersCanRead(dir) {
			f.folderWarning = "The config folder can be read by other users of this machine: it holds the login, the config and the draft, so remove Users and Everyone from the access list of " + dir
		}
	}
	return f.folderWarning
}

// draftWarning is the warning about a draft file that is not used.
func (h *Host) draftWarning() string {
	if reason, _ := h.files.refusal(); reason != "" {
		return reason + ", so it is not used and no change is made to it: discard it to start again"
	}
	return ""
}

// changedOnDisk tells whether the file at path is not what the running config
// was loaded from. A file that is not there is not a change: the program says
// so when it starts with none.
func changedOnDisk(path string, running []byte) bool {
	diskLock.RLock()
	defer diskLock.RUnlock()
	disk, err := os.ReadFile(path)
	if err != nil && !exists(path) {
		return false
	}
	return revOf(disk) != revOf(running)
}

// removeDraftFile and writeDraftFile change the draft with the files locked, so
// that no reader has it open (see diskLock).
func removeDraftFile(path string) error {
	diskLock.Lock()
	defer diskLock.Unlock()
	return removeFile(path)
}

func writeDraftFile(path string, data []byte) error {
	diskLock.Lock()
	defer diskLock.Unlock()
	return core.WriteAtomic(path, data)
}

// removeFile deletes a file; one that is not there is as good.
var removeFile = func(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// timeNow is the time of a write; a test sets it.
var timeNow = time.Now
