package app

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
)

// registerConfigAPI adds the routes for the config views and the draft.
func (h *Host) registerConfigAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", h.serveConfig)
	mux.HandleFunc("POST /api/draft/ops", h.serveDraftOps)
	mux.HandleFunc("DELETE /api/draft", h.serveDraftDelete)
	mux.HandleFunc("POST /api/draft/check", h.serveDraftCheck)
}

// configReadLimit is the most of the config file that is read: the draft may
// not pass 1 MiB (the body limit), so a bigger file is not one this program
// made.
const configReadLimit = 4 << 20

// savedConfig is the text of the config file as it is now, empty when there is
// none.
func savedConfig() ([]byte, error) {
	diskLock.RLock()
	defer diskLock.RUnlock()
	f, err := os.Open(core.ConfigFilePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, configReadLimit+1))
	if err == nil && len(data) > configReadLimit {
		err = errors.New("too large")
	}
	return data, err
}

// serveConfig answers GET /api/config: the config as written, as it loads and
// the defaults. No secret is in the answer: not a literal one, nor what a
// ${NAME} or file: value stands for (see config.View). The running config is
// the text the Host loaded, and the draft is the one it keeps.
func (h *Host) serveConfig(w http.ResponseWriter, _ *http.Request) {
	data, rev, _ := h.runningConfig()
	view := config.View(data, filepath.Dir(core.ConfigFilePath))
	steps := make([]map[string]string, len(view.Steps))
	for i, id := range StepIDs(len(view.Steps)) {
		steps[i] = map[string]string{"id": id}
	}
	settings, modules := config.Defaults()
	var draft any
	if d := h.currentDraft(); d != nil {
		draft = d
	}
	authReply(w, http.StatusOK, map[string]any{
		"running": map[string]any{
			"rev":        rev,
			"file":       view.File,
			"effective":  view.Effective,
			"unexpanded": view.Unexpanded,
			"yaml":       map[string]any{"steps": view.Steps},
			"steps":      steps,
		},
		"draft":    draft,
		"defaults": map[string]any{"settings": settings, "modules": modules},
	})
}

// publishDraft sends the draft event: the draft, or null when there is none.
func (h *Host) publishDraft(d *DraftView) {
	// What the draft did to the records is out of date, and the preview runs again.
	rev := ""
	if d != nil {
		rev = d.Rev
	}
	h.draftChanged(rev)
	if d == nil {
		h.PublishEvent(EventDraft, map[string]any{"draft": nil})
		return
	}
	h.PublishEvent(EventDraft, map[string]any{"draft": d})
}

// refuseReadOnly answers a write that cannot be made; it reports whether it did.
// A draft op goes by the reason the status already holds (fresh is false), so
// that a burst of edits does not make a probe file each; only Apply and Restore
// ask for a fresh probe.
func (h *Host) refuseReadOnly(w http.ResponseWriter, fresh bool) bool {
	if reason := h.readOnlyReason(fresh); reason != "" {
		authError(w, http.StatusConflict, "readonly", map[string]any{"reason": reason})
		return true
	}
	return false
}

// writeFailed answers a draft write or removal that failed with err: the folder
// may have gone read-only since the last probe, so the held reason is looked at
// again, and the answer is 409 readonly with it (or with what failed and why,
// when the folder can be written after all). The log has the whole error.
func (h *Host) writeFailed(w http.ResponseWriter, what string, err error) {
	log.Error(core.Attention("%s: %v", what, err))
	reason := h.readOnlyReason(true)
	switch {
	case reason != "":
	case errors.Is(err, fs.ErrPermission) && isWindows:
		reason = what + ": another program may have it open: close it there and try again"
	default:
		reason = what + ": " + replaceReason(err)
	}
	authError(w, http.StatusConflict, "readonly", map[string]any{"reason": reason})
}

// draftBody is the body of POST /api/draft/ops.
type draftBody struct {
	Rev string      `json:"rev"`
	Ops []config.Op `json:"ops"`
	// Password is the login password, given to prove who is asking for this one
	// request. It is checked and dropped; it is never kept, logged or answered.
	Password string `json:"password,omitempty"`
}

// readOps reads a body of at most bodyMax into v, with its numbers kept as
// written, and answers for itself when it cannot.
func readOps(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeOps(w, r, v, false)
}

// readOptionalOps is readOps for a route whose body may be left out, which is
// then as if it were {}.
func readOptionalOps(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeOps(w, r, v, true)
}

func decodeOps(w http.ResponseWriter, r *http.Request, v any, optional bool) bool {
	r.Body = http.MaxBytesReader(w, r.Body, bodyMax)
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	dec.DisallowUnknownFields()
	err := dec.Decode(v)
	if optional && errors.Is(err, io.EOF) {
		return true
	}
	var tooBig *http.MaxBytesError
	switch {
	case errors.As(err, &tooBig):
		authError(w, http.StatusRequestEntityTooLarge, "too_large", nil)
		return false
	case err != nil || dec.More():
		authError(w, http.StatusBadRequest, "bad_json", nil)
		return false
	}
	return true
}

// serveDraftOps answers POST /api/draft/ops: the ops are done together or not
// at all, on the draft or, when there is none, on a copy of the running config.
func (h *Host) serveDraftOps(w http.ResponseWriter, r *http.Request) {
	if h.refuseReadOnly(w, false) {
		return
	}
	var body draftBody
	if !readOps(w, r, &body) {
		return
	}
	// Before the lock: the check hashes the password, which takes a while.
	confirmed := false
	if body.Password != "" {
		confirmed = h.Auth().confirm(w, r, body.Password)
		// The field is emptied so that nothing below can read it; the bytes the
		// decoder read stay in memory until they are overwritten.
		body.Password = ""
		if !confirmed {
			return
		}
	}
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	if h.jobBusy(w) {
		return
	}
	running, runningRev, gen := h.runningConfig()
	h.load(running, gen)
	if h.refuseUnusableDraft(w) {
		return
	}
	rev := runningRev
	if f.data != nil {
		rev = revOf(f.data)
	}
	if body.Rev != rev {
		h.revConflict(w, running, gen)
		return
	}
	edit, err := config.ApplyOpsConfirmed(running, f.data, f.table, body.Ops, filepath.Dir(core.ConfigFilePath), confirmed)
	if err != nil {
		answerOpError(w, err)
		return
	}
	if edit.SameAsRunning {
		had := f.data != nil
		if err := removeDraftFile(h.draftPath()); err != nil {
			h.writeFailed(w, "the draft cannot be removed", err)
			return
		}
		f.data, f.table, f.stamp, f.changed = nil, nil, fileStamp{}, false
		if had {
			h.publishDraft(nil)
		}
		authReply(w, http.StatusOK, map[string]any{"draft": nil})
		return
	}
	if err := writeDraftFile(h.draftPath(), edit.Data); err != nil {
		h.writeFailed(w, "the draft cannot be written", err)
		return
	}
	f.data, f.table, f.savedAt, f.stamp, f.changed = edit.Data, edit.Table, timeNow(), stampOf(h.draftPath()), false
	view := h.draftView(running, gen)
	h.publishDraft(view)
	authReply(w, http.StatusOK, map[string]any{"draft": view})
}

// refuseUnusableDraft answers an op when there is a draft file that the program
// does not read: it is not written over, so what is in it is not lost. The
// caller holds f.mu and has loaded.
func (h *Host) refuseUnusableDraft(w http.ResponseWriter) bool {
	reason, tooBig := h.files.refusal()
	switch {
	case reason == "":
		return false
	case tooBig:
		authError(w, http.StatusRequestEntityTooLarge, "too_large", map[string]any{"message": reason + ": discard it to start again"})
	default:
		authError(w, http.StatusConflict, "readonly", map[string]any{"reason": reason + ": discard it to start again"})
	}
	return true
}

// revConflict answers that the page worked from a draft that has changed.
func (h *Host) revConflict(w http.ResponseWriter, running []byte, gen uint64) {
	var draft any
	if h.files.data != nil {
		draft = h.draftView(running, gen)
	}
	authError(w, http.StatusConflict, "rev", map[string]any{"draft": draft})
}

// answerOpError says why ops were refused.
func answerOpError(w http.ResponseWriter, err error) {
	var (
		op      *config.OpError
		yamlErr *config.YAMLError
		outside *config.OutsideError
		exists  *config.ExistsError
		limit   *config.LimitError
		needed  *config.SecretNeededError
		ref     *config.ReferenceError
	)
	switch {
	case errors.As(err, &op):
		authError(w, http.StatusUnprocessableEntity, "op", map[string]any{"index": op.Index, "message": op.Message})
	case errors.As(err, &yamlErr):
		authError(w, http.StatusUnprocessableEntity, "yaml", map[string]any{"index": yamlErr.Index, "line": yamlErr.Line, "message": yamlErr.Message})
	case errors.As(err, &outside):
		authError(w, http.StatusUnprocessableEntity, "outside_folder", map[string]any{"index": outside.Index, "path": outside.Path, "message": outside.Error()})
	case errors.As(err, &exists):
		authError(w, http.StatusUnprocessableEntity, "exists", map[string]any{"index": exists.Index, "path": exists.Path, "message": exists.Error()})
	case errors.As(err, &needed):
		authError(w, http.StatusUnprocessableEntity, "secret_needed", map[string]any{"index": needed.Index, "paths": needed.Paths, "message": needed.Error()})
	case errors.As(err, &ref):
		authError(w, http.StatusUnprocessableEntity, "reference", map[string]any{"index": ref.Index, "path": ref.Path, "message": ref.Error()})
	case errors.As(err, &limit):
		authError(w, http.StatusRequestEntityTooLarge, "too_large", map[string]any{"message": limit.Message})
	default:
		authError(w, http.StatusInternalServerError, "internal", nil)
	}
}

// serveDraftDelete answers DELETE /api/draft: the page throws the draft away. A
// draft file the program does not read is thrown away whatever the revision.
func (h *Host) serveDraftDelete(w http.ResponseWriter, r *http.Request) {
	if h.refuseReadOnly(w, false) {
		return
	}
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	if h.jobBusy(w) {
		return
	}
	running, _, gen := h.runningConfig()
	h.load(running, gen)
	unusable, _ := f.refusal()
	if f.data == nil && unusable == "" {
		authError(w, http.StatusNotFound, "no_draft", nil)
		return
	}
	if unusable == "" && strings.Trim(r.Header.Get("If-Match"), `"`) != revOf(f.data) {
		h.revConflict(w, running, gen)
		return
	}
	if err := removeDraftFile(h.draftPath()); err != nil {
		h.writeFailed(w, "the draft cannot be removed", err)
		return
	}
	f.loaded, f.data, f.table, f.stamp, f.changed = false, nil, nil, fileStamp{}, false
	h.publishDraft(nil)
	authReply(w, http.StatusNoContent, nil)
}

// serveDraftCheck answers POST /api/draft/check: the check, run again.
func (h *Host) serveDraftCheck(w http.ResponseWriter, r *http.Request) {
	var body struct{}
	if !readOps(w, r, &body) {
		return
	}
	f := &h.files
	f.mu.Lock()
	defer f.mu.Unlock()
	running, _, gen := h.runningConfig()
	h.load(running, gen)
	if f.data == nil {
		authError(w, http.StatusNotFound, "no_draft", nil)
		return
	}
	authReply(w, http.StatusOK, map[string]any{"check": h.checkDraft(f.data)})
}
