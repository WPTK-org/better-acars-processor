package app

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// A replay holds a block for the time that passed between the lines. A line with a
// wrong time neither lets a block go nor stops the clock for those after it.
func TestReplayHoldGoesByTheLines(t *testing.T) {
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	said := func(at time.Time) RawLine {
		return RawLine{Line: fmt.Appendf(nil, `{"timestamp":%d,"label":"H1","text":"MADE UP"}`, at.Unix())}
	}
	// after is a line that says it came this long after the start.
	after := func(d time.Duration) RawLine { return said(start.Add(d)) }
	received := func(at time.Duration, says time.Time) RawLine {
		raw := said(says)
		raw.At = start.Add(at)
		return raw
	}
	const s, h, day = time.Second, time.Hour, 24 * time.Hour
	none := RawLine{Line: []byte(`{"label":"H1","text":"MADE UP"}`)}
	year := time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
	old := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		// A block is held after the first before lines, and the clock then sees the rest.
		before, rest []RawLine
		// How many of the rest it takes to let the block go, 0 when none does.
		want int
	}{
		"a second later":               {[]RawLine{after(0)}, []RawLine{after(29 * s), after(30 * s)}, 2},
		"an hour later":                {[]RawLine{after(0)}, []RawLine{after(h)}, 1},
		"an old line in between":       {[]RawLine{after(60 * s)}, []RawLine{after(50 * s), after(89 * s), after(90 * s)}, 3},
		"without a time":               {[]RawLine{after(0)}, []RawLine{none, none, after(h)}, 3},
		"the first is of 2100":         {[]RawLine{said(year)}, []RawLine{after(0), after(29 * s), after(30 * s)}, 3},
		"one of 2100":                  {[]RawLine{after(0)}, []RawLine{said(year), after(s), after(31 * s)}, 3},
		"one of 2019":                  {[]RawLine{after(0)}, []RawLine{said(old), after(s), after(31 * s)}, 3},
		"two of 2100":                  {[]RawLine{after(0)}, []RawLine{said(year), said(year.Add(s)), after(s), after(30 * s)}, 4},
		"a gap of days":                {[]RawLine{after(0)}, []RawLine{after(3 * day), after(3*day + 30*s)}, 2},
		"received later than it says":  {[]RawLine{received(0, start)}, []RawLine{received(29*s, start), received(31*s, start)}, 2},
		"received sooner than it says": {[]RawLine{received(0, start)}, []RawLine{received(s, start.Add(h)), received(2*s, year)}, 0},
	} {
		q := NewMessageQueue(1)
		defer q.State.Close()
		hold := holdByLines(q)
		hold.wait = 30 * s
		for _, raw := range c.before {
			hold.pass(raw)
		}
		gone := false
		q.Hold.Add("test/block", 1, hold.wait, func() { gone = true })
		got := 0
		if i := slices.IndexFunc(c.rest, func(raw RawLine) bool { hold.pass(raw); return gone }); i >= 0 {
			got = i + 1
		}
		if got != c.want {
			t.Errorf("%s: let go at line %d, want %d", name, got, c.want)
		}
	}
}
