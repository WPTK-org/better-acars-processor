package app

import (
	"net/http"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	"gorm.io/gorm"
)

// Handler is the web server's routes, behind the edge (edge.go): the Host
// check, the cross-site checks, the headers and the session gate. It sends no
// CORS headers, so other web pages cannot read the replies. Each feature adds
// its routes from its own file, in the register functions below. A route needs a
// session unless ruleFor names it open.
func (h *Host) Handler() http.Handler {
	mux := http.NewServeMux()
	h.registerHealth(mux)
	h.registerRunRoutes(mux)
	h.registerStatic(mux)
	h.registerStatus(mux)
	h.registerMessagesAPI(mux)
	h.registerEvents(mux)
	h.registerConfigAPI(mux)
	h.registerApplyAPI(mux)
	h.registerReplayAPI(mux)
	h.registerLLMAPI(mux)
	h.registerAuthRoutes(mux)
	h.registerAccess(mux)
	return h.edge(mux)
}

func (h *Host) registerHealth(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		// A program with no pipeline is not well, though the server answers. The
		// lines say what is wrong with the config, which is for the owner.
		if state, lines := h.State(); state == RunFailed {
			text := "not running\n"
			if detailAllowed(r) {
				text += joinLines(lines)
			}
			http.Error(w, text, http.StatusServiceUnavailable)
			return
		}
		serveHealth(w, r)
	})
}

// registerRunRoutes adds the routes that read the current Run. They answer
// from nothing while none is up, and from the new one after a restart.
func (h *Host) registerRunRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if !h.metricsAllowed(r) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			authError(w, http.StatusUnauthorized, "login", nil)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		depth := 0
		if run := h.run(); run != nil && run.Depth != nil {
			depth = run.Depth()
		}
		writeMetrics(w, depth, h.runStartedAt())
	})
	tracks := func(serve func(http.ResponseWriter, *http.Request, *gorm.DB) error) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			run := h.run()
			switch {
			case run == nil:
				notRunning(w)
			case !run.Tracks:
				http.NotFound(w, r)
			default:
				switch err := serve(w, r, run.DB); {
				case err == nil:
				case h.run() != run:
					// It ended while its database was read.
					notRunning(w)
				default:
					log.Warn(core.Attention("unable to read positions: %v", err))
					http.Error(w, "unable to read positions", http.StatusInternalServerError)
				}
			}
		}
	}
	mux.HandleFunc("GET /api/tracks", tracks(serveTracks))
	mux.HandleFunc("GET /api/tracks/{aircraft}", tracks(serveTrack))
}

// notRunning is the answer of a route that needs a Run while there is none.
func notRunning(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = w.Write([]byte(`{"error":"not_running"}` + "\n"))
}

func joinLines(lines []string) (text string) {
	for _, line := range lines {
		text += line + "\n"
	}
	return text
}
