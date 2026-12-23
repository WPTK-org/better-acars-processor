package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// configReadLimit is the most of the config file that is read: the draft may
// not pass 1 MiB (the body limit), so a bigger file is not one this program
// made.
const configReadLimit = 4 << 20

// registerConfigAPI adds the routes for the config views.
func (h *Host) registerConfigAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/config", h.serveConfig)
}

// runningConfig is the text of the config the program runs. A file that is not
// there is an empty config.
//
// shortcut: this reads the file again, so it differs from what runs when the
// file was changed after the start. The draft's pull request makes the Host
// keep the bytes it started with and replaces this.
func runningConfig() ([]byte, error) { return savedConfig() }

// savedConfig is the text of the config file as it is now, empty when there is
// none.
func savedConfig() ([]byte, error) {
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
// ${NAME} or file: value stands for (see config.View).
func (h *Host) serveConfig(w http.ResponseWriter, _ *http.Request) {
	data, err := runningConfig()
	if err != nil {
		// Nothing of the error: it names a path.
		authError(w, http.StatusInternalServerError, "config_unreadable", nil)
		return
	}
	view := config.View(data, filepath.Dir(core.ConfigFilePath))
	steps := make([]map[string]string, len(view.Steps))
	for i := range steps {
		steps[i] = map[string]string{"id": "s" + strconv.Itoa(i+1)}
	}
	sum := sha256.Sum256(data)
	settings, modules := config.Defaults()
	authReply(w, http.StatusOK, map[string]any{
		"running": map[string]any{
			"rev":       hex.EncodeToString(sum[:]),
			"file":      view.File,
			"effective": view.Effective,
			"yaml":      map[string]any{"steps": view.Steps},
			"steps":     steps,
		},
		"draft":    nil,
		"defaults": map[string]any{"settings": settings, "modules": modules},
	})
}
