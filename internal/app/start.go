package app

import (
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// starter is a module with work that starts with the program, such as loading
// its data.
type starter interface{ Start(*core.Store) }

// StartModules starts the configured annotators that have something to start.
func StartModules(s *core.Store) {
	for _, step := range config.Active.Steps {
		for _, a := range step.Annotate.Modules() {
			if module, ok := a.(starter); ok && a.Configured() {
				module.Start(s)
			}
		}
	}
}
