package core

import (
	"context"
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

// SetShutdown makes ctx the shutdown context and returns the function that puts
// the previous one back, but only if ctx is still the current one: a run that
// outlives its stop cannot put a stale context over a newer run's.
func SetShutdown(ctx context.Context) (restore func()) {
	mine := &ctx
	previous := shutdown.Swap(mine)
	return func() { shutdown.CompareAndSwap(mine, previous) }
}
