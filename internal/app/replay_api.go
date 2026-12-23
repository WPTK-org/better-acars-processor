package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strconv"
	"time"
)

// registerReplayAPI adds the routes for replay.
func (h *Host) registerReplayAPI(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/replay", h.servePostReplay)
	mux.HandleFunc("GET /api/replay", h.serveGetReplay)
	mux.HandleFunc("DELETE /api/replay", h.serveDeleteReplay)
	mux.HandleFunc("GET /api/replay/rows", h.serveReplayRows)
}

// parseRange reads the range of a replay: "all", {"last":n} or {"from","to"}.
func parseRange(raw json.RawMessage) (rng recRange, ok bool) {
	var word string
	if json.Unmarshal(raw, &word) == nil {
		return recRange{}, word == "all"
	}
	var obj struct {
		Last *int       `json:"last"`
		From *time.Time `json:"from"`
		To   *time.Time `json:"to"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&obj) != nil {
		return rng, false
	}
	switch {
	case obj.Last != nil && obj.From == nil && obj.To == nil:
		if *obj.Last < 1 || *obj.Last > replayMaxLines {
			return rng, false
		}
		return recRange{last: *obj.Last}, true
	case obj.Last == nil && (obj.From != nil || obj.To != nil):
		if obj.From != nil {
			rng.from = obj.From.UTC()
		}
		if obj.To != nil {
			rng.to = obj.To.UTC()
		}
		return rng, rng.to.IsZero() || rng.from.IsZero() || !rng.to.Before(rng.from)
	}
	return rng, false
}

// servePostReplay answers POST /api/replay: the replay starts, and the job is
// the answer. A preview in progress gives way.
func (h *Host) servePostReplay(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Range json.RawMessage `json:"range"`
	}
	if !readOps(w, r, &body) {
		return
	}
	rng, ok := parseRange(body.Range)
	if !ok {
		authError(w, http.StatusUnprocessableEntity, "range", map[string]any{"message": `the range is "all", {"last": n} or {"from": time, "to": time}`})
		return
	}
	job, refusal := h.startReplay(rng)
	if refusal != nil {
		authError(w, refusal.status, refusal.code, refusal.extra)
		return
	}
	authReply(w, http.StatusAccepted, map[string]any{"replay": job})
}

// serveGetReplay answers GET /api/replay: the latest job and the last result.
func (h *Host) serveGetReplay(w http.ResponseWriter, _ *http.Request) {
	job, result := h.replayResult()
	authReply(w, http.StatusOK, map[string]any{"job": job, "result": result})
}

// serveDeleteReplay answers DELETE /api/replay: the replay that runs is stopped
// and the result before it is kept.
func (h *Host) serveDeleteReplay(w http.ResponseWriter, _ *http.Request) {
	if !h.stopReplay() {
		authError(w, http.StatusNotFound, "not_running", nil)
		return
	}
	authReply(w, http.StatusNoContent, nil)
}

// maxRowsPage is the most rows one request returns.
const maxRowsPage = 100

// serveReplayRows answers GET /api/replay/rows: a page of the last result's rows.
func (h *Host) serveReplayRows(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	change := q.Get("change")
	if change == "" {
		change = "all"
	}
	number := func(name string, def int) (int, bool) {
		text := q.Get(name)
		if text == "" {
			return def, true
		}
		n, err := strconv.Atoi(text)
		return n, err == nil && n >= 0
	}
	offset, okOffset := number("offset", 0)
	limit, okLimit := number("limit", 50)
	switch change {
	case "all", ChangeNewly, ChangeNoLonger, ChangeSame:
	default:
		okOffset = false
	}
	if !okOffset || !okLimit {
		authError(w, http.StatusUnprocessableEntity, "query", map[string]any{"message": "change is newly, nolonger, same or all; offset and limit are numbers"})
		return
	}
	total, rows := h.replayRows(change, offset, min(limit, maxRowsPage))
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "rows": rows})
}
