package core

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"gorm.io/gorm"
)

var (
	// Settings are the ACARSProcessorSettings of the loaded config.
	Settings = new(ACARSProcessorSettings)
	// DB is the open database.
	DB             = new(gorm.DB)
	ConfigFilePath = DefaultConfigPath
	// CompiledRegexes are the config's expressions, compiled when it is loaded.
	CompiledRegexes = PrecompiledRegex{}
	// Set by -dry-run: receivers are not called.
	DryRun bool
	// AgeUnknown is set by a replay of the recording, which does not say when a line
	// was received: FilterNow is the time the message itself says there, so how old
	// it was cannot be told.
	AgeUnknown bool
)

// FilterNow is what the time-based filters take as now. A replay makes it the
// recorded time of the message in hand, so that they act as they would have
// when it arrived.
var FilterNow = time.Now

// The context of the run in progress, behind an atomic pointer so that work
// that outlives its run cannot race with the next one's start.
var shutdown atomic.Pointer[context.Context]

// Shutdown is cancelled when the run stops and work in flight has had its time,
// which cancels the calls. Until something sets it, it is never cancelled.
func Shutdown() context.Context {
	if p := shutdown.Load(); p != nil {
		return *p
	}
	return context.Background()
}

// shutdownSets are the contexts of the runs that have set one and not yet put it
// back, oldest first. The current one, which Shutdown reads, is the newest.
var (
	shutdownMu   sync.Mutex
	shutdownSets []*context.Context
)

// SetShutdown makes ctx the shutdown context and returns the function that takes
// it back. The restore removes only this set, so overlapping runs may end in
// any order: the newest set that is left is current, and when none is, Shutdown
// is never cancelled again. Calling the restore twice does no harm.
func SetShutdown(ctx context.Context) (restore func()) {
	mine := &ctx
	shutdownMu.Lock()
	shutdownSets = append(shutdownSets, mine)
	shutdown.Store(mine)
	shutdownMu.Unlock()
	return func() {
		shutdownMu.Lock()
		defer shutdownMu.Unlock()
		for i, p := range shutdownSets {
			if p == mine {
				shutdownSets = slices.Delete(shutdownSets, i, i+1)
				break
			}
		}
		if n := len(shutdownSets); n > 0 {
			shutdown.Store(shutdownSets[n-1])
		} else {
			shutdown.Store(nil)
		}
	}
}
