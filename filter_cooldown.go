package main

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// CooldownFilter lets only so many messages of one aircraft, flight or station
// through in a time. It runs after the step's other filters, so what they drop
// does not count, and it never drops an emergency. Kept in memory, so it starts
// empty.
type CooldownFilter struct {
	// How long, in seconds, a message counts against its aircraft, flight or station (0: off).
	Seconds int `json:",omitempty" jsonschema:"default=0,minimum=0" default:"300"`
	// What is counted: tail (the default), flight or station.
	By string `json:",omitempty" jsonschema:"default=tail,enum=tail,enum=flight,enum=station" default:"tail"`
	// How many messages go on in that time. Unset means 1.
	Messages int `json:",omitempty" jsonschema:"default=1,minimum=0" default:"1"`

	memory *cooldownMemory
}

var cooldownKeys = []string{"tail", "flight", "station"}

func (c CooldownFilter) Name() string {
	return reflect.TypeOf(c).Name()
}

func (c CooldownFilter) Configured() bool {
	return c.Seconds > 0
}

func (c CooldownFilter) info() moduleInfo {
	info := moduleInfo{block: "Cooldown", required: []string{"Seconds"}}
	if c.Seconds < 0 || c.Messages < 0 {
		info.problems = append(info.problems, errors.New("the Cooldown Seconds and Messages cannot be negative"))
	}
	if c.By != "" && !slices.Contains(cooldownKeys, c.By) {
		info.problems = append(info.problems, fmt.Errorf("the Cooldown By %q is not one of %s", c.By, strings.Join(cooldownKeys, ", ")))
	}
	return info
}

// Filter drops a message whose key has had its share. One without the value
// that is counted goes on: there is nothing to count it by.
func (c CooldownFilter) Filter(_ *store, m APMessage) (bool, string, error) {
	filtered, _, reason, err := c.evaluate(m)
	return filtered, reason, err
}

// evaluate is Filter. unchecked means the message went on for want of the value
// to count it by.
func (c CooldownFilter) evaluate(m APMessage) (filtered, unchecked bool, reason string, err error) {
	if c.memory == nil {
		return false, true, "", errors.New("cooldown memory was not set up")
	}
	if emergency, _ := emergencyStatus(m); emergency {
		return false, false, "", nil
	}
	key := c.key(m)
	if key == "" {
		return false, true, "", nil
	}
	return !c.memory.allow(key, time.Duration(c.Seconds)*time.Second, max(c.Messages, 1)), false, "", nil
}

// key is what m is counted by, "" when it lacks it.
func (c CooldownFilter) key(m APMessage) (key string) {
	switch c.By {
	case "flight":
		key = upperTrimmed(GetAPMessageCommonFieldAsString(m, "FlightNumber"))
	case "station":
		key = upperTrimmed(GetAPMessageCommonFieldAsString(m, "StationId"))
	default:
		if key = NormalizeAircraftRegistration(GetAPMessageCommonFieldAsString(m, "TailCode")); key == "" {
			key = icaoAddress(GetAPMessageCommonFieldAsString(m, "ICAO"))
		}
	}
	return key
}

// full tells whether m would be dropped now, without counting it: the LLM
// filter is not asked about such a message.
func (c CooldownFilter) full(m APMessage) bool {
	key := c.key(m)
	if emergency, _ := emergencyStatus(m); emergency || key == "" || c.memory == nil {
		return false
	}
	c.memory.mu.Lock()
	defer c.memory.mu.Unlock()
	window, now := time.Duration(c.Seconds)*time.Second, filterNow()
	counted := 0
	for _, at := range c.memory.seen[key] {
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

func newCooldownMemory() *cooldownMemory {
	return &cooldownMemory{seen: map[string][]time.Time{}}
}

// allow reports whether fewer than most messages of key went on within window,
// and notes this one if so.
func (c *cooldownMemory) allow(key string, window time.Duration, most int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := filterNow()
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
