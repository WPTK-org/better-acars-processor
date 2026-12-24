package filters

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// duplicateMemory remembers when each message was first seen, by the clock at
// the time it reached the filter.
type duplicateMemory struct {
	mu    sync.Mutex
	Seen  map[string]time.Time
	swept time.Time
	Now   func() time.Time
}

func NewDuplicateMemory() *duplicateMemory {
	return &duplicateMemory{Seen: map[string]time.Time{}, Now: func() time.Time { return core.FilterNow() }}
}

// SeenBefore reports whether key was first seen less than window ago, and
// remembers it if not. A repeat does not extend the window, so a message sent
// over and over gets through once per window.
func (d *duplicateMemory) SeenBefore(key string, window time.Duration) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.Now()
	if now.Sub(d.swept) >= window {
		for k, first := range d.Seen {
			if now.Sub(first) >= window {
				delete(d.Seen, k)
			}
		}
		d.swept = now
	}
	if first, ok := d.Seen[key]; ok && now.Sub(first).Abs() < window {
		return true
	}
	d.Seen[key] = now
	return false
}

func (b BuiltinFilter) duplicateWindow() time.Duration {
	return time.Duration(b.DuplicateWindowSeconds) * time.Second
}

// remember puts a message in the duplicate window, if there is one, without the
// window's own check having seen it.
func (b BuiltinFilter) remember(m core.APMessage) {
	if key, ok := duplicateKey(m); ok && b.duplicates != nil {
		b.duplicates.SeenBefore(key, b.duplicateWindow())
	}
}

// duplicateKey identifies a message. ok is false when it has neither text nor a
// message number, which leaves nothing to tell two messages apart.
func duplicateKey(m core.APMessage) (key string, ok bool) {
	text := core.NormalizeText(core.GetAPMessageCommonFieldAsString(m, "MessageText"))
	number := core.GetAPMessageCommonFieldAsString(m, "MessageNumber")
	if text == "" && number == "" {
		return "", false
	}
	aircraft := "icao " + strings.ToUpper(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
	if aircraft == "icao " {
		aircraft = "tail " + core.GetAPMessageCommonFieldAsString(m, "TailCode")
	}
	// A partial block never hides the whole message with the same text.
	partial := strconv.FormatBool(core.GetAPMessageCommonFieldAsBoolean(m, "Partial"))
	return strings.Join([]string{aircraft, core.GetAPMessageCommonFieldAsString(m, "Label"), number, partial, text}, "\x00"), true
}
