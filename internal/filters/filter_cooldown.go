package filters

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// CooldownFilter lets only so many messages of one aircraft, flight or station
// through in a time. It runs after the step's other filters, so what they drop
// does not count, and it never drops an emergency. Kept in memory, so it starts
// empty.
type CooldownFilter struct {
	// How long, in seconds, a message counts against its aircraft, flight or station (0: off).
	Seconds int `json:",omitempty" jsonschema:"default=0,minimum=0,maximum=2147483647" default:"300"`
	// What is counted: tail (the default), flight or station.
	By string `json:",omitempty" jsonschema:"default=tail,enum=tail,enum=flight,enum=station" default:"tail"`
	// How many messages go on in that time. Unset means 1.
	Messages int `json:",omitempty" jsonschema:"default=1,minimum=0" default:"1"`

	Memory *cooldownMemory `json:"-" yaml:"-" ap:"-"`
}

var cooldownKeys = []string{"tail", "flight", "station"}

func (c CooldownFilter) Name() string {
	return reflect.TypeOf(c).Name()
}

func (c CooldownFilter) Configured() bool {
	return c.Seconds > 0
}

func (c CooldownFilter) Info() core.ModuleInfo {
	info := core.ModuleInfo{Block: "Cooldown", Required: []string{"Seconds"}}
	if c.Seconds < 0 || c.Messages < 0 {
		info.Problems = append(info.Problems, errors.New("the Cooldown Seconds and Messages cannot be negative"))
	}
	if c.Seconds > maxSeconds {
		info.Problems = append(info.Problems, fmt.Errorf("the Cooldown Seconds: %d is above %d", c.Seconds, maxSeconds))
	}
	if c.By != "" && !slices.Contains(cooldownKeys, c.By) {
		info.Problems = append(info.Problems, fmt.Errorf("the Cooldown By %q is not one of %s", c.By, strings.Join(cooldownKeys, ", ")))
	}
	return info
}

// Filter drops a message whose key has had its share. One without the value
// that is counted goes on: there is nothing to count it by.
func (c CooldownFilter) Filter(_ *core.Store, m core.APMessage) (bool, string, error) {
	filtered, _, reason, err := c.evaluate(m)
	return filtered, reason, err
}

// evaluate is Filter. unchecked means the message went on for want of the value
// to count it by.
func (c CooldownFilter) evaluate(m core.APMessage) (filtered, unchecked bool, reason string, err error) {
	if c.Memory == nil {
		return false, true, "", errors.New("cooldown memory was not set up")
	}
	if emergency, _ := EmergencyStatus(m); emergency {
		return false, false, "", nil
	}
	key := c.key(m)
	if key == "" {
		return false, true, "", nil
	}
	if c.Memory.Allow(key, time.Duration(c.Seconds)*time.Second, max(c.Messages, 1)) {
		return false, false, "", nil
	}
	// What it counts by, such as the tail code.
	return true, false, key, nil
}

// key is what m is counted by, "" when it lacks it.
func (c CooldownFilter) key(m core.APMessage) (key string) {
	switch c.By {
	case "flight":
		key = core.UpperTrimmed(core.GetAPMessageCommonFieldAsString(m, "FlightNumber"))
	case "station":
		key = core.UpperTrimmed(core.GetAPMessageCommonFieldAsString(m, "StationId"))
	default:
		if key = core.NormalizeAircraftRegistration(core.GetAPMessageCommonFieldAsString(m, "TailCode")); key == "" {
			key = core.ICAOAddress(core.GetAPMessageCommonFieldAsString(m, "ICAO"))
		}
	}
	return key
}

// full tells whether m would be dropped now, without counting it: the LLM
// filter is not asked about such a message.
func (c CooldownFilter) full(m core.APMessage) bool {
	key := c.key(m)
	if emergency, _ := EmergencyStatus(m); emergency || key == "" || c.Memory == nil {
		return false
	}
	c.Memory.mu.Lock()
	defer c.Memory.mu.Unlock()
	window, now := time.Duration(c.Seconds)*time.Second, core.FilterNow()
	counted := 0
	for _, at := range c.Memory.seen[key] {
		if now.Sub(at).Abs() < window {
			counted++
		}
	}
	return counted >= max(c.Messages, 1)
}

// cooldownMemory is when the messages that went on did so, by key.
type cooldownMemory struct {
	mu    sync.Mutex
	seen  map[string][]time.Time
	swept time.Time
}

func NewCooldownMemory() *cooldownMemory {
	return &cooldownMemory{seen: map[string][]time.Time{}}
}

// Allow reports whether fewer than most messages of key went on within window,
// and notes this one if so.
func (c *cooldownMemory) Allow(key string, window time.Duration, most int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := core.FilterNow()
	old := func(at time.Time) bool { return now.Sub(at).Abs() >= window }
	if now.Sub(c.swept).Abs() >= window {
		for k, times := range c.seen {
			if !slices.ContainsFunc(times, func(at time.Time) bool { return !old(at) }) {
				delete(c.seen, k)
			}
		}
		c.swept = now
	}
	times := slices.DeleteFunc(c.seen[key], old)
	allowed := len(times) < most
	if allowed {
		times = append(times, now)
	}
	c.seen[key] = times
	return allowed
}
