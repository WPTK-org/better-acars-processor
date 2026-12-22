package config_test

import (
	"strings"
	"testing"

	"github.com/WPTK-org/better-acars-processor/v3/internal/config"
	"github.com/WPTK-org/better-acars-processor/v3/internal/core"
	"github.com/WPTK-org/better-acars-processor/v3/internal/filters"
	"github.com/WPTK-org/better-acars-processor/v3/internal/testutil"
)

const directionConfig = `
ACARSProcessorSettings: {}
Steps:
  - Filter:
      Builtin: {%s}
      Unless: {%s}
`

func loadDirection(t *testing.T, builtin, unless string) (config.Config, []string, error) {
	t.Helper()
	testutil.UseConfig(t, config.Config{})
	oldPath, oldRegexes := core.ConfigFilePath, core.CompiledRegexes
	t.Cleanup(func() { core.ConfigFilePath, core.CompiledRegexes = oldPath, oldRegexes })
	contents := strings.Replace(strings.Replace(directionConfig, "%s", builtin, 1), "%s", unless, 1)
	core.ConfigFilePath, core.CompiledRegexes = testutil.WriteConfig(t, contents), core.PrecompiledRegex{}
	warnings, err := config.LoadConfig()
	return config.Active, warnings, err
}

// The old name FromTower works as FromGroundStation does, in Builtin and in
// Unless, and the check names the new option.
func TestFromTowerIsFromGroundStation(t *testing.T) {
	p := core.ACARSProcessorPrefix
	ground := core.APMessage{p + "From": core.FromGroundStation}
	aircraft := core.APMessage{p + "From": core.FromAircraft}

	for _, value := range []string{"true", "false"} {
		oldConfig, oldWarnings, err := loadDirection(t, "FromTower: "+value, "FromTower: "+value)
		if err != nil {
			t.Fatal(err)
		}
		newConfig, newWarnings, err := loadDirection(t, "FromGroundStation: "+value, "FromGroundStation: "+value)
		if err != nil {
			t.Fatal(err)
		}
		if len(oldWarnings) != len(newWarnings)+2 {
			t.Errorf("FromTower: %s warned %q, FromGroundStation %q: want two more", value, oldWarnings, newWarnings)
		}
		var named int
		for _, w := range oldWarnings {
			if strings.Contains(w, "FromTower is now called FromGroundStation") {
				named++
			}
		}
		if named != 2 {
			t.Errorf("FromTower: %s: %d warnings name FromGroundStation, want one for Builtin and one for Unless: %q", value, named, oldWarnings)
		}
		for name, pair := range map[string][2]*filters.BuiltinFilter{
			"Builtin": {&oldConfig.Steps[0].Filter.Builtin, &newConfig.Steps[0].Filter.Builtin},
			"Unless":  {oldConfig.Steps[0].Filter.Unless, newConfig.Steps[0].Filter.Unless},
		} {
			if pair[0].FromTower != nil { //nolint:staticcheck // checks the old name is gone
				t.Errorf("%s: FromTower was not replaced", name)
			}
			for from, m := range map[string]core.APMessage{"ground station": ground, "aircraft": aircraft} {
				got, _, err := pair[0].Filter(nil, m)
				want, _, wantErr := pair[1].Filter(nil, m)
				if err != nil || wantErr != nil || got != want {
					t.Errorf("%s, FromTower: %s, from %s: filtered %t (%v), FromGroundStation filtered %t (%v)", name, value, from, got, err, want, wantErr)
				}
			}
		}
		// A ground station message is kept only when they are wanted.
		if got, _, _ := oldConfig.Steps[0].Filter.Builtin.Filter(nil, ground); got != (value == "false") {
			t.Errorf("FromTower: %s filtered a ground station message = %t", value, got)
		}
	}
}

// Both names set to the same value is fine; to different values the check fails.
func TestFromTowerAndFromGroundStationDisagree(t *testing.T) {
	if _, _, err := loadDirection(t, "FromTower: true, FromGroundStation: true", "HasText: true"); err != nil {
		t.Errorf("both names agreeing: %v", err)
	}
	for _, tc := range []struct{ builtin, unless, where string }{
		{"FromTower: true, FromGroundStation: false", "HasText: true", "step 1: Builtin: FromTower is true and FromGroundStation is false"},
		{"HasText: true", "FromTower: false, FromGroundStation: true", "step 1: Unless: FromTower is false and FromGroundStation is true"},
	} {
		_, _, err := loadDirection(t, tc.builtin, tc.unless)
		if err == nil || !strings.Contains(err.Error(), tc.where) {
			t.Errorf("%s / %s: error = %v, want it to contain %q", tc.builtin, tc.unless, err, tc.where)
		}
	}
}
