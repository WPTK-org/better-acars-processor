package main

import (
	"errors"
	"fmt"

	log "github.com/sirupsen/logrus"
	// English only
)

// The filters, in the order they run. A new one is added here.
func (f *FilterStep) modules() []Filterer {
	return []Filterer{&f.Builtin, &f.LLM}
}

// Filter
func (f FilterStep) Filter(s *store, m APMessage) (name string, filtered bool, errs error) {
	for _, filter := range f.modules() {
		if !filter.Configured() {
			continue
		}
		filterResult, reason, err := filter.Filter(s, m)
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
	selectFields(m, f.SelectedFields)
	return name, filtered, errs
}
