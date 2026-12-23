package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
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
func configSibling(path, kind string) string {
	if path == "" {
		return ""
	}
	dot := strings.LastIndex(path, ".")
	if dot <= strings.LastIndexAny(path, `/\`) {
		return path + "." + kind
	}
	return path[:dot] + "." + kind + path[dot:]
}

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
	// data is the text of the draft, nil when there is none.
	data    []byte
	table   *config.StepTable
	savedAt time.Time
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

// load reads the draft file, once for each running config, and works out which
// step is which. The caller holds f.mu. A draft file the program does not read is
// left alone: it is not written over, and ops are refused until it is removed.
// A draft that is the running config, comments included, is not a draft; its
// file is removed by the next write, not here.
//
// shortcut: a draft changed on disk while the program runs is not noticed: the
// copy in memory is used, and the next write replaces the file.
func (h *Host) load(running []byte, gen uint64) {
	f := &h.files
	if f.loaded && f.gen == gen {
		return
	}
	f.loaded, f.gen, f.data, f.table = true, gen, nil, nil
	f.refuse("", false)
	path := h.draftPath()
	diskLock.RLock()
	defer diskLock.RUnlock()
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
	f.table = config.RebuildStepTable(config.StepNodes(running), config.StepNodes(data))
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
	lines, exit := CheckDraftBytes(data, filepath.Dir(core.ConfigFilePath), h.draftPath())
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
		YAML:         ViewYAML{Steps: view.Steps},
		Steps:        f.table.Views(config.StepNodes(running), config.StepNodes(f.data)),
		SavedAt:      f.savedAt.UTC(),
		DeletedSteps: deleted,
		Changes:      config.Changes(running, f.data, f.table),
		Check:        h.checkDraft(f.data),
	}
}

// currentDraft is the view of the draft, nil when there is none.
func (h *Host) currentDraft() *DraftView {
	h.files.mu.Lock()
	defer h.files.mu.Unlock()
	running, _, gen := h.runningConfig()
	h.load(running, gen)
	if h.files.data == nil {
		return nil
	}
	return h.draftView(running, gen)
}

// writeProbe makes and removes a file in dir, to see whether the folder can be
// written. A test replaces it.
var writeProbe = func(dir string) error {
	f, err := os.CreateTemp(dir, ".bap-probe-*")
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
