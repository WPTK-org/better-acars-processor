package main

import (
	"errors"
	"fmt"

	log "github.com/sirupsen/logrus"
	// English only
)

// The filters, in the order they run. A new one is added here.
func (f *FilterStep) modules() []Filterer {
	return []Filterer{&f.Builtin, &f.Geofence, &f.LLM, &f.Cooldown}
}

// Filter runs the step's filters and field selection on m.
func (f FilterStep) Filter(s *store, m APMessage) (name string, filtered bool, errs error) {
	name, filtered, _, errs = f.run(s, m, sightingOf(m))
	return name, filtered, errs
}

// run is Filter, for a message of which seen says where it puts its aircraft.
// sure means the message was kept with every check made, not for want of the
// data.
func (f FilterStep) run(s *store, m APMessage, seen sighting) (name string, filtered, sure bool, errs error) {
	sure = true
	for _, filter := range f.modules() {
		if !filter.Configured() {
			continue
		}
		var filterResult, unchecked, shadow bool
		var reason string
		var err error
		switch filter := filter.(type) {
		case *BuiltinFilter:
			filterResult, unchecked, reason, err = filter.evaluate(m)
		case *CooldownFilter:
			filterResult, unchecked, reason, err = filter.evaluate(m)
		case *LLMFilter:
			// The cooldown counts only what reaches it, so it comes after the
			// model, which is not asked about what it would drop anyway.
			if f.Cooldown.Configured() && f.Cooldown.full(m) {
				continue
			}
			shadow = filter.Shadow
			filterResult, unchecked, reason, err = filter.evaluate(s, m)
		case *GeofenceFilter:
			// It goes by what SelectedFields may have removed from m.
			filterResult, reason, err = filter.filterSighting(seen)
			unchecked = !filterResult && seen.position() == nil
		default:
			filterResult, reason, err = filter.Filter(s, m)
		}
		// A filter in Shadow mode changes nothing, so neither does its failing.
		sure = sure && !unchecked && (err == nil || shadow)
		if err != nil {
			errs = errors.Join(errs, err)
		}
		if reason != "" {
			reason = fmt.Sprintf("(%s)", reason)
		}
		if _, builtin := filter.(*BuiltinFilter); builtin && filterResult && f.Unless != nil {
			rescued, err := f.rescues(m)
			errs = errors.Join(errs, err)
			if rescued {
				log.Debug(Aside("%s would have filtered the message, but Unless keeps it", filter.Name()))
				// Not checked by every filter. The ones after this still run.
				filterResult, sure = false, false
			}
		}
		if filterResult {
			filtered = true
			name = fmt.Sprintf("%s%s", filter.Name(), reason)
			break
		}
		log.Debug(Aside("message ending in \""),
			Note(Last20Characters(GetAPMessageCommonFieldAsString(m, "MessageText"))),
			Aside("\" was not filtered by %s%s", filter.Name(), reason))
	}
	selectFields(m, f.SelectedFields)
	return name, filtered, sure && !filtered, errs
}

// rescues reports whether Unless keeps a message the Builtin filter would drop.
// What it cannot check does not rescue one.
func (f FilterStep) rescues(m APMessage) (bool, error) {
	unless := *f.Unless
	unless.FilterOnFailure = true
	failed, _, err := unless.Filter(nil, m)
	return !failed, err
}

// checkStep reports settings of a filter step that cannot do what they say.
func (f FilterStep) checkStep() (errs []error) {
	checks := f.Builtin.Configured() || f.Geofence.Configured() || f.Cooldown.Configured() ||
		f.LLM.Configured() && !f.LLM.Shadow
	if f.SkipRemainingFilters && !checks {
		errs = append(errs, errors.New("SkipRemainingFilters: the step has no filter"))
	}
	u := f.Unless
	if u == nil {
		return errs
	}
	if !f.Builtin.Configured() {
		errs = append(errs, errors.New("the step has Unless but no Builtin filter for it to keep messages from"))
	}
	if len(NonZeroFields(u)) == 0 {
		errs = append(errs, errors.New("in Unless, it sets no check, so it would keep everything"))
	}
	if u.FilterOnFailure {
		errs = append(errs, errors.New("in Unless, FilterOnFailure has no effect there, what cannot be checked never keeps a message"))
	}
	if u.DuplicateWindowSeconds != 0 {
		errs = append(errs, errors.New("in Unless, DuplicateWindowSeconds cannot be used there"))
	}
	for _, err := range checkFilter(*u) {
		errs = append(errs, fmt.Errorf("in Unless: %w", err))
	}
	return errs
}

// builtins is the step's built-in filters: Builtin, and Unless if set.
func (f *FilterStep) builtins() []*BuiltinFilter {
	if f.Unless == nil {
		return []*BuiltinFilter{&f.Builtin}
	}
	return []*BuiltinFilter{&f.Builtin, f.Unless}
}

type FilterStep struct {
	// Built-in filters
	Builtin BuiltinFilter
	// Pass messages by where their aircraft is. It runs after Builtin and before LLM and Cooldown.
	Geofence GeofenceFilter `json:",omitempty"`
	// Ask a language model whether a message matches what you describe. It runs after the built-in filters. It drops a message with no text without asking, unless Shadow is set.
	LLM LLMFilter
	// Let only so many messages of one aircraft, flight or station through in a time.
	Cooldown CooldownFilter `json:",omitempty"`
	// Keep a message Builtin would drop if it passes every option here. An option that cannot be checked does not keep it. Cooldown still applies to what is kept.
	Unless *BuiltinFilter `json:",omitempty"`
	// When the step's filters keep a message with every option checked, do not run the filters of later steps on it. Their SelectedFields still apply.
	SkipRemainingFilters bool `json:",omitempty" default:"false"`
	// Remove all but these fields for this filter step. You can have a filter step that only selects fields.
	SelectedFields []string
}

// initMemory gives the filters of a loaded step the memory they keep.
func (f *FilterStep) initMemory() {
	// Each step with a duplicate window remembers its own messages.
	if b := &f.Builtin; b.DuplicateWindowSeconds > 0 {
		b.duplicates = newDuplicateMemory()
	}
	if g := &f.Geofence; g.Configured() {
		g.memory = newZoneMemory()
	}
	if cooldown := &f.Cooldown; cooldown.Configured() {
		cooldown.memory = newCooldownMemory()
	}
}

// filterSteps is the Filter of every step of the loaded config.
var filterSteps = func() []FilterStep { return nil }
