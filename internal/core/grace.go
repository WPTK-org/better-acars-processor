package core

import "time"

// How long a stop waits for work in flight, and then for it to end once it has
// been cancelled.
const (
	ShutdownGrace = 10 * time.Second
	CancelGrace   = 3 * time.Second
)
