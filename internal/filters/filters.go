package filters

import (
	"errors"
	"fmt"
	"time"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	log "github.com/sirupsen/logrus"
	// English only
)

// The filters, in the order they run. A new one is added here.
func (f *FilterStep) Modules() []core.Filterer {
	return []core.Filterer{&f.Builtin, &f.Geofence, &f.LLM, &f.Cooldown}
}

// Filter runs the step's filters and field selection on m.
func (f FilterStep) Filter(s *core.Store, m core.APMessage) (name string, filtered bool, errs error) {
	name, filtered, _, errs = f.Run(s, m, core.SightingOf(m))
	return name, filtered, errs
}

// Run is Filter, for a message of which seen says where it puts its aircraft.
// sure means the message was kept with every check made, not for want of the
// data.
func (f FilterStep) Run(s *core.Store, m core.APMessage, seen core.Sighting) (name string, filtered, sure bool, errs error) {
	return f.RunTraced(s, m, seen, nil)
}

// RunTraced is Run, and adds a row to rows for each module that ran, with
// no step id. A module that was not asked has no row. rows may be nil.
func (f FilterStep) RunTraced(s *core.Store, m core.APMessage, seen core.Sighting, rows *[]core.TraceRow) (name string, filtered, sure bool, errs error) {
	sure = true
	// Whether the model was not asked, as the cooldown was found to drop the
	// message. It then does: the cooldown may have ended since.
	cooling := false
	for _, filter := range f.Modules() {
		if !filter.Configured() {
			continue
		}
		var filterResult, unchecked, ageUnknown, shadow bool
		var reason string
		var err error
		row := core.TraceRow{Kind: core.KindFilter, Module: filter.Name(), Result: core.ResultPassed}
		began := time.Now()
		switch filter := filter.(type) {
		case *BuiltinFilter:
			var result BuiltinResult
			result, err = filter.evaluate(m)
			filterResult, unchecked, ageUnknown, reason = result.Filtered, result.Unchecked, result.AgeUnknown, result.Reason()
			row.Option, row.Detail, row.Inverted = result.Option, result.Detail, result.Inverted || result.InvertedResult
		case *CooldownFilter:
			if cooling {
				filterResult, reason = true, filter.key(m)
			} else {
				filterResult, unchecked, reason, err = filter.evaluate(m)
			}
			row.Detail = reason
		case *LLMFilter:
			// The cooldown counts only what reaches it, so it comes after the
			// model, which is not asked about what it would drop anyway.
			if cooling = f.Cooldown.Configured() && f.Cooldown.full(m); cooling {
				if rows != nil {
					row.Result, row.Skipped = core.ResultNotReached, true
					*rows = append(*rows, row)
				}
				continue
			}
			shadow = filter.Shadow
			filterResult, unchecked, row.Inverted, reason, err = filter.evaluate(s, m)
			row.Detail = reason
		case *GeofenceFilter:
			// It goes by what SelectedFields may have removed from m.
			filterResult, reason, err = filter.filterSighting(seen)
			unchecked = !filterResult && seen.Position() == nil
			row.Detail = reason
		default:
			filterResult, reason, err = filter.Filter(s, m)
			row.Detail = reason
		}
		// Text that came from the air or a service is cleaned once, for the row,
		// the name and the log.
		reason = core.CleanRemoteText(reason)
		row.Detail = core.CleanRemoteText(row.Detail)
		// A filter in Shadow mode changes nothing, so neither does its failing. Nor does
		// an age that only a replay does not know.
		sure = sure && !unchecked && (err == nil || shadow)
		if err != nil {
			errs = errors.Join(errs, err)
		}
		if reason != "" {
			reason = fmt.Sprintf("(%s)", reason)
		}
		if b, builtin := filter.(*BuiltinFilter); builtin && filterResult && f.Unless != nil {
			rescued, unknown, err := f.rescues(m)
			errs = errors.Join(errs, err)
			if rescued {
				log.Debug(core.Aside("%s would have filtered the message, but Unless keeps it", filter.Name()))
				// Not checked by every filter. The ones after this still run.
				filterResult, sure = false, false
				b.remember(m)
				row.Rescued, row.Detail = true, conditionCount(len(NonZeroFields(f.Unless))-countSettings(f.Unless))
				if unknown {
					ageUnknown, row.Option = true, "MaxAgeSeconds"
				}
			}
		}
		if filterResult {
			filtered = true
			name = fmt.Sprintf("%s%s", filter.Name(), reason)
		} else {
			log.Debug(core.Aside("message ending in \""),
				core.Note(core.Last20Characters(core.GetAPMessageCommonFieldAsString(m, "MessageText"))),
				core.Aside("\" was not filtered by %s%s", filter.Name(), reason))
		}
		if rows != nil {
			row.Ms = elapsed(began)
			row.Unchecked = unchecked || ageUnknown
			if filterResult {
				row.Result = core.ResultFiltered
			}
			*rows = append(*rows, row)
		}
		if filterResult {
			break
		}
	}
	core.SelectFields(m, f.SelectedFields)
	return name, filtered, sure && !filtered, errs
}

// conditionCount is "1 condition", "2 conditions".
func conditionCount(n int) string {
	if n == 1 {
		return "1 condition"
	}
	return fmt.Sprintf("%d conditions", n)
}

// elapsed is the time since began in milliseconds.
func elapsed(began time.Time) *float64 {
	ms := float64(time.Since(began).Microseconds()) / 1000
	return &ms
}

// countSettings is how many of a filter's set fields are settings, not checks.
func countSettings(b *BuiltinFilter) (n int) {
	for _, field := range NonZeroFields(b) {
		if filterSettings[field] {
			n++
		}
	}
	return n
}

// rescues reports whether Unless keeps a message the Builtin filter would drop.
// What it cannot check does not rescue one, but for an age that a replay does not
// know, which is then told.
func (f FilterStep) rescues(m core.APMessage) (rescued, ageUnknown bool, err error) {
	unless := *f.Unless
	unless.FilterOnFailure = true
	result, err := unless.evaluate(m)
	return !result.Filtered, result.AgeUnknown, err
}

// CheckStep reports settings of a filter step that cannot do what they say.
func (f FilterStep) CheckStep() (errs []error) {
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
	for _, err := range CheckFilter(*u) {
		errs = append(errs, fmt.Errorf("in Unless: %w", err))
	}
	return errs
}

// Builtins is the step's built-in filters: Builtin, and Unless if set.
func (f *FilterStep) Builtins() []*BuiltinFilter {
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
	// Remove all but these fields from the message. Later steps get only these; the filters of this step see them all. You can have a filter step that only selects fields.
	SelectedFields []string
}

// InitMemory gives the filters of a loaded step the memory they keep.
func (f *FilterStep) InitMemory() {
	// Each step with a duplicate window remembers its own messages.
	if b := &f.Builtin; b.DuplicateWindowSeconds > 0 {
		b.duplicates = NewDuplicateMemory()
	}
	if g := &f.Geofence; g.Configured() {
		g.Memory = NewZoneMemory()
	}
	if cooldown := &f.Cooldown; cooldown.Configured() {
		cooldown.Memory = NewCooldownMemory()
	}
}

// FilterSteps is the Filter of every step of the loaded config.
var FilterSteps = func() []FilterStep { return nil }
