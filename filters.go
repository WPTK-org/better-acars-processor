package main

import (
	"errors"
	"fmt"

	log "github.com/sirupsen/logrus"
	// English only
)

// The filters, in the order they run. A new one is added here.
func (f *FilterStep) modules() []Filterer {
	return []Filterer{&f.Builtin, &f.Cooldown}
}

// Filter runs the step's filters and field selection on m.
func (f FilterStep) Filter(m APMessage) (name string, filtered bool, errs error) {
	name, filtered, _, errs = f.run(m)
	return name, filtered, errs
}

// run is Filter. sure means the message was kept with every check made, not for
// want of the data.
func (f FilterStep) run(m APMessage) (name string, filtered, sure bool, errs error) {
	sure = true
	for _, filter := range f.modules() {
		if !filter.Configured() {
			continue
		}
		var filterResult, unchecked bool
		var reason string
		var err error
		if builtin, ok := filter.(*BuiltinFilter); ok {
			filterResult, unchecked, reason, err = builtin.evaluate(m)
		} else {
			filterResult, reason, err = filter.Filter(m)
		}
		sure = sure && !unchecked && err == nil
		if err != nil {
			errs = errors.Join(errs, err)
		}
		if reason != "" {
			reason = fmt.Sprintf("(%s)", reason)
		}
		filtered = filterResult || filtered
		if filtered {
			name = fmt.Sprintf("%s%s", filter.Name(), reason)
			break
		}
		log.Debug(Aside("message ending in \""),
			Note(Last20Characters(GetAPMessageCommonFieldAsString(m, "MessageText"))),
			Aside("\" was not filtered by %s%s", filter.Name(), reason))
	}
	if filtered && f.Unless != nil {
		// What Unless cannot check does not rescue a message.
		unless := *f.Unless
		unless.FilterOnFailure = true
		failed, _, err := unless.Filter(m)
		errs = errors.Join(errs, err)
		if !failed {
			log.Debug(Aside("%s would have filtered the message, but Unless keeps it", name))
			// Rescued: the message was not checked by every filter.
			name, filtered, sure = "", false, false
		}
	}
	selectFields(m, f.SelectedFields)
	return name, filtered, sure && !filtered, errs
}

// checkStep reports settings of a filter step that cannot do what they say.
func (f FilterStep) checkStep() (errs []error) {
	checks := f.Builtin.Configured() || f.Cooldown.Configured()
	if f.SkipRemainingFilters && !checks {
		errs = append(errs, errors.New("SkipRemainingFilters: the step has no filter"))
	}
	u := f.Unless
	if u == nil {
		return errs
	}
	if !checks {
		errs = append(errs, errors.New("the step has Unless but no filter"))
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
