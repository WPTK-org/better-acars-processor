package main

// starter is a module with work that starts with the program, such as loading
// its data.
type starter interface{ start(*store) }

// startModules starts the configured annotators that have something to start.
func startModules(s *store) {
	for _, step := range config.Steps {
		for _, a := range step.Annotate.modules() {
			if module, ok := a.(starter); ok && a.Configured() {
				module.start(s)
			}
		}
	}
}
