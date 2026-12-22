package core

import (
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
