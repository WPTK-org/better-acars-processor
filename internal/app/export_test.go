package app

// Run is the Host's current Runner, for tests in app_test.
func (h *Host) Run() *Runner { return h.run() }

// StartOnlyKeys is startOnlyKeys, for tests in app_test.
var StartOnlyKeys = startOnlyKeys
