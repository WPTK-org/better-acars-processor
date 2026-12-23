package app

import (
	"bytes"
	"encoding/json"
	"flag"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Status is what GET /api/status answers, and what the status event carries.
// The names are part of the HTTP API.
type Status struct {
	Version       string             `json:"version"`
	Commit        string             `json:"commit"`
	Now           time.Time          `json:"now"`
	HostStartedAt time.Time          `json:"hostStartedAt"`
	Run           RunStatus          `json:"run"`
	Timezone      string             `json:"timezone"`
	StartOnly     []StartOnlySetting `json:"startOnly"`
	Files         FilesStatus        `json:"files"`
	ReadOnly      *ReadOnlyStatus    `json:"readOnly"`
	Warnings      []string           `json:"warnings"`
	Sources       []SourceStatus     `json:"sources"`
	Counts        Counts             `json:"counts"`
	Recording     RecordingStatus    `json:"recording"`
	// Apply, Replay and Preview are for the jobs to fill in; null while there is none.
	Apply   any `json:"apply"`
	Replay  any `json:"replay"`
	Preview any `json:"preview"`
}

// RunStatus is the Run: its number, its state, and why it is not running.
type RunStatus struct {
	ID        int        `json:"id"`
	State     string     `json:"state"`
	StartedAt *time.Time `json:"startedAt"`
	Mode      string     `json:"mode"`
	Lines     []string   `json:"lines"`
}

// StartOnlySetting is a setting that only the start of the program can change.
type StartOnlySetting struct {
	Key   string `json:"key"`
	Value string `json:"value"`
	SetBy string `json:"setBy"`
	About string `json:"about"`
}

// FilesStatus names the config files and says which exist.
type FilesStatus struct {
	Config         string `json:"config"`
	Draft          string `json:"draft"`
	Previous       string `json:"previous"`
	ConfigExists   bool   `json:"configExists"`
	DraftExists    bool   `json:"draftExists"`
	PreviousExists bool   `json:"previousExists"`
	ChangedOnDisk  bool   `json:"changedOnDisk"`
}

// ReadOnlyStatus is why the config cannot be changed from the page.
type ReadOnlyStatus struct {
	Reason string `json:"reason"`
}

// SourceStatus is one configured connection to a decoder.
type SourceStatus struct {
	Key           string     `json:"key"`
	Name          string     `json:"name"`
	Transport     string     `json:"transport"`
	Host          string     `json:"host"`
	Port          int        `json:"port"`
	State         string     `json:"state"`
	Since         *time.Time `json:"since"`
	Received      uint64     `json:"received"`
	LastMessageAt *time.Time `json:"lastMessageAt"`
}

// Counts are what the Run has counted since it started.
type Counts struct {
	Received     uint64        `json:"received"`
	SkippedLines uint64        `json:"skippedLines"`
	QueueDropped uint64        `json:"queueDropped"`
	QueueDepth   int           `json:"queueDepth"`
	Intake       []IntakeCount `json:"intake"`
	IntakeTotal  uint64        `json:"intakeTotal"`
	// Processed is the messages a filter stopped and those that passed every step.
	Processed      uint64                       `json:"processed"`
	FilteredTotal  uint64                       `json:"filteredTotal"`
	Finished       uint64                       `json:"finished"`
	WaitingDelayed int                          `json:"waitingDelayed"`
	Steps          map[string]map[string]uint64 `json:"steps"`
	Receivers      map[string]ReceiverCount     `json:"receivers"`
}

// IntakeCount is how many messages were dropped at intake for one reason.
type IntakeCount struct {
	Reason string `json:"reason"`
	Count  uint64 `json:"count"`
}

// ReceiverCount is the sends to one receiver that succeeded and that failed.
type ReceiverCount struct {
	Sent   uint64 `json:"sent"`
	Failed uint64 `json:"failed"`
}

// RecordingStatus is the recording of raw lines. Nothing records yet, so it is
// always off.
type RecordingStatus struct {
	Enabled bool       `json:"enabled"`
	Paused  *string    `json:"paused"`
	Lines   int        `json:"lines"`
	Bytes   int        `json:"bytes"`
	From    *time.Time `json:"from"`
	To      *time.Time `json:"to"`
}

// The counts a step has, by what it does. Every step has "reached"; one that
// does none of a kind has none of its counts.
var (
	filterCounts   = []string{"filtered", "passed"}
	annotateCounts = []string{"added", "nothing"}
	sendCounts     = []string{"sent", "failed", "held", "waiting", "killed", "tries"}
)

// stepCountsOf is the counts of each step of a run, by the step's id. The names
// of the counts are those the StepCount tags give.
func stepCountsOf(ids []string, shapes []StepShape) map[string]map[string]uint64 {
	counts := StepCounts.Snapshot()
	out := make(map[string]map[string]uint64, len(ids))
	for i, id := range ids {
		var all map[string]uint64
		if data, err := json.Marshal(counts[id]); err == nil {
			_ = json.Unmarshal(data, &all)
		}
		keep := []string{"reached"}
		if i < len(shapes) {
			if shapes[i].Filters {
				keep = append(keep, filterCounts...)
			}
			if shapes[i].Annotates {
				keep = append(keep, annotateCounts...)
			}
			if shapes[i].Sends {
				keep = append(keep, sendCounts...)
			}
		}
		step := make(map[string]uint64, len(keep))
		for _, name := range keep {
			step[name] = all[name]
		}
		out[id] = step
	}
	return out
}

// utc is t as a pointer for JSON, nil for a time that was never set.
func utc(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	t = t.UTC()
	return &t
}

// Status is the state of the program now.
func (h *Host) Status() Status {
	state, lines := h.State()
	h.mu.Lock()
	run := RunStatus{ID: h.last.id, State: state, StartedAt: utc(h.last.startedAt), Mode: h.mode(), Lines: lines}
	ids, shapes, feeds, zone := h.last.ids, h.last.shapes, h.last.feeds, h.last.timezone
	warnings := slices.Clone(h.warnings)
	running, ranOnce := h.running, h.ranOnce
	runner := h.runner
	h.mu.Unlock()
	if zone == "" {
		zone = "UTC"
	}
	if run.Lines == nil {
		run.Lines = []string{}
	}
	if warnings == nil {
		warnings = []string{}
	}
	return Status{
		Version:       BuildVersion,
		Commit:        BuildCommit,
		Now:           time.Now().UTC(),
		HostStartedAt: h.records.HostStartedAt().UTC(),
		Run:           run,
		// Read once, when the config was committed, by Host.Start.
		Timezone:  zone,
		StartOnly: h.startOnly(),
		Files:     filesStatus(running, ranOnce),
		ReadOnly:  h.readOnly(),
		Warnings:  warnings,
		Sources:   h.sources(feeds, runner != nil),
		Counts:    h.counts(runner, ids, shapes),
		Recording: RecordingStatus{},
	}
}

// mode is how this process runs its pipeline.
func (h *Host) mode() string {
	switch {
	case h.opts.Interactive:
		return "stdin"
	case core.DryRun:
		return "dry-run"
	}
	return "normal"
}

// readOnly is why the config cannot be changed, nil when it can.
// shortcut: only standard input is detected; the write probe, a mount of its
// own and a symlink come with the draft files.
func (h *Host) readOnly() *ReadOnlyStatus {
	if h.opts.Interactive {
		return &ReadOnlyStatus{Reason: "reading standard input"}
	}
	return nil
}

// flagGiven says whether the flag named name was set on the command line.
// commandLine is the flags the program was started with. A variable for tests.
var commandLine = flag.CommandLine

func flagGiven(name string) bool {
	given := false
	commandLine.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

// startOnly lists what only the start of the program sets, with what set it. A
// flag wins over a variable, which wins over the config file.
func (h *Host) startOnly() []StartOnlySetting {
	listen, listenBy := h.opts.Listen, "default"
	switch {
	case ListenFlag != "":
		listenBy = "flag"
	case os.Getenv(ListenEnv) != "":
		listenBy = "environment"
	case h.opts.FileListen != "":
		listenBy = "config file"
	}
	if listen == "" {
		listen = ListenOff
	}
	profile, profileBy := "off", "default"
	if h.opts.ProfilePort != 0 {
		profile = strconv.Itoa(h.opts.ProfilePort)
	}
	switch {
	case ProfilePortFlag != 0:
		profileBy = "flag"
	case os.Getenv(ProfilePortEnv) != "":
		profileBy = "environment"
	case h.opts.FileProfilePort != 0:
		profileBy = "config file"
	}
	configBy := "default"
	switch {
	case flagGiven("c"):
		configBy = "flag"
	case os.Getenv(ConfigEnv) != "":
		configBy = "environment"
	}
	logBy := "default"
	if LogFilePath != "" {
		logBy = "flag"
	}
	// -dry-run and -i have no variable or file key: they are set by the flag or not at all.
	flagBy := func(on bool) string {
		if on {
			return "flag"
		}
		return "default"
	}
	return []StartOnlySetting{
		{"-listen", listen, listenBy, "Where the web interface listens. off turns it off."},
		{"-c", core.ConfigFilePath, configBy, "The config file the program reads and the page changes."},
		{"-log", LogFilePath, logBy, "Where the log is written. Empty is standard error."},
		{"-profile-port", profile, profileBy, "Debugging only: a port on this machine for the Go profiler."},
		{"-dry-run", onOff(core.DryRun), flagBy(core.DryRun), "Log what would be sent instead of sending it."},
		{"-i", onOff(h.opts.Interactive), flagBy(h.opts.Interactive), "Read messages from standard input only."},
	}
}

// sibling is the path of a file beside the config that is named after it:
// config.yaml has config.draft.yaml.
// shortcut: made here for the status; the draft's own code is to own the names.
func sibling(config, kind string) string {
	if config == "" {
		return ""
	}
	dot := strings.LastIndex(config, ".")
	if dot <= strings.LastIndexAny(config, `/\`) {
		return config + "." + kind
	}
	return config[:dot] + "." + kind + config[dot:]
}

func exists(path string) bool {
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// filesStatus is where the config and its draft and previous copies are, and
// whether the file on disk is no longer the one the Run started with. A file
// that is not there is what an empty config started from.
func filesStatus(running []byte, ranOnce bool) FilesStatus {
	path := core.ConfigFilePath
	f := FilesStatus{Config: path, Draft: sibling(path, "draft"), Previous: sibling(path, "previous")}
	f.ConfigExists, f.DraftExists, f.PreviousExists = exists(path), exists(f.Draft), exists(f.Previous)
	if ranOnce && path != "" {
		disk, err := os.ReadFile(path)
		f.ChangedOnDisk = !bytes.Equal(disk, running) && (err == nil || f.ConfigExists)
	}
	return f
}

// sources lists the configured connections with their state. up says whether a
// Run is up: without one every source is off.
func (h *Host) sources(feeds []core.Feed, up bool) []SourceStatus {
	list := []SourceStatus{}
	if h.opts.Interactive {
		return list
	}
	states := sourceStates()
	received := Received.Snapshot()
	for _, f := range feeds {
		if !f.Used() {
			continue
		}
		s := SourceStatus{Key: f.Setting, Name: f.Name, Transport: f.Transport, Host: f.Host, Port: f.Port, State: "off", Received: received[f.Name]}
		if s.Transport == "" {
			s.Transport = core.TransportTCP
		}
		if up {
			st := states[f.Name]
			s.LastMessageAt = utc(st.LastMessageAt)
			switch {
			case st.Listening:
				s.State, s.Since = "listening", utc(st.Since)
			case !f.Listens() && !st.ConnectedAt.IsZero():
				s.State, s.Since = "connected", utc(st.ConnectedAt)
			default:
				s.State, s.Since = "disconnected", utc(st.Since)
			}
		}
		list = append(list, s)
	}
	return list
}

// counts is what the Run has counted, with the steps of the config it started.
func (h *Host) counts(runner *Runner, ids []string, shapes []StepShape) Counts {
	depth, waiting := 0, 0
	if runner != nil {
		if runner.Depth != nil {
			depth = runner.Depth()
		}
		if runner.Queue != nil && runner.Queue.State != nil {
			waiting = runner.Queue.State.WaitingDelayed()
		}
	}
	dropped := DroppedMessages.Snapshot()
	intake := []IntakeCount{}
	for _, reason := range slices.Sorted(maps.Keys(dropped)) {
		intake = append(intake, IntakeCount{reason, dropped[reason]})
	}
	receivers := map[string]ReceiverCount{}
	for name, n := range core.SentTo.Snapshot() {
		c := receivers[name]
		c.Sent = n
		receivers[name] = c
	}
	for name, n := range core.SendFailures.Snapshot() {
		c := receivers[name]
		c.Failed = n
		receivers[name] = c
	}
	filtered, finished := FilteredBy.Total(), Finished.Load()
	return Counts{
		Received: Received.Total(), SkippedLines: BadLines.Load(), QueueDropped: QueueDrops.Load(), QueueDepth: depth,
		Intake: intake, IntakeTotal: DroppedMessages.Total(),
		Processed: filtered + finished, FilteredTotal: filtered, Finished: finished, WaitingDelayed: waiting,
		Steps: stepCountsOf(ids, shapes), Receivers: receivers,
	}
}

func (h *Host) registerStatus(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, h.Status())
	})
	mux.HandleFunc("GET /api/schema", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(SchemaJSON)
	})
}

// writeJSON answers with v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v) // the client went away
}

// SchemaJSON is the JSON schema of the config file, which the program embeds.
var SchemaJSON []byte
