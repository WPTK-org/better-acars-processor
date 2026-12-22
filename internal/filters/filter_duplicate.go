package main

import (
	"strconv"
	"strings"
	"sync"
	"time"
)

// duplicateMemory remembers when each message was first seen, by the clock at
// the time it reached the filter.
type duplicateMemory struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	swept time.Time
	now   func() time.Time
}

func newDuplicateMemory() *duplicateMemory {
	return &duplicateMemory{seen: map[string]time.Time{}, now: func() time.Time { return filterNow() }}
}

// seenBefore reports whether key was first seen less than window ago, and
// remembers it if not. A repeat does not extend the window, so a message sent
// over and over gets through once per window.
func (d *duplicateMemory) seenBefore(key string, window time.Duration) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if now.Sub(d.swept) >= window {
		for k, first := range d.seen {
			if now.Sub(first) >= window {
				delete(d.seen, k)
			}
		}
		d.swept = now
	}
	if first, ok := d.seen[key]; ok && now.Sub(first).Abs() < window {
		return true
	}
	d.seen[key] = now
	return false
}

// duplicateKey identifies a message. ok is false when it has neither text nor a
// message number, which leaves nothing to tell two messages apart.
func duplicateKey(m APMessage) (key string, ok bool) {
	text := normalizeText(GetAPMessageCommonFieldAsString(m, "MessageText"))
	number := GetAPMessageCommonFieldAsString(m, "MessageNumber")
	if text == "" && number == "" {
		return "", false
	}
	aircraft := "icao " + strings.ToUpper(GetAPMessageCommonFieldAsString(m, "ICAO"))
	if aircraft == "icao " {
		aircraft = "tail " + GetAPMessageCommonFieldAsString(m, "TailCode")
	}
	// A partial block never hides the whole message with the same text.
	partial := strconv.FormatBool(GetAPMessageCommonFieldAsBoolean(m, "Partial"))
	return strings.Join([]string{aircraft, GetAPMessageCommonFieldAsString(m, "Label"), number, partial, text}, "\x00"), true
}
