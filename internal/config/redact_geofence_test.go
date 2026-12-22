package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/annotators"
	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/receivers"
)

// After a redacting step an ADS-B annotator has nothing to look up, so a later
// geofence that counts on it would see no position.
func TestGeofenceThatCannotGetAnADSBPositionIsRefused(t *testing.T) {
	redact := config.ProcessingStep{Redact: receivers.RedactStep{Enabled: true}}
	adsb := config.ProcessingStep{Annotate: annotators.AnnotateStep{Tar1090: annotators.Tar1090Annotator{URL: "http://127.0.0.1:1"}}}
	providers := config.ProcessingStep{Annotate: annotators.AnnotateStep{ADSBProviders: annotators.ADSBProvidersAnnotator{Providers: []annotators.ADSBProvider{{Name: "adsb.lol"}}}}}
	fence := config.ProcessingStep{Filter: filters.FilterStep{Geofence: filters.GeofenceFilter{Zones: []filters.GeofenceZone{{Name: "made-up", Center: "1,2", RadiusNm: 3}}}}}
	redactAndLookUp := adsb
	redactAndLookUp.Redact = redact.Redact
	for name, c := range map[string]struct {
		steps []config.ProcessingStep
		ok    bool
	}{
		"looked up after":                 {[]config.ProcessingStep{redact, adsb, fence}, false},
		"looked up by providers after":    {[]config.ProcessingStep{redact, providers, fence}, false},
		"looked up before":                {[]config.ProcessingStep{adsb, redact, fence}, true},
		"looked up in the redacting step": {[]config.ProcessingStep{redactAndLookUp, fence}, true},
		"looked up before and after":      {[]config.ProcessingStep{adsb, redact, adsb, fence}, true},
		"the position in the message":     {[]config.ProcessingStep{redact, fence}, true},
		"geofence before the lookup":      {[]config.ProcessingStep{redact, fence, adsb}, true},
		"no redaction":                    {[]config.ProcessingStep{adsb, fence}, true},
	} {
		err := config.CheckOptions(config.Config{Steps: c.steps})
		if refused := err != nil && strings.Contains(err.Error(), "Geofence"); refused == c.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}
