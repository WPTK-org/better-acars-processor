package main

import "time"

// How long a stop waits for work in flight, and then for it to end once it has
// been cancelled.
const (
	shutdownGrace = 10 * time.Second
	cancelGrace   = 3 * time.Second
)
