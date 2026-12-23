package app

import (
	"net/http"
	"regexp"
	"time"
)

// messageID is the id of a record: m and a number.
var messageID = regexp.MustCompile(`^m[0-9]{1,18}$`)

// MessagesView is what GET /api/messages answers. The names are part of the
// HTTP API.
type MessagesView struct {
	Kept          int `json:"kept"`
	KeptAttention int `json:"keptAttention"`
	AttentionCap  int `json:"attentionCap"`
	// Total is the messages processed since Since, which is when the Host
	// started, so that Kept is never more than Total.
	Total uint64    `json:"total"`
	Since time.Time `json:"since"`
	// Preview is the draft's preview of these records, once there is one.
	Preview  any      `json:"preview"`
	Messages []Record `json:"messages"`
}

// Messages is the kept records, newest first.
func (h *Host) Messages() MessagesView {
	list := h.records.List()
	if list == nil {
		list = []Record{}
	}
	kept, attention := h.records.Kept()
	return MessagesView{
		Kept: kept, KeptAttention: attention, AttentionCap: attentionRecords,
		Total: h.records.ProcessedTotal(), Since: h.records.HostStartedAt().UTC(),
		Preview:  h.previewStatus(),
		Messages: list,
	}
}

func (h *Host) registerMessagesAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/messages", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, h.Messages())
	})
	mux.HandleFunc("GET /api/messages/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !messageID.MatchString(id) {
			authError(w, http.StatusNotFound, "not_found", nil)
			return
		}
		rec, ok := h.records.Get(id)
		if !ok {
			authError(w, http.StatusNotFound, "not_kept", map[string]any{"message": "this message is no longer kept"})
			return
		}
		writeJSON(w, http.StatusOK, rec)
	})
}
