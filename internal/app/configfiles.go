package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
// revision. It is not read again from disk: a file that was changed after the
// start is not what runs.
func (h *Host) runningConfig() (data []byte, rev string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.running, revOf(h.running)
}

// configFiles is what the Host keeps of the draft: its text and which of its
// steps is which. A mutex of its own is held for a whole op, so ops are done
// one at a time and read the file once.
type configFiles struct {
	mu     sync.Mutex
	loaded bool
	// data is the text of the draft, nil when there is none.
	data    []byte
	table   *config.StepTable
	savedAt time.Time

	probeMu     sync.Mutex
	probedAt    time.Time
	probeReason string

	folderOnce    sync.Once
	folderWarning string
}

// forget makes the Host read the draft from disk again, as it must when the
// running config is replaced.
func (f *configFiles) forget() {
	f.mu.Lock()
	f.loaded = false
	f.mu.Unlock()
}

// load reads the draft file, once, and works out which step is which. The
// caller holds f.mu.
func (h *Host) load(running []byte) {
	f := &h.files
	if f.loaded {
		return
	}
	f.loaded, f.data, f.table = true, nil, nil
	path := h.draftPath()
	file, err := os.Open(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Warn(core.Attention("the draft %s cannot be read: %v", path, err))
		}
		return
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, config.MaxDraft+1))
	if err != nil || len(data) > config.MaxDraft {
		log.Warn(core.Attention("the draft %s is not used: it cannot be read or is larger than 1 MiB", path))
		return
	}
	if config.Equivalent(running, data) {
		// Nothing in it that is not running: it is not a draft.
		_ = os.Remove(path)
		return
	}
	f.data = data
	f.table = config.RebuildStepTable(config.StepNodes(running), config.StepNodes(data))
	f.savedAt = time.Now()
	if info, err := file.Stat(); err == nil {
		f.savedAt = info.ModTime()
	}
}

// ViewYAML is the YAML of a config: all of it and each step.
type ViewYAML struct {
	Document string   `json:"document"`
	Steps    []string `json:"steps"`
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
func (h *Host) checkDraft(data []byte) CheckView {
	lines, exit := CheckBytes(data, filepath.Dir(core.ConfigFilePath), h.draftPath())
	return CheckView{OK: exit == 0, Exit: exit, Lines: lines}
}

// draftView builds what the page is told of the draft.
func (h *Host) draftView(running []byte) *DraftView {
	f := &h.files
	view := config.View(f.data, filepath.Dir(core.ConfigFilePath))
	deleted := append([]string{}, f.table.Deleted...)
	return &DraftView{
		Rev:          revOf(f.data),
		File:         view.File,
		Effective:    view.Effective,
		YAML:         ViewYAML{Document: view.Document, Steps: view.Steps},
		Steps:        f.table.Views(config.StepNodes(running), config.StepNodes(f.data)),
		SavedAt:      f.savedAt.UTC(),
		DeletedSteps: deleted,
		Changes:      config.Changes(running, f.data, f.table),
		Check:        h.checkDraft(f.data),
	}
}

// currentDraft is the view of the draft, nil when there is none.
func (h *Host) currentDraft() *DraftView {
	running, _ := h.runningConfig()
	h.files.mu.Lock()
	defer h.files.mu.Unlock()
	h.load(running)
	if h.files.data == nil {
		return nil
	}
	return h.draftView(running)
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
const probeEvery = 10 * time.Second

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
// which holds the login and the draft: empty if there is none.
func (h *Host) folderWarning() string {
	f := &h.files
	f.folderOnce.Do(func() {
		if dir := filepath.Dir(core.ConfigFilePath); core.ConfigFilePath != "" && usersCanRead(dir) {
			f.folderWarning = "the config folder " + dir + " can be read by other users of this machine: it holds the login, the config and the draft, so remove Users and Everyone from its access list"
		}
	})
	return f.folderWarning
}

// changedOnDisk tells whether the file at path is not what the running config
// was loaded from. A file that is not there is not a change: the program says
// so when it starts with none.
func changedOnDisk(path string, running []byte) bool {
	disk, err := os.ReadFile(path)
	if err != nil && !exists(path) {
		return false
	}
	return revOf(disk) != revOf(running)
}

// removeFile deletes a file; one that is not there is as good.
func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// timeNow is the time of a write; a test sets it.
var timeNow = time.Now
