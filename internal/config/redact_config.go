package config

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// checkAfterRedaction reports filters that cannot work once an earlier step
// has taken the identifiers out: an exclude list would keep everything and a
// cooldown would count nothing. A hash keeps the aircraft and flight apart but
// matches no list. It also reports a geofence whose only ADS-B annotator has no
// aircraft left to look up.
func checkAfterRedaction(c Config) (errs error) {
	var removed, hashed bool
	// Whether an ADS-B annotator comes before redaction has taken the
	// identifiers, and whether one comes after.
	var lookedUp, lookedUpLate bool
	for i, step := range c.Steps {
		// A step filters before it annotates, so this goes by earlier steps.
		if step.Filter.Geofence.Configured() && lookedUpLate && !lookedUp {
			errs = errors.Join(errs, fmt.Errorf("step %d: Geofence gets no ADS-B position: the ADS-B annotator before it comes after a step that redacted the message, so it has no aircraft to look up: move it into the redacting step or before it, or remove that annotator if the positions in messages will do", i+1))
		}
		if a := step.Annotate; a.ADSB.Configured() || a.Tar1090.Configured() || a.ADSBProviders.Configured() {
			if removed || hashed {
				lookedUpLate = true
			} else {
				lookedUp = true
			}
		}
		var dead []string
		if removed || hashed {
			for _, f := range step.Filter.Builtins() {
				lists := f.ListOptions()
				delete(lists, "ExcludeLabels")
				delete(lists, "WatchlistCategories")
				for name, list := range lists {
					if len(list) > 0 {
						dead = append(dead, name)
					}
				}
				for name, value := range map[string]string{"TailCode": f.TailCode, "FlightNumber": f.FlightNumber, "StationID": f.StationID} {
					if value != "" {
						dead = append(dead, name)
					}
				}
			}
			if cooldown := step.Filter.Cooldown; cooldown.Configured() && (removed || cooldown.By == "station") {
				dead = append(dead, "Cooldown by "+cmp.Or(cooldown.By, "tail"))
			}
		}
		if len(dead) > 0 {
			slices.Sort(dead)
			errs = errors.Join(errs, fmt.Errorf("step %d: %s cannot work after an earlier step has redacted the message: put it in that step or before it", i+1, strings.Join(slices.Compact(dead), ", ")))
		}
		if step.Redact.Enabled {
			// The first step to redact decides what there is left to hash.
			if !removed && step.Redact.Identifiers == "hash" {
				hashed = true
			} else {
				removed, hashed = true, false
			}
		}
	}
	return errs
}

// redactedAfter tells whether a message that was redacted or not before the
// step's annotators is redacted when the step sends it: an annotator adds what
// was taken out.
func (s *ProcessingStep) redactedAfter(redacted bool) bool {
	if slices.ContainsFunc(s.Annotate.Modules(), core.Annotator.Configured) {
		redacted = false
	}
	return redacted || s.Redact.Enabled
}
