package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
)

// Version 2.0.3 matched a Frequency in Hz only, so one is read as that, with a
// warning. One in kHz never matched: the program still starts with it, as it did,
// and says so.
func TestFrequencyInHertz(t *testing.T) {
	message := core.APMessage{core.ACARSProcessorPrefix + "FrequencyMHz": 136.975}
	for _, tc := range []struct {
		value, warning string
		dropped        bool
	}{
		{"136.975", "", false},
		{"136975000", "Frequency: 136975000 is read as Hz: it is in MHz, write 136.975", false},
		{"136.975e6", "Frequency: 136975000 is read as Hz: it is in MHz, write 136.975", false},
		{"131725000", "Frequency: 131725000 is read as Hz: it is in MHz, write 131.725", true},
		{"136975", "Frequency: 136975 matches no message: it is in MHz, write 136.975", true},
		// Inmarsat and Iridium.
		{"1545.5", "", true},
		{"1626.27", "", true},
	} {
		text := "Steps:\n  - Filter:\n      Builtin: {Frequency: " + tc.value + "}\n      Unless: {Frequency: " + tc.value + "}\n"
		loaded, warnings, err := config.Parse([]byte(text), t.TempDir(), config.Options{})
		if err != nil {
			t.Errorf("%s: %v", tc.value, err)
			continue
		}
		said := strings.Join(warnings, "\n")
		if tc.warning == "" && strings.Contains(said, "Frequency") ||
			tc.warning != "" && (!strings.Contains(said, "step 1: Builtin."+tc.warning) || !strings.Contains(said, "step 1: Unless."+tc.warning)) {
			t.Errorf("%s: want the warning %q for Builtin and Unless in\n%s", tc.value, tc.warning, said)
		}
		for _, filter := range loaded.Config.Steps[0].Filter.Builtins() {
			if dropped, _, err := filter.Filter(nil, message); err != nil || dropped != tc.dropped {
				t.Errorf("%s: a message on 136.975 MHz is dropped: %t (%v), want %t", tc.value, dropped, err, tc.dropped)
			}
		}
	}
}
