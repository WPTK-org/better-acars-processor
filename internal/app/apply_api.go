package app

import "net/http"

// registerApplyAPI adds the routes for apply, restore and reload.
func (h *Host) registerApplyAPI(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/apply", h.serveApply)
	mux.HandleFunc("POST /api/restore", h.serveRestore)
	mux.HandleFunc("POST /api/reload", h.serveReload)
}

// serveApply answers POST /api/apply: the draft the page worked on is put in
// the place of the config, and the program restarts on it.
func (h *Host) serveApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Rev         string `json:"rev"`
		Overwrite   bool   `json:"overwrite"`
		DropWaiting bool   `json:"dropWaiting"`
	}
	if !readOps(w, r, &body) {
		return
	}
	h.answerJob(w, jobRequest{kind: JobApply, rev: body.Rev, overwrite: body.Overwrite, dropWaiting: body.DropWaiting})
}

// serveRestore answers POST /api/restore: the config and the one before it
// change places.
func (h *Host) serveRestore(w http.ResponseWriter, r *http.Request) {
	h.answerJobWithDrop(w, r, JobRestore)
}

// serveReload answers POST /api/reload: the file on disk is checked and run.
func (h *Host) serveReload(w http.ResponseWriter, r *http.Request) {
	h.answerJobWithDrop(w, r, JobReload)
}

// answerJobWithDrop answers the routes whose body is optional.
func (h *Host) answerJobWithDrop(w http.ResponseWriter, r *http.Request, kind string) {
	var body struct {
		DropWaiting bool `json:"dropWaiting"`
	}
	if !readOptionalOps(w, r, &body) {
		return
	}
	h.answerJob(w, jobRequest{kind: kind, dropWaiting: body.DropWaiting})
}

// answerJob starts the job and answers 202 with it, or says why it was refused.
func (h *Host) answerJob(w http.ResponseWriter, req jobRequest) {
	job, refusal := h.startJob(req)
	if refusal != nil {
		authError(w, refusal.status, refusal.code, refusal.extra)
		return
	}
	authReply(w, http.StatusAccepted, map[string]any{"apply": job})
}
